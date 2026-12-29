// Package backfill reconstructs prompt-log git notes for existing commits
// when capture was missed (hooks/config not active yet or a harness storage
// format was not yet readable). It reads local harness session data through
// the same capture providers and redaction engine, attributes prompts to
// commits in a requested range, and attaches notes without rewriting history.
package backfill

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/transport"
)

// Options controls one backfill run.
type Options struct {
	Repo                gitutil.Repo
	CommonGitDir        string
	Range               string // git range (e.g. main..HEAD) or single commit-ish (default HEAD)
	RuleSets            []*redaction.RuleSet
	ReasoningTailLength int
	StaleWindowDays     int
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
	Range                string       `json:"range"`
	DryRun               bool         `json:"dryRun"`
	CommitsConsidered    int          `json:"commitsConsidered"`
	CommitsAttached      int          `json:"commitsAttached"`
	EntriesAttached      int          `json:"entriesAttached"`
	CommitsAlreadyLogged int          `json:"commitsAlreadyLogged"`
	EntriesSkipped       int          `json:"entriesSkipped"`
	ExcludedCount        int          `json:"excludedCount,omitempty"`
	Attachments          []Attachment `json:"attachments,omitempty"`
	Warnings             []string     `json:"warnings,omitempty"`
	Pushed               bool         `json:"pushed,omitempty"`
	PushRemote           string       `json:"pushRemote,omitempty"`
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
	rng := strings.TrimSpace(opts.Range)
	if rng == "" {
		rng = "HEAD"
	}
	res := Result{Range: rng, DryRun: opts.DryRun}
	commonGitDir := strings.TrimSpace(opts.CommonGitDir)
	if commonGitDir == "" {
		commonGitDir = opts.Repo.CommonGitDirContext(ctx)
	}
	commits, err := resolveCommits(ctx, opts.Repo, rng)
	if err != nil {
		return res, err
	}
	res.CommitsConsidered = len(commits)
	if len(commits) == 0 {
		return res, nil
	}
	baseTime := time.Time{}
	if firstParent := firstParentOf(ctx, opts.Repo, commits[0].sha); firstParent != "" {
		if t, terr := commitTime(ctx, opts.Repo, firstParent); terr == nil {
			baseTime = t
		}
	}

	scan, err := capture.FullScan(ctx, capture.Options{
		Repo:                opts.Repo,
		CommonGitDir:        commonGitDir,
		PendingPath:         transport.PendingPath(opts.Repo),
		RuleSets:            opts.RuleSets,
		ReasoningTailLength: opts.ReasoningTailLength,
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
	for _, e := range scan.Entries {
		ts, perr := time.Parse(time.RFC3339Nano, e.Timestamp)
		if perr != nil {
			res.EntriesSkipped++
			continue
		}
		entries = append(entries, timedEntry{entry: e, ts: ts.UTC()})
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
		if len(bucket) == 0 {
			lowerBound = c.time
			continue
		}
		_, noteExists, nerr := opts.Repo.ReadNoteContext(ctx, logschema.NoteRef, c.sha)
		if nerr != nil {
			return res, fmt.Errorf("could not read existing prompt log note for %s: %v", shortSHA(c.sha), nerr)
		}
		if noteExists {
			res.CommitsAlreadyLogged++
			res.EntriesSkipped += len(bucket)
			lowerBound = c.time
			continue
		}
		kept := make([]logschema.Entry, 0, len(bucket))
		for _, te := range bucket {
			e := te.entry
			if excluded[e.Conversation.Source+"/"+e.Conversation.ID] {
				res.EntriesSkipped++
				continue
			}
			if opts.StaleWindowDays > 0 && c.time.Sub(te.ts) > time.Duration(opts.StaleWindowDays)*24*time.Hour {
				res.EntriesSkipped++
				continue
			}
			kept = append(kept, e)
		}
		lowerBound = c.time
		if len(kept) == 0 {
			continue
		}
		attributed, aerr := transport.AttributeBranchesAtContext(ctx, opts.Repo, kept, c.sha, c.time)
		if aerr != nil {
			return res, fmt.Errorf("could not attribute branches for %s: %v", shortSHA(c.sha), aerr)
		}
		body, eerr := logschema.EncodeContainer(attributed)
		if eerr != nil {
			return res, fmt.Errorf("could not encode prompt log for %s: %v", shortSHA(c.sha), eerr)
		}
		if !opts.DryRun {
			if werr := opts.Repo.WriteNoteContext(ctx, logschema.NoteRef, c.sha, body); werr != nil {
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
				return res, fmt.Errorf("invalid remote name %q", remote)
			}
			exists, xerr := opts.Repo.NotesRefExistsContext(ctx, logschema.NoteRef)
			if xerr != nil {
				return res, fmt.Errorf("could not inspect %s before pushing: %v", logschema.NoteRef, xerr)
			}
			if !exists {
				return res, fmt.Errorf("no local %s ref exists to push", logschema.NoteRef)
			}
			// --no-verify plus the recursion guard avoid racing the installed
			// pre-push notes helper (which would push the same ref itself).
			extraEnv := []string{"PROMPTPACKET_PRE_PUSH_ACTIVE=1", "GIT_TERMINAL_PROMPT=0"}
			if _, _, perr := opts.Repo.RunWithEnv(extraEnv, "push", "--no-verify", remote, logschema.NoteRef+":"+logschema.NoteRef); perr != nil {
				return res, fmt.Errorf("could not push %s to %s: %v", logschema.NoteRef, remote, perr)
			}
			res.Pushed = true
			res.PushRemote = remote
		}
	}
	return res, nil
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
			return nil, fmt.Errorf("invalid commit range %q", spec)
		}
		for _, line := range strings.Split(string(out), "\n") {
			if sha := strings.TrimSpace(line); sha != "" {
				shas = append(shas, sha)
			}
		}
	} else {
		sha, err := r.RunStringContext(ctx, "rev-parse", "--verify", "--quiet", spec+"^{commit}")
		if err != nil || sha == "" {
			return nil, fmt.Errorf("invalid commit %q", spec)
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

func firstParentOf(ctx context.Context, r gitutil.Repo, sha string) string {
	line, err := r.RunStringContext(ctx, "show", "-s", "--format=%P", sha)
	if err != nil {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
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
