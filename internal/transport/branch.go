package transport

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// Branch attribution (schema v0.2) correlates each pending entry's timestamp
// against this worktree's HEAD reflog at attach time. Capture currently runs
// as a stub with no prompt-time watcher, so prompt-time stamping (schema
// branchBasis "capture") is deferred and remains a capture-time obligation;
// attach-time reflog correlation is best-effort and never guesses: ambiguous,
// detached, renamed, orphan-switched, expired, unreadable or out-of-range
// intervals become the explicit "unknown" value.

type reflogEventKind int

const (
	reflogPreserve reflogEventKind = iota
	reflogCheckout
	reflogRename
	reflogOrphanStart
	reflogSetBranch
	reflogBarrier
)

type reflogEvent struct {
	oldOID      string
	newOID      string
	timestamp   time.Time
	action      string
	kind        reflogEventKind
	fromRaw     string // reflogCheckout: raw "from" token from the reflog message
	toRaw       string // reflogCheckout: raw "to" token from the reflog message
	fromBranch  string // reflogRename: old branch name from the rename action
	afterBranch string // reflogSetBranch / reflogRename: branch now active
}

const (
	reflogCheckoutPrefix  = "checkout: moving from "
	reflogRenamePrefix    = "Branch: renamed refs/heads/"
	reflogRebaseRefsHeads = "): returning to refs/heads/"
)

// AttributeBranches returns a copy of entries stamped with the current schema
// version and with the optional branch/branchBasis fields populated. Entries
// that already carry an explicit branchBasis (for example a future
// capture-time "capture" stamp or an explicit "unknown") keep their values.
//
// excludeHeadCommit is the post-commit commit SHA: its own HEAD reflog event
// is ignored so attribution is identical to what commit-msg saw before the
// commit (and therefore the trailer hash matches). commit-msg passes "".
// When the excluded event is an orphan branch's initial commit, attribution
// reproduces the pre-commit unborn-HEAD view (current branch cannot anchor the
// orphan branch, and the unlogged orphan switch makes the prior interval
// ambiguous) so commit-msg and post-commit still agree.
func AttributeBranches(r gitutil.Repo, entries []logschema.Entry, excludeHeadCommit string) []logschema.Entry {
	return AttributeBranchesAt(r, entries, excludeHeadCommit, time.Now())
}

// AttributeBranchesAt is AttributeBranches with an explicit clock for the
// future-skew guard (issue #26): entries timestamped after now are never used
// to guess a branch, resolving to explicit unknown unless they already carry
// an explicit branchBasis. The injected clock keeps tests deterministic.
func AttributeBranchesAt(r gitutil.Repo, entries []logschema.Entry, excludeHeadCommit string, now time.Time) []logschema.Entry {
	out, _ := AttributeBranchesAtContext(context.Background(), r, entries, excludeHeadCommit, now)
	return out
}

