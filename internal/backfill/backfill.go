// Package backfill reconstructs prompt-log git notes for existing commits
// when capture was missed (hooks/config not active yet or a harness storage
// format was not yet readable). It reads local harness session data through
// the same capture providers and redaction engine, attributes prompts to
// commits in a requested range, and attaches notes without rewriting history.
package backfill

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/publish"
	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/transport"
)

// PrivacyLayerUnavailableError is the shared value-free refusal text used by
// explicit backfill calls (CLI pre-check and direct Run defense-in-depth) when
// a configured org policy is not in force or a required repo/org redaction
// layer cannot be loaded/verified. It writes no prompt log/notes/watermark and
// attempts no remote publication; restoration is via explicit re-pull/backfill.
const PrivacyLayerUnavailableError = "configured repository/org privacy layer is not in force; no prompt log written and no remote publication attempted; restore connectivity and re-pull policy/rules with promptpacket init, then retry (after restoration, promptpacket backfill can attach missed commits)"

// Options controls one backfill run.
type Options struct {
	Repo                gitutil.Repo
	CommonGitDir        string
	Range               string // git range (e.g. main..HEAD) or single commit-ish (default HEAD); mutually exclusive with Branch/Base
	Branch              string // optional target branch for <base>..<branch> targeting; requires Base and excludes Range
	Base                string // optional explicit base ref for <base>..<branch> targeting; requires Branch and excludes Range
	RuleSets            []*redaction.RuleSet
	ReasoningTailLength int
	OmitReasoningTail   bool
	OrchestratorMatcher orchestrator.Matcher
	StaleWindowDays     int
	IncludeStale        bool // bypass only the attachStaleWindowDays entry cutoff for this run (existing notes/watermark gate unchanged)
	Now                 time.Time
	DryRun              bool
	Push                bool
	Remote              string
	Providers           []capture.Provider
	ProviderLocations   map[string][]string
}

// Attachment is one commit that received a backfilled note. It carries no
// prompt text.
type Attachment struct {
	Commit      string `json:"commit"`
	ShortCommit string `json:"shortCommit"`
	Entries     int    `json:"entries"`
}

// Result is the value-free result of a backfill run.
type Result struct {
	Range                     string       `json:"range"`
	DryRun                    bool         `json:"dryRun"`
	IncludeStale              bool         `json:"includeStale"`
	CommitsConsidered         int          `json:"commitsConsidered"`
	CommitsAttached           int          `json:"commitsAttached"`
	EntriesAttached           int          `json:"entriesAttached"`
	CommitsAlreadyLogged      int          `json:"commitsAlreadyLogged"`
	EntriesSkipped            int          `json:"entriesSkipped"`
	ExcludedCount             int          `json:"excludedCount,omitempty"`
	Attachments               []Attachment `json:"attachments,omitempty"`
	Warnings                  []string     `json:"warnings,omitempty"`
	Pushed                    bool         `json:"pushed,omitempty"`
	PushRemote                string       `json:"pushRemote,omitempty"`
	PublicationStatus         string       `json:"publicationStatus,omitempty"`
	PushAttempts              int          `json:"pushAttempts,omitempty"`
	MergedFromRemoteNoteCount int          `json:"mergedFromRemoteNoteCount,omitempty"`
	Reconciled                bool         `json:"reconciled,omitempty"`
	Recovery                  string       `json:"recovery,omitempty"`
}

type commitInfo struct {
	sha     string
	time    time.Time
	parents []string
}

type timedEntry struct {
	entry logschema.Entry
	ts    time.Time
}

