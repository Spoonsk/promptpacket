package transport

import (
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
// detached, expired, unreadable or out-of-range intervals become the explicit
// "unknown" value.

type reflogEventKind int

const (
	reflogPreserve reflogEventKind = iota
	reflogCheckout
	reflogSetBranch
	reflogBarrier
)

type reflogEvent struct {
	oldOID      string
	newOID      string
	timestamp   time.Time
	action      string
	kind        reflogEventKind
	fromBranch  string // reflogCheckout: branch active before the checkout, "" when detached/unknown
	afterBranch string // reflogSetBranch: branch returned to (e.g. rebase finish)
}

const (
	reflogCheckoutPrefix     = "checkout: moving from "
	reflogRebaseFinishPrefix = "rebase (finish): returning to refs/heads/"
)

// AttributeBranches returns a copy of entries stamped with the current schema
// version and with the optional branch/branchBasis fields populated. Entries
// that already carry an explicit branchBasis (for example a future
// capture-time "capture" stamp or an explicit "unknown") keep their values.
//
// excludeHeadCommit is the post-commit commit SHA: its own HEAD reflog event
// is ignored so attribution is identical to what commit-msg saw before the
// commit (and therefore the trailer hash matches). commit-msg passes "".
func AttributeBranches(r gitutil.Repo, entries []logschema.Entry, excludeHeadCommit string) []logschema.Entry {
	if len(entries) == 0 {
		return make([]logschema.Entry, 0)
	}
	stateNow := currentBranchName(r)
	events, reflogOK := readWorktreeHeadReflog(r, excludeHeadCommit)
	return attributeEntriesFromReflog(entries, events, reflogOK, stateNow)
}

// attributeEntriesFromReflog is the pure attribution core shared by
// commit-msg and post-commit (post-commit excludes its own HEAD event before
// calling it). reflogOK false means the reflog was missing/unreadable and all
// entries resolve to explicit unknown.
func attributeEntriesFromReflog(entries []logschema.Entry, events []reflogEvent, reflogOK bool, stateNow string) []logschema.Entry {
	out := make([]logschema.Entry, len(entries))
	copy(out, entries)
	if len(out) == 0 {
		return out
	}
	var postStates []string
	if reflogOK && len(events) > 0 {
		postStates = computeReflogStates(events, stateNow)
	}
	for i := range out {
		e := &out[i]
		// The writer stamps the current schema version on every entry written.
		e.SchemaVersion = logschema.SchemaVersion
		if e.BranchBasis != "" {
			continue
		}
		branch := ""
		if reflogOK && len(events) > 0 {
			if ts, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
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
	return out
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

func currentBranchName(r gitutil.Repo) string {
	out, err := r.RunString("symbolic-ref", "-q", "HEAD")
	if err != nil {
		return ""
	}
	out = strings.TrimSpace(out)
	const prefix = "refs/heads/"
	if !strings.HasPrefix(out, prefix) {
		return ""
	}
	name := strings.TrimPrefix(out, prefix)
	if !logschema.IsValidBranchName(name) {
		return ""
	}
	return name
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
// timestamp checks) sees exactly the reflog commit-msg saw.
func readWorktreeHeadReflog(r gitutil.Repo, excludeHeadCommit string) ([]reflogEvent, bool) {
	path := filepath.Join(r.GitDir, "logs", "HEAD")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	if excludeHeadCommit != "" {
		data = dropTrailingReflogEventForCommit(data, excludeHeadCommit)
	}
	return parseHeadReflog(data)
}

func dropTrailingReflogEventForCommit(data []byte, headCommit string) []byte {
	lines := strings.Split(string(data), "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end == 0 {
		return data
	}
	last := strings.TrimSuffix(lines[end-1], "\r")
	meta, _, _ := strings.Cut(last, "\t")
	fields := strings.Fields(meta)
	if len(fields) < 2 || !strings.EqualFold(fields[1], headCommit) {
		return data
	}
	kept := lines[:end-1]
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	if len(kept) == 0 {
		return nil
	}
	return []byte(strings.Join(kept, "\n") + "\n")
}

func parseHeadReflog(data []byte) ([]reflogEvent, bool) {
	lines := strings.Split(string(data), "\n")
	events := make([]reflogEvent, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if line == "" {
			continue
		}
		meta, action, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			return nil, false
		}
		oldOID := strings.ToLower(fields[0])
		newOID := strings.ToLower(fields[1])
		if !isFullOID(oldOID) || !isFullOID(newOID) {
			return nil, false
		}
		tz := fields[len(fields)-1]
		if !isReflogTZ(tz) {
			return nil, false
		}
		sec, err := strconv.ParseInt(fields[len(fields)-2], 10, 64)
		if err != nil {
			return nil, false
		}
		ts := time.Unix(sec, 0).UTC()
		if len(events) > 0 && ts.Before(events[len(events)-1].timestamp) {
			// Clock skew / out-of-order reflog timestamps make interval
			// attribution ambiguous; treat the whole reflog as unusable.
			return nil, false
		}
		kind, fromBranch, afterBranch := classifyReflogAction(action)
		events = append(events, reflogEvent{
			oldOID:      oldOID,
			newOID:      newOID,
			timestamp:   ts,
			action:      action,
			kind:        kind,
			fromBranch:  fromBranch,
			afterBranch: afterBranch,
		})
	}
	return events, true
}

func isFullOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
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

func looksLikeHexOID(s string) bool {
	if len(s) < 4 {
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

// branchDescriptor resolves the "from" field of a checkout reflog message to
// a branch name. Git writes the full object id (or HEAD) when HEAD was
// detached, so anything that is not a valid branch shape resolves to unknown.
func branchDescriptor(raw string) string {
	if raw == "" || raw == "HEAD" || raw == "@" {
		return ""
	}
	if strings.HasPrefix(raw, "refs/") || looksLikeHexOID(raw) {
		return ""
	}
	if !logschema.IsValidBranchName(raw) {
		return ""
	}
	return raw
}

func classifyReflogAction(action string) (kind reflogEventKind, fromBranch, afterBranch string) {
	if action == "" {
		// git worktree add writes an initial message-less HEAD reflog line; it
		// establishes HEAD state without naming a branch, so it preserves state
		// (and neighboring evidence or the current branch supplies the name).
		return reflogPreserve, "", ""
	}
	if strings.HasPrefix(action, "checkout:") {
		if strings.HasPrefix(action, reflogCheckoutPrefix) {
			rest := strings.TrimPrefix(action, reflogCheckoutPrefix)
			parts := strings.Fields(rest)
			if len(parts) == 3 && parts[1] == "to" {
				return reflogCheckout, branchDescriptor(parts[0]), ""
			}
		}
		return reflogBarrier, "", ""
	}
	if strings.HasPrefix(action, reflogRebaseFinishPrefix) {
		branch := strings.TrimSpace(strings.TrimPrefix(action, reflogRebaseFinishPrefix))
		if logschema.IsValidBranchName(branch) {
			return reflogSetBranch, "", branch
		}
		return reflogBarrier, "", ""
	}
	if strings.HasPrefix(action, "rebase") {
		return reflogBarrier, "", ""
	}
	if strings.HasPrefix(action, "pull") && strings.Contains(action, "rebase") {
		return reflogBarrier, "", ""
	}
	switch {
	case isCommitAction(action),
		strings.HasPrefix(action, "merge "), strings.HasPrefix(action, "merge:"),
		strings.HasPrefix(action, "reset:"),
		strings.HasPrefix(action, "pull:"), strings.HasPrefix(action, "pull "),
		strings.HasPrefix(action, "cherry-pick:"), strings.HasPrefix(action, "revert:"),
		strings.HasPrefix(action, "am:"), strings.HasPrefix(action, "clone:"):
		return reflogPreserve, "", ""
	default:
		return reflogBarrier, "", ""
	}
}

func isCommitAction(action string) bool {
	if strings.HasPrefix(action, "commit:") {
		return true
	}
	return strings.HasPrefix(action, "commit (") && strings.Contains(action, "):")
}

func isOriginReflogAction(action string) bool {
	return strings.HasPrefix(action, "commit (initial):") || strings.HasPrefix(action, "clone:")
}

// computeReflogStates returns the conservatively inferred branch active after
// each reflog event ("" means unknown). State-preserving events (commits,
// merges, resets, pulls, cherry-picks, clones) share a segment with the
// preceding event, so the same inferred branch covers the whole segment;
// checkout events are separated but constrain the segment before them via
// their authoritative "from" descriptor; unknown transitions (rebase and
// unrecognized actions) and detached/ambiguous states force unknown; the
// newest event is anchored by the worktree's current attached branch (or
// detached/unknown). Conflicting non-empty candidates also resolve to unknown.
func computeReflogStates(events []reflogEvent, stateNow string) []string {
	n := len(events)
	if n == 0 {
		return nil
	}
	seg := make([]int, n)
	segCount := 1
	seg[0] = 0
	for i := 1; i < n; i++ {
		if events[i].kind == reflogPreserve {
			seg[i] = seg[i-1]
		} else {
			seg[i] = segCount
			segCount++
		}
	}
	candidates := make([]map[string]bool, segCount)
	for i := range candidates {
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

	// The newest event leaves HEAD in the worktree's current state.
	lastSeg := seg[n-1]
	switch events[n-1].kind {
	case reflogSetBranch:
		if events[n-1].afterBranch != "" {
			addBranch(lastSeg, events[n-1].afterBranch)
			if stateNow != "" && stateNow != events[n-1].afterBranch {
				forceUnknown(lastSeg)
			}
		} else {
			forceUnknown(lastSeg)
		}
	case reflogBarrier:
		forceUnknown(lastSeg)
	default: // preserve or checkout
		if stateNow != "" {
			addBranch(lastSeg, stateNow)
		} else {
			forceUnknown(lastSeg)
		}
	}

	// Each checkout event authoritatively states the branch/state just before
	// it: a branch name when attached, a full OID or HEAD when detached.
	for i := 1; i < n; i++ {
		if events[i].kind != reflogCheckout {
			continue
		}
		if events[i].fromBranch != "" {
			addBranch(seg[i-1], events[i].fromBranch)
		} else {
			forceUnknown(seg[i-1])
		}
	}
	for i := 0; i < n; i++ {
		switch events[i].kind {
		case reflogSetBranch:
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
	if events[0].kind == reflogPreserve && isOriginReflogAction(events[0].action) && stateNow != "" {
		s := seg[0]
		if !forcedUnknown[s] && len(candidates[s]) == 0 {
			addBranch(s, stateNow)
		}
	}

	segState := make([]string, segCount)
	for s := 0; s < segCount; s++ {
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
		post[i] = segState[seg[i]]
	}
	return post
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