// AttributeBranchesAtContext is AttributeBranchesAt with cancellation for the
// commit-path hook timeout (issue #27). Its git lookups (rev-parse,
// symbolic-ref, for-each-ref) are context-aware and bounded by the pending
// entry count, local branch count and this worktree's HEAD reflog; no commit
// history is scanned.
func AttributeBranchesAtContext(ctx context.Context, r gitutil.Repo, entries []logschema.Entry, excludeHeadCommit string, now time.Time) ([]logschema.Entry, error) {
	if len(entries) == 0 {
		return make([]logschema.Entry, 0), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stateNow, err := currentBranchNameContext(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	localBranches, err := localBranchNamesContext(ctx, r)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	events, reflogOK, droppedOrphanStart, err := readWorktreeHeadReflogContext(ctx, r, excludeHeadCommit)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if droppedOrphanStart {
		// Pre-commit HEAD was unborn on the orphan branch; the branch ref did
		// not exist yet, and the current branch/ref must not leak backwards.
		if stateNow != "" {
			delete(localBranches, stateNow)
		}
		stateNow = ""
	}
	return attributeEntriesFromReflogAtContext(ctx, entries, events, reflogOK, stateNow, localBranches, now)
}

// attributeEntriesFromReflog is the pure attribution core shared by
// commit-msg and post-commit (post-commit excludes its own HEAD event before
// calling it). reflogOK false means the reflog was missing/unreadable and all
// entries resolve to explicit unknown. No clock is passed here, so legacy
// callers/tests attribute without the future-skew guard; production hooks use
// attributeEntriesFromReflogAt with the same clock as the pollutant filters.
func attributeEntriesFromReflog(entries []logschema.Entry, events []reflogEvent, reflogOK bool, stateNow string, localBranches map[string]bool) []logschema.Entry {
	return attributeEntriesFromReflogAt(entries, events, reflogOK, stateNow, localBranches, time.Time{})
}

// attributeEntriesFromReflogAt applies the future-skew guard when now is
// non-zero: an unattributed entry timestamped after now gets explicit unknown
// instead of a reflog-inferred branch.
func attributeEntriesFromReflogAt(entries []logschema.Entry, events []reflogEvent, reflogOK bool, stateNow string, localBranches map[string]bool, now time.Time) []logschema.Entry {
	out, _ := attributeEntriesFromReflogAtContext(context.Background(), entries, events, reflogOK, stateNow, localBranches, now)
	return out
}

// attributeEntriesFromReflogAtContext is attributeEntriesFromReflogAt with
// cancellation checkpoints for the commit-path timeout: before/after reflog
// state inference (linear in reflog events) and per pending entry. Entry
// timestamp parsing/assignment is bounded by the pending entry count.
func attributeEntriesFromReflogAtContext(ctx context.Context, entries []logschema.Entry, events []reflogEvent, reflogOK bool, stateNow string, localBranches map[string]bool, now time.Time) ([]logschema.Entry, error) {
	out := make([]logschema.Entry, len(entries))
	copy(out, entries)
	if len(out) == 0 {
		return out, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var postStates []string
	if reflogOK && len(events) > 0 {
		var err error
		postStates, err = computeReflogStatesContext(ctx, events, stateNow, localBranches)
		if err != nil {
			return nil, err
		}
	}
	for i := range out {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &out[i]
		// The writer stamps the current schema version on every entry written.
		e.SchemaVersion = logschema.SchemaVersion
		if e.BranchBasis != "" {
			continue
		}
		branch := ""
		if ts, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
			futureSkew := !now.IsZero() && ts.After(now)
			if !futureSkew && reflogOK && len(events) > 0 {
				branch = stateAtTimestamp(events, postStates, ts)
			}
		}
		if branch != "" {
			e.Branch = branch
			e.BranchBasis = logschema.BranchBasisReflog
		} else {
			e.Branch = ""
			e.BranchBasis = logschema.BranchBasisUnknown
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// branchAttributionWarning returns a warn-only banner message when pending
// entries span a branch switch or include entries attributed to a branch
// other than the commit's branch. It is value-free: no branch names, prompt
// text or other entry content are echoed. An empty result means no warning.
func branchAttributionWarning(entries []logschema.Entry, commitBranch string) string {
	knownBranches := map[string]bool{}
	unknownCount := 0
	offBranch := 0
	for _, e := range entries {
		if e.Branch != "" {
			knownBranches[e.Branch] = true
			if commitBranch != "" && e.Branch != commitBranch {
				offBranch++
			}
		} else if e.BranchBasis == logschema.BranchBasisUnknown {
			unknownCount++
		}
	}
	spansSwitch := len(knownBranches) > 1
	if !spansSwitch && offBranch == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("pending entries ")
	switch {
	case spansSwitch && offBranch > 0:
		b.WriteString("span a branch switch and include entries attributed to a different branch than this commit")
	case spansSwitch:
		b.WriteString("span a branch switch")
	default:
		b.WriteString("include entries attributed to a different branch than this commit")
	}
	b.WriteString("; entries were attributed individually from this worktree's HEAD reflog, and entries whose branch could not be determined are marked unknown")
	if unknownCount > 0 {
		fmt.Fprintf(&b, " (%d of %d entries unknown)", unknownCount, len(entries))
	}
	fmt.Fprintf(&b, "; all %d entries were attached to this commit — splitting or holding off-branch entries is not implemented yet and no prompts are dropped", len(entries))
	return b.String()
}

// currentBranchNameContext returns the worktree's attached branch only when
// HEAD resolves to a commit. A detached HEAD and an unborn/orphan branch both
// return "", so neither can be used to guess earlier interval attribution.
func currentBranchNameContext(ctx context.Context, r gitutil.Repo) (string, error) {
	if _, err := r.RunStringContext(ctx, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", nil
	}
	out, err := r.RunStringContext(ctx, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", nil
	}
	out = strings.TrimSpace(out)
	const prefix = "refs/heads/"
	if !strings.HasPrefix(out, prefix) {
		return "", nil
	}
	name := strings.TrimPrefix(out, prefix)
	if !logschema.IsValidBranchName(name) {
		return "", nil
	}
	return name, nil
}

// localBranchNamesContext returns the repository's current local branch short
// names. It is used only as evidence that a reflog checkout "from" branch
// actually exists/was established (an orphan branch left while unborn never
// does).
func localBranchNamesContext(ctx context.Context, r gitutil.Repo) (map[string]bool, error) {
	out, err := r.RunStringContext(ctx, "for-each-ref", "--format=%(refname)", "refs/heads")
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return map[string]bool{}, nil
	}
	names := map[string]bool{}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "refs/heads/") {
			names[strings.TrimPrefix(line, "refs/heads/")] = true
		}
	}
	return names, nil
}

// readWorktreeHeadReflog reads this worktree's own HEAD reflog. In a normal
// clone that is .git/logs/HEAD; in a linked worktree r.GitDir is
// .git/worktrees/<name> so this resolves to its per-worktree log and never
// falls back to another worktree's or the main repository's reflog. A missing,
// unreadable, empty or malformed reflog is not an error: ok is false or the
// event list is empty, and attribution yields explicit unknown.
//
// When excludeHeadCommit is set (post-commit), the trailing reflog line whose
// new OID is that commit is dropped before parsing so the new commit's own
// HEAD event is invisible to attribution and validation (including monotonic
// timestamp checks) sees exactly the reflog commit-msg saw. droppedOrphanStart
// reports that the dropped event was an orphan branch's initial commit, which
// post-commit must treat as the pre-commit unborn-HEAD boundary.
func readWorktreeHeadReflog(r gitutil.Repo, excludeHeadCommit string) (events []reflogEvent, ok bool, droppedOrphanStart bool) {
	events, ok, droppedOrphanStart, _ = readWorktreeHeadReflogContext(context.Background(), r, excludeHeadCommit)
	return events, ok, droppedOrphanStart
}

// readWorktreeHeadReflogContext is readWorktreeHeadReflog with cancellation
// checkpoints around the local file read, trailing-event removal and parse.
// The single local reflog read/split is not preemptible mid-syscall; its size
// is this worktree's HEAD reflog, parsed linearly with periodic ctx checks.
func readWorktreeHeadReflogContext(ctx context.Context, r gitutil.Repo, excludeHeadCommit string) (events []reflogEvent, ok bool, droppedOrphanStart bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, false, err
	}
	path := filepath.Join(r.GitDir, "logs", "HEAD")
	data, err := os.ReadFile(path)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, false, ctx.Err()
		}
		return nil, false, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, false, false, err
	}
	if excludeHeadCommit != "" {
		data, droppedOrphanStart = dropTrailingReflogEventForCommit(data, excludeHeadCommit)
		if err := ctx.Err(); err != nil {
			return nil, false, droppedOrphanStart, err
		}
	}
	events, ok, err = parseHeadReflogContext(ctx, data)
	if err != nil {
		return nil, false, droppedOrphanStart, err
	}
	if !ok {
		return nil, false, droppedOrphanStart, nil
	}
	return events, true, droppedOrphanStart, nil
}