// Run performs backfill for opts.Range. Existing notes are never overwritten;
// commits with a note are counted and left untouched. Prompt text is read raw
// only in memory and is redacted by capture before entries reach this package.
func Run(ctx context.Context, opts Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	rng, rerr := ResolveTargetRange(opts.Range, opts.Branch, opts.Base)
	if rerr != nil {
		return Result{}, rerr
	}
	res := Result{Range: rng, DryRun: opts.DryRun, IncludeStale: opts.IncludeStale}
	commonGitDir := strings.TrimSpace(opts.CommonGitDir)
	if commonGitDir == "" {
		commonGitDir = opts.Repo.CommonGitDirContext(ctx)
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	// Defense in depth for direct callers: explicit backfill must not attach
	// local notes, advance the watermark or publish while configured required
	// privacy layers are unavailable. Hooks/capture/publication already gate;
	// this uses the same shared predicate and value-free recovery message as
	// the CLI pre-check, and performs no network call.
	eff := config.Load(config.LoadOptions{RepoRoot: opts.Repo.Root, CommonGitDir: commonGitDir})
	loaded := rulelayers.Load(opts.Repo.Root, commonGitDir)
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if eff.HardError() != nil || eff.PrivacyLayerUnavailable(loaded) {
		if opts.Push {
			res.PublicationStatus = "failed"
			res.Recovery = "restore connectivity and re-pull the configured policy/rules with promptpacket init, then retry promptpacket backfill (after restoration, promptpacket backfill can attach missed commits)"
		}
		return res, errors.New(PrivacyLayerUnavailableError)
	}
	commits, err := resolveCommits(ctx, opts.Repo, rng)
	if err != nil {
		return res, err
	}
	if opts.IncludeStale {
		res.Warnings = append(res.Warnings, fmt.Sprintf("--include-stale bypassed the %d-day attachStaleWindowDays staleness cutoff for this run; stale entries were eligible for attachment (existing notes are never overwritten; watermark-advance gate unchanged)", opts.StaleWindowDays))
	}
	res.CommitsConsidered = len(commits)
	if len(commits) == 0 {
		return res, nil
	}
	baseTime := time.Time{}
	first := commits[0]
	if len(first.parents) > 0 {
		// A range base with a parent uses the parent commit time as the lower
		// bound. If the parent object/time is unreadable (for example a shallow
		// clone with a missing parent), fail loudly rather than silently
		// treating the range as root and applying an unbounded time window.
		parent := first.parents[0]
		t, terr := commitTime(ctx, opts.Repo, parent)
		if terr != nil {
			return res, fmt.Errorf("could not read parent commit time for range base %s (shallow clone or missing parent object?); refusing an unbounded backfill window", shortSHA(first.sha))
		}
		baseTime = t
	} else {
		// A shallow boundary commit is grafted by git so %P looks empty even
		// though the raw commit object has a parent; distinguish that from a
		// true root commit so a shallow clone does not open an unbounded window.
		hasRawParent, rerr := commitHasRawParent(ctx, opts.Repo, first.sha)
		if rerr != nil {
			return res, fmt.Errorf("could not inspect range base commit %s: value-free parent lookup failed", shortSHA(first.sha))
		}
		if hasRawParent {
			return res, fmt.Errorf("could not read parent commit time for range base %s (shallow clone or missing parent object?); refusing an unbounded backfill window", shortSHA(first.sha))
		}
	}
	if commitsOutOfOrder(commits) {
		// git rev-list --reverse is topology order, not guaranteed to be
		// committer-timestamp order. Timestamp windows require ascending times,
		// so sort chronologically (stable tie-break keeps rev-list order).
		sort.SliceStable(commits, func(i, j int) bool { return commits[i].time.Before(commits[j].time) })
		res.Warnings = append(res.Warnings, "backfill: commits in range were not in chronological committer-timestamp order; sorted chronologically for timestamp-window assignment")
	}

	scan, err := capture.FullScan(ctx, capture.Options{
		Repo:                opts.Repo,
		CommonGitDir:        commonGitDir,
		PendingPath:         transport.PendingPath(opts.Repo),
		RuleSets:            opts.RuleSets,
		ReasoningTailLength: opts.ReasoningTailLength,
		OmitReasoningTail:   opts.OmitReasoningTail,
		OrchestratorMatcher: opts.OrchestratorMatcher,
		Now:                 opts.Now,
		ProviderLocations:   opts.ProviderLocations,
		Providers:           opts.Providers,
	})
	if err != nil {
		return res, err
	}
	res.Warnings = append(res.Warnings, scan.Result.Warnings...)
	res.ExcludedCount = scan.Result.ExcludedCount

	excluded, exclusionWarnings := loadExcludedConversations(ctx, opts.Repo)
	res.Warnings = append(res.Warnings, exclusionWarnings...)

	entries := make([]timedEntry, 0, len(scan.Entries))
	malformedEntryTimes := 0
	for _, e := range scan.Entries {
		ts, perr := time.Parse(time.RFC3339Nano, e.Timestamp)
		if perr != nil {
			res.EntriesSkipped++
			malformedEntryTimes++
			continue
		}
		entries = append(entries, timedEntry{entry: e, ts: ts.UTC()})
	}
	if malformedEntryTimes > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("backfill: %d scanned entry(ies) had a malformed timestamp and were skipped", malformedEntryTimes))
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].ts.Equal(entries[j].ts) {
			return entries[i].ts.Before(entries[j].ts)
		}
		a, b := entries[i].entry, entries[j].entry
		if a.Conversation.Source != b.Conversation.Source {
			return a.Conversation.Source < b.Conversation.Source
		}
		if a.Conversation.ID != b.Conversation.ID {
			return a.Conversation.ID < b.Conversation.ID
		}
		return a.Sequence < b.Sequence
	})

	lowerBound := baseTime
	remaining := entries
	for _, c := range commits {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if len(c.parents) > 1 {
			// Automatic merge commits are skipped by live transport too; leave
			// pending prompts for the next ordinary commit.
			continue
		}
		_, noteExists, nerr := opts.Repo.ReadNoteContext(ctx, logschema.NoteRef, c.sha)
		if nerr != nil {
			return res, fmt.Errorf("could not read existing prompt log note for %s: %v", shortSHA(c.sha), nerr)
		}
		if noteExists {
			res.CommitsAlreadyLogged++
		}
		var bucket []timedEntry
		next := make([]timedEntry, 0, len(remaining))
		for _, te := range remaining {
			if !lowerBound.IsZero() && !te.ts.After(lowerBound) {
				// Entry predates the range (or a lower boundary) and is not
				// assigned to this commit.
				res.EntriesSkipped++
				continue
			}
			if !te.ts.After(c.time) {
				bucket = append(bucket, te)
				continue
			}
			next = append(next, te)
		}
		remaining = next
		lowerBound = c.time
		if len(bucket) == 0 {
			continue
		}
		if noteExists {
			res.EntriesSkipped += len(bucket)
			continue
		}
		kept := make([]logschema.Entry, 0, len(bucket))
		for _, te := range bucket {
			e := te.entry
			if excluded[e.Conversation.Source+"/"+e.Conversation.ID] {
				res.EntriesSkipped++
				continue
			}
			if !opts.IncludeStale && opts.StaleWindowDays > 0 && c.time.Sub(te.ts) > time.Duration(opts.StaleWindowDays)*24*time.Hour {
				res.EntriesSkipped++
				continue
			}
			kept = append(kept, e)
		}
		if len(kept) == 0 {
			continue
		}
		attributed, aerr := transport.AttributeBranchesAtContext(ctx, opts.Repo, kept, c.sha, c.time)
		if aerr != nil {
			return res, fmt.Errorf("could not attribute branches for %s: %v", shortSHA(c.sha), aerr)
		}
		// Run the same transport defensive redaction/normalization pass as the
		// live attach path (built-in + additive repo/org/local rule sets) so a
		// capture-layer redaction gap cannot land raw text in a note via backfill.
		normalized, redactionSummary, nerr := transport.NormalizeEntriesWithRulesContext(ctx, attributed, opts.RuleSets...)
		if nerr != nil {
			return res, fmt.Errorf("could not defensively redact prompt log entries for %s: %v", shortSHA(c.sha), nerr)
		}
		if redactionSummary != "" {
			res.Warnings = append(res.Warnings, "backfill transport redaction replaced sensitive text in entries before storing ("+redactionSummary+"); capture should have redacted already")
		}
		attributed = normalized
		if len(attributed) == 0 {
			continue
		}
		body, eerr := logschema.EncodeContainer(attributed)
		if eerr != nil {
			return res, fmt.Errorf("could not encode prompt log for %s: %v", shortSHA(c.sha), eerr)
		}
		if !opts.DryRun {
			if werr := opts.Repo.AddNoteContext(ctx, logschema.NoteRef, c.sha, body); werr != nil {
				if gitutil.IsNoteExistsError(werr) {
					// A note appeared concurrently after the read; the non-force
					// add refused and never overwrote it.
					res.CommitsAlreadyLogged++
					res.EntriesSkipped += len(attributed)
					res.Warnings = append(res.Warnings, "a prompt log note appeared on "+shortSHA(c.sha)+" during backfill; existing note preserved and entries skipped")
					continue
				}
				return res, fmt.Errorf("could not write prompt log note for %s: %v", shortSHA(c.sha), werr)
			}
		}
		res.CommitsAttached++
		res.EntriesAttached += len(attributed)
		res.Attachments = append(res.Attachments, Attachment{
			Commit:      c.sha,
			ShortCommit: shortSHA(c.sha),
			Entries:     len(attributed),
		})
	}
	res.EntriesSkipped += len(remaining)

	if !opts.DryRun {
		// Advance the normal capture watermark only when every scanned entry
		// was accounted for (no skipped entries: pre-range, existing-note
		// bucket, excluded or stale) and no prompt is newer than the last
		// commit processed. Otherwise leave the watermark untouched so a
		// skipped/newer prompt is not silently consumed.
		if res.EntriesSkipped == 0 && !scan.MaxEntryTimestamp().IsZero() && !scan.MaxEntryTimestamp().After(lowerBound) {
			if werr := scan.CommitWatermark(commonGitDir, opts.Now); werr != nil {
				res.Warnings = append(res.Warnings, "capture watermark could not be updated after backfill; the next capture may re-emit prompts (transport deduplicates): "+werr.Error())
			}
		}
		if opts.Push {
			remote := strings.TrimSpace(opts.Remote)
			if remote == "" {
				remote = "origin"
			}
			if strings.HasPrefix(remote, "-") || remote == "" || strings.ContainsAny(remote, " \t\r\n") {
				res.PublicationStatus = "failed"
				return res, fmt.Errorf("invalid remote name (must be a configured git remote name)")
			}
			exists, xerr := opts.Repo.NotesRefExistsContext(ctx, logschema.NoteRef)
			if xerr != nil {
				res.PublicationStatus = "failed"
				return res, fmt.Errorf("could not inspect %s before pushing: %v", logschema.NoteRef, xerr)
			}
			if !exists {
				res.PublicationStatus = "failed"
				return res, fmt.Errorf("no local %s ref exists to push", logschema.NoteRef)
			}
			// Explicit publication is the only notes push here: it goes
			// through the shared safe publication/reconciliation path
			// (non-force push only, remote notes fetched into a temporary
			// internal ref, both authors' notes reconciled, bounded retry and
			// visible publication status). --no-verify skips any installed
			// pre-push hook (which performs no remote writes anyway). The
			// obsolete pre-push recursion guard env is not used.
			pubRes, pubErr := publish.Run(ctx, publish.Options{Repo: opts.Repo, Remote: remote, Push: true})
			res.PublicationStatus = pubRes.PublicationStatus
			res.PushAttempts = pubRes.PushAttempts
			res.MergedFromRemoteNoteCount = pubRes.MergeFromRemoteNoteCount
			res.Reconciled = pubRes.Reconciled || pubRes.MergedFromRemote
			res.Recovery = pubRes.Recovery
			// Never echo an arbitrary --remote value: pubRes.Remote is set only
			// after publish validated it as a configured git remote name, and
			// stays empty for unconfigured/credential-bearing URL values.
			res.PushRemote = pubRes.Remote
			res.Pushed = pubRes.Pushed
			if pubErr != nil {
				if res.PublicationStatus == "" {
					res.PublicationStatus = "failed"
				}
				// Value-free: never echo the remote argument (it can be a URL
				// containing credentials) or git's Args/stderr.
				return res, fmt.Errorf("could not push %s to the selected remote: %v", logschema.NoteRef, pubErr)
			}
		}
	}
	return res, nil
}

// ValidateTargetRef checks an explicit --branch/--base targeting value:
// non-empty, not option-like and shaped like a valid git ref name (or literal
// HEAD; arbitrary revision expressions belong in --range). Leading/trailing
// whitespace is rejected rather than trimmed. Errors are value-free: they name
// the option and the rule but never echo the value.
func ValidateTargetRef(value, option string) error {
	if value == "" || strings.HasPrefix(value, "-") || (value != "HEAD" && !logschema.IsValidBranchName(value)) {
		return fmt.Errorf("%s must be a non-empty, non-option-like valid git ref name (no whitespace, control characters or revision syntax)", option)
	}
	return nil
}

// ResolveTargetRange resolves the effective commit range for a run. Explicit
// branch targeting requires both branch and base (no default base branch is
// inferred) and resolves deterministically to "<base>..<branch>"; it is
// mutually exclusive with an explicit range. Branch/base values are validated
// as-is (no whitespace trimming). Errors are value-free.
func ResolveTargetRange(rangeSpec, branch, base string) (string, error) {
	r := strings.TrimSpace(rangeSpec)
	if branch != "" || base != "" {
		if r != "" {
			if branch != "" {
				return "", errors.New("--branch cannot be combined with --range")
			}
			return "", errors.New("--base cannot be combined with --range")
		}
		if branch == "" {
			return "", errors.New("--base requires --branch")
		}
		if base == "" {
			return "", errors.New("--branch requires --base")
		}
		if err := ValidateTargetRef(branch, "--branch"); err != nil {
			return "", err
		}
		if err := ValidateTargetRef(base, "--base"); err != nil {
			return "", err
		}
		return base + ".." + branch, nil
	}
	if r == "" {
		return "HEAD", nil
	}
	if strings.HasPrefix(r, "-") {
		return "", errors.New("--range must be a non-empty git range or commit")
	}
	return r, nil
}