// dropTrailingReflogEventForCommit removes the trailing reflog line whose new
// OID matches headCommit and reports whether that event was an initial
// (orphan/root) commit.
func dropTrailingReflogEventForCommit(data []byte, headCommit string) ([]byte, bool) {
	lines := strings.Split(string(data), "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end == 0 {
		return data, false
	}
	last := strings.TrimSuffix(lines[end-1], "\r")
	meta, action, _ := strings.Cut(last, "\t")
	fields := strings.Fields(meta)
	if len(fields) < 2 || !strings.EqualFold(fields[1], headCommit) {
		return data, false
	}
	droppedOrphanStart := isInitialCommitAction(action)
	kept := lines[:end-1]
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if len(kept) == 0 {
		return nil, droppedOrphanStart
	}
	return []byte(strings.Join(kept, "\n") + "\n"), droppedOrphanStart
}

func parseHeadReflog(data []byte) ([]reflogEvent, bool) {
	events, ok, _ := parseHeadReflogContext(context.Background(), data)
	return events, ok
}

// parseHeadReflogContext is parseHeadReflog with periodic cancellation
// checkpoints (every 256 reflog lines and before/after the parse).
func parseHeadReflogContext(ctx context.Context, data []byte) (events []reflogEvent, ok bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	lines := strings.Split(string(data), "\n")
	events = make([]reflogEvent, 0, len(lines))
	for index, raw := range lines {
		if index%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		meta, action, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			return nil, false, nil
		}
		oldOID := strings.ToLower(fields[0])
		newOID := strings.ToLower(fields[1])
		if !isFullOID(oldOID) || !isFullOID(newOID) {
			return nil, false, nil
		}
		tz := fields[len(fields)-1]
		if !isReflogTZ(tz) {
			return nil, false, nil
		}
		sec, perr := strconv.ParseInt(fields[len(fields)-2], 10, 64)
		if perr != nil {
			return nil, false, nil
		}
		ts := time.Unix(sec, 0).UTC()
		if len(events) > 0 && ts.Before(events[len(events)-1].timestamp) {
			// Clock skew / out-of-order reflog timestamps make interval
			// attribution ambiguous; treat the whole reflog as unusable.
			return nil, false, nil
		}
		kind, fromRaw, toRaw, fromBranch, afterBranch := classifyReflogAction(action)
		if kind == reflogPreserve && isInitialCommitAction(action) {
			kind = reflogOrphanStart
		}
		events = append(events, reflogEvent{
			oldOID:      oldOID,
			newOID:      newOID,
			timestamp:   ts,
			action:      action,
			kind:        kind,
			fromRaw:     fromRaw,
			toRaw:       toRaw,
			fromBranch:  fromBranch,
			afterBranch: afterBranch,
		})
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return events, true, nil
}

func isFullOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func isReflogTZ(tz string) bool {
	if len(tz) != 5 || (tz[0] != '+' && tz[0] != '-') {
		return false
	}
	for i := 1; i < len(tz); i++ {
		if tz[i] < '0' || tz[i] > '9' {
			return false
		}
	}
	return true
}

// resolveBranchDescriptor resolves a checkout reflog token ("from" or "to")
// to a short branch name. Detached HEAD tokens are full object ids (40 or 64
// hex) or HEAD and resolve to unknown; valid branch names such as `@`,
// hex-looking names (`cafe`, `deadbeef`) and refs/heads-shaped names are not
// over-rejected. A literal branch named `refs/heads/<x>` (whose short name is
// that string) is preferred when it exists; otherwise `refs/heads/<x>` parses
// to branch `<x>`. Other refs namespaces (tags/remotes) are conservative
// unknown.
func resolveBranchDescriptor(raw string, localBranches map[string]bool) string {
	if raw == "" || raw == "HEAD" {
		return ""
	}
	if isFullOID(raw) {
		return ""
	}
	if strings.HasPrefix(raw, "refs/heads/") {
		if localBranches[raw] {
			return raw
		}
		name := strings.TrimPrefix(raw, "refs/heads/")
		if logschema.IsValidBranchName(name) {
			return name
		}
		return ""
	}
	if strings.HasPrefix(raw, "refs/") {
		return ""
	}
	if !logschema.IsValidBranchName(raw) {
		return ""
	}
	return raw
}