func resolveCommits(ctx context.Context, r gitutil.Repo, spec string) ([]commitInfo, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty commit range")
	}
	var shas []string
	if strings.Contains(spec, "..") {
		out, _, err := r.RunContext(ctx, "rev-list", "--reverse", spec)
		if err != nil {
			return nil, errors.New("invalid commit range")
		}
		for _, line := range strings.Split(string(out), "\n") {
			if sha := strings.TrimSpace(line); sha != "" {
				shas = append(shas, sha)
			}
		}
	} else {
		sha, err := r.RunStringContext(ctx, "rev-parse", "--verify", "--quiet", spec+"^{commit}")
		if err != nil || sha == "" {
			return nil, errors.New("invalid commit")
		}
		shas = append(shas, sha)
	}
	out := make([]commitInfo, 0, len(shas))
	for _, sha := range shas {
		line, err := r.RunStringContext(ctx, "show", "-s", "--format=%ct%x00%P", sha)
		if err != nil {
			return nil, fmt.Errorf("could not read commit %s", shortSHA(sha))
		}
		parts := strings.SplitN(strings.TrimRight(line, "\r\n"), "\x00", 2)
		if len(parts) == 0 {
			return nil, fmt.Errorf("could not read commit %s", shortSHA(sha))
		}
		secs, err := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("could not read commit time for %s", shortSHA(sha))
		}
		info := commitInfo{sha: sha, time: time.Unix(secs, 0).UTC()}
		if len(parts) == 2 {
			info.parents = strings.Fields(parts[1])
		}
		out = append(out, info)
	}
	return out, nil
}