func classifyReflogAction(action string) (kind reflogEventKind, fromRaw, toRaw, fromBranch, afterBranch string) {
	if action == "" {
		// git worktree add writes an initial message-less HEAD reflog line; it
		// establishes HEAD state without naming a branch, so it preserves state
		// (and neighboring evidence or the current branch supplies the name).
		return reflogPreserve, "", "", "", ""
	}
	if strings.HasPrefix(action, "checkout:") {
		if strings.HasPrefix(action, reflogCheckoutPrefix) {
			rest := strings.TrimPrefix(action, reflogCheckoutPrefix)
			parts := strings.Fields(rest)
			if len(parts) == 3 && parts[1] == "to" {
				return reflogCheckout, parts[0], parts[2], "", ""
			}
		}
		return reflogBarrier, "", "", "", ""
	}
	if strings.HasPrefix(action, reflogRenamePrefix) {
		rest := strings.TrimPrefix(action, reflogRenamePrefix)
		parts := strings.SplitN(rest, " to refs/heads/", 2)
		if len(parts) == 2 {
			oldBranch := strings.TrimSpace(parts[0])
			newBranch := strings.TrimSpace(parts[1])
			if logschema.IsValidBranchName(oldBranch) && logschema.IsValidBranchName(newBranch) {
				return reflogRename, "", "", oldBranch, newBranch
			}
		}
		return reflogBarrier, "", "", "", ""
	}
	if strings.HasPrefix(action, "Branch:") {
		return reflogBarrier, "", "", "", ""
	}
	if strings.HasPrefix(action, "rebase") {
		// finish/abort/quit (and any form that explicitly reports returning to
		// the original branch) restore a confirmed branch; other rebase
		// transitions (start/pick/squash/edit) keep the detached rebase
		// interval ambiguous.
		if idx := strings.Index(action, reflogRebaseRefsHeads); idx > 0 {
			branch := strings.TrimSpace(action[idx+len(reflogRebaseRefsHeads):])
			if logschema.IsValidBranchName(branch) {
				return reflogSetBranch, "", "", "", branch
			}
		}
		return reflogBarrier, "", "", "", ""
	}
	if strings.HasPrefix(action, "pull") && strings.Contains(action, "rebase") {
		return reflogBarrier, "", "", "", ""
	}
	switch {
	case isCommitAction(action),
		strings.HasPrefix(action, "merge "), strings.HasPrefix(action, "merge:"),
		strings.HasPrefix(action, "reset:"),
		strings.HasPrefix(action, "pull:"), strings.HasPrefix(action, "pull "),
		strings.HasPrefix(action, "cherry-pick:"), strings.HasPrefix(action, "revert:"),
		strings.HasPrefix(action, "am:"), strings.HasPrefix(action, "clone:"):
		return reflogPreserve, "", "", "", ""
	default:
		return reflogBarrier, "", "", "", ""
	}
}

func isCommitAction(action string) bool {
	if strings.HasPrefix(action, "commit:") {
		return true
	}
	return strings.HasPrefix(action, "commit (") && strings.Contains(action, "):")
}

func isInitialCommitAction(action string) bool {
	return strings.HasPrefix(action, "commit (initial)")
}