func commitsOutOfOrder(commits []commitInfo) bool {
	for i := 0; i+1 < len(commits); i++ {
		if commits[i].time.After(commits[i+1].time) {
			return true
		}
	}
	return false
}

// commitHasRawParent inspects the raw commit object header (bypassing git's
// shallow grafts, where %P can look empty for a boundary commit). It is only
// consulted when git reports no parents, to tell a true root commit apart from
// a missing/shallow parent object.
func commitHasRawParent(ctx context.Context, r gitutil.Repo, sha string) (bool, error) {
	out, err := r.RunStringContext(ctx, "cat-file", "commit", sha)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			break
		}
		if strings.HasPrefix(line, "parent ") {
			return true, nil
		}
	}
	return false, nil
}

func commitTime(ctx context.Context, r gitutil.Repo, sha string) (time.Time, error) {
	line, err := r.RunStringContext(ctx, "show", "-s", "--format=%ct", sha)
	if err != nil {
		return time.Time{}, err
	}
	secs, perr := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
	if perr != nil {
		return time.Time{}, perr
	}
	return time.Unix(secs, 0).UTC(), nil
}

func loadExcludedConversations(ctx context.Context, r gitutil.Repo) (map[string]bool, []string) {
	out := map[string]bool{}
	values, err := r.ConfigGetAllContext(ctx, transport.ExcludeConversationConfigKey)
	var warnings []string
	if err != nil {
		warnings = append(warnings, "could not read "+transport.ExcludeConversationConfigKey+"; local conversation exclusions were not applied to backfill")
		return out, warnings
	}
	malformed := 0
	for _, raw := range values {
		v := strings.TrimSpace(raw)
		slash := strings.Index(v, "/")
		if slash <= 0 || slash == len(v)-1 {
			if v != "" {
				malformed++
			}
			continue
		}
		out[v] = true
	}
	if malformed > 0 {
		warnings = append(warnings, fmt.Sprintf("%d malformed or empty %s value(s) ignored during backfill", malformed, transport.ExcludeConversationConfigKey))
	}
	return out, warnings
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