func isOriginReflogAction(action string) bool {
	return strings.HasPrefix(action, "commit (initial):") || strings.HasPrefix(action, "clone:")
}

// computeReflogStates returns the conservatively inferred branch active after
// each reflog event ("" means unknown). State-preserving events (commits,
// merges, resets, pulls, cherry-picks, clones) share a segment with the
// preceding event, so the same inferred branch covers the whole segment.
// Checkout events are separated but constrain the segment before them via
// their authoritative "from" descriptor, which must be an established local
// branch (or a currently existing ref); detached/full-OID tokens and
// unestablished branch names (notably an unborn orphan branch being left)
// force unknown rather than guess. Branch renames ("Branch: renamed
// refs/heads/<old> to refs/heads/<new>", written twice for the checked-out
// branch) are confirmed old->new transitions. An initial/root commit
// (`commit (initial)`) is an orphan-start boundary: when it follows prior
// history, the unlogged `checkout --orphan` switch makes the interval after
// the previous event ambiguous (unknown), and its own segment is anchored
// only by later reflog evidence or the attached current branch at/after that
// commit. Unknown transitions (rebase internals and unrecognized actions),
// detached/ambiguous states, and conflicting candidates force unknown; the
// newest event is anchored by the worktree's current attached branch only
// where it is attached to a commit and confirmed for that segment.
func computeReflogStates(events []reflogEvent, stateNow string, localBranches map[string]bool) []string {
	post, _ := computeReflogStatesContext(context.Background(), events, stateNow, localBranches)
	return post
}

// computeReflogStatesContext is computeReflogStates with cancellation
// checkpoints (linear in reflog events: per loop pass/periodic checks).
func computeReflogStatesContext(ctx context.Context, events []reflogEvent, stateNow string, localBranches map[string]bool) ([]string, error) {
	n := len(events)
	if n == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seg := make([]int, n)
	segCount := 1
	seg[0] = 0
	for i := 1; i < n; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if events[i].kind == reflogPreserve {
			seg[i] = seg[i-1]
		} else {
			seg[i] = segCount
			segCount++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Branch-name evidence established before each event: current local refs
	// plus names introduced by earlier reflog events (checkout destinations,
	// renames, rebase returns). A checkout "from" branch that was never
	// established (for example an unborn orphan branch) cannot confirm state.
	established := make(map[string]bool, len(localBranches))
	for b := range localBranches {
		established[b] = true
	}
	fromResolved := make([]string, n)
	fromEstablished := make([]bool, n)
	for i := 0; i < n; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		ev := events[i]
		switch ev.kind {
		case reflogCheckout:
			fromBranch := resolveBranchDescriptor(ev.fromRaw, localBranches)
			fromResolved[i] = fromBranch
			if fromBranch != "" && established[fromBranch] {
				fromEstablished[i] = true
			}
			if toBranch := resolveBranchDescriptor(ev.toRaw, localBranches); toBranch != "" {
				established[toBranch] = true
			}
			if fromEstablished[i] {
				established[fromBranch] = true
			}
		case reflogRename:
			if ev.fromBranch != "" {
				established[ev.fromBranch] = true
			}
			if ev.afterBranch != "" {
				established[ev.afterBranch] = true
			}
		case reflogSetBranch:
			if ev.afterBranch != "" {
				established[ev.afterBranch] = true
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	candidates := make([]map[string]bool, segCount)
	for i := range candidates {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		candidates[i] = map[string]bool{}
	}
	forcedUnknown := make([]bool, segCount)
	addBranch := func(idx int, branch string) {
		if branch != "" {
			candidates[idx][branch] = true
		}
	}
	forceUnknown := func(idx int) {
		forcedUnknown[idx] = true
	}

	// The newest event leaves HEAD in the worktree's current state only when
	// that state is confirmed for the newest segment.
	last := events[n-1]
	lastSeg := seg[n-1]
	switch last.kind {
	case reflogSetBranch, reflogRename:
		if last.afterBranch == "" {
			forceUnknown(lastSeg)
		} else {
			addBranch(lastSeg, last.afterBranch)
			if stateNow != last.afterBranch {
				forceUnknown(lastSeg)
			}
		}
	case reflogBarrier:
		forceUnknown(lastSeg)
	default: // preserve, checkout, orphanStart
		if stateNow != "" {
			addBranch(lastSeg, stateNow)
		} else {
			forceUnknown(lastSeg)
		}
	}

	// Each checkout event authoritatively states the branch/state just before
	// it: a branch name when attached and established, a full OID or HEAD when
	// detached, or an unconfirmed orphan name (unknown). A rename event is a
	// confirmed old -> new transition. An initial/root commit after prior
	// history marks an unlogged orphan switch whose timing makes the interval
	// after the previous event ambiguous.
	for i := 1; i < n; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		ev := events[i]
		switch ev.kind {
		case reflogCheckout:
			if fromResolved[i] != "" && fromEstablished[i] {
				addBranch(seg[i-1], fromResolved[i])
			} else {
				forceUnknown(seg[i-1])
			}
		case reflogRename:
			if ev.fromBranch != "" {
				addBranch(seg[i-1], ev.fromBranch)
			} else {
				forceUnknown(seg[i-1])
			}
		case reflogOrphanStart:
			forceUnknown(seg[i-1])
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		switch events[i].kind {
		case reflogSetBranch:
			if events[i].afterBranch != "" {
				addBranch(seg[i], events[i].afterBranch)
			} else {
				forceUnknown(seg[i])
			}
		case reflogRename:
			if events[i].afterBranch != "" {
				addBranch(seg[i], events[i].afterBranch)
			} else {
				forceUnknown(seg[i])
			}
		case reflogBarrier:
			forceUnknown(seg[i])
		}
	}

	// If the reflog starts at repo/worktree origin (initial commit or clone)
	// and no other evidence fixes the starting segment, the current attached
	// branch is the branch throughout that initial segment.
	originStart := events[0].kind == reflogOrphanStart ||
		(events[0].kind == reflogPreserve && isOriginReflogAction(events[0].action))
	if originStart && stateNow != "" {
		s := seg[0]
		if !forcedUnknown[s] && len(candidates[s]) == 0 {
			addBranch(s, stateNow)
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	segState := make([]string, segCount)
	for s := 0; s < segCount; s++ {
		if s%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if forcedUnknown[s] || len(candidates[s]) != 1 {
			segState[s] = ""
			continue
		}
		for b := range candidates[s] {
			segState[s] = b
		}
	}
	post := make([]string, n)
	for i := range post {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		post[i] = segState[seg[i]]
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return post, nil
}

// stateAtTimestamp returns the inferred branch active at promptTime, or "".
// Reflog timestamps have one-second resolution, so an entry inside the same
// UTC second as a state-changing event is ambiguous: it is attributed only
// when every candidate state in that second agrees; otherwise unknown. An
// entry timestamp before the oldest reflog record is also unknown.
func stateAtTimestamp(events []reflogEvent, post []string, promptTime time.Time) string {
	if len(events) == 0 || len(post) != len(events) {
		return ""
	}
	t := promptTime.UTC()
	if t.Before(events[0].timestamp) {
		return ""
	}
	promptSec := t.Truncate(time.Second)
	baseIdx := -1
	sameSecond := make([]int, 0, 2)
	for i, e := range events {
		switch {
		case e.timestamp.Before(promptSec):
			baseIdx = i
		case e.timestamp.Equal(promptSec):
			sameSecond = append(sameSecond, i)
		default:
			goto evaluated
		}
	}
evaluated:
	if baseIdx < 0 {
		return ""
	}
	base := post[baseIdx]
	if base == "" {
		return ""
	}
	for _, idx := range sameSecond {
		if post[idx] != base {
			return ""
		}
	}
	return base
}
