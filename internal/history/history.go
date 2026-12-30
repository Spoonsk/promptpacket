// Package history builds the deterministic, redacted prompt-log mining input
// for the embedded mining skills. It walks a revision's reachable commit
// history oldest-to-newest, reads the per-commit promptpacket notes through
// gitutil.ReadNote and logschema.ParseStream, applies an optional time window
// and author-proxy filter, deduplicates entries and attaches deterministic
// commit and recency metadata. It never reads raw prompts, never touches the
// network and never changes the extractor output contract or log schema.
package history

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// Extract states over the considered commit range after window filtering. A
// missing log (no note on any considered commit) is distinguishable from an
// attached log with zero entries.
const (
	StatePresent = "present"
	StateEmpty   = "empty"
	StateMissing = "missing"
)

// DetachedBranch is the explicit branch marker reported for a detached HEAD.
const DetachedBranch = "detached HEAD"

// Options controls one history build. Empty Rev defaults to HEAD, empty Since
// defaults to "all" and empty AsOf defaults to the current UTC time. Now is a
// test seam for the default as-of clock; the CLI never sets it.
type Options struct {
	Rev   string
	Since string
	Mine  bool
	AsOf  string
	Now   func() time.Time
}

// UsageError reports a usage-class failure (invalid revision, window or
// as-of value). The CLI maps it to exit code 2; all other errors map to 1.
type UsageError struct {
	Message string
}

func (e *UsageError) Error() string { return e.Message }

// IsUsageError reports whether err is a usage-class history error.
func IsUsageError(err error) bool {
	var u *UsageError
	return errors.As(err, &u)
}

// Record is one prompt-log entry joined with its commit and recency metadata.
type Record struct {
	Entry         logschema.Entry `json:"entry"`
	Commit        string          `json:"commit"`
	CommitShort   string          `json:"commitShort"`
	CommitDate    string          `json:"commitDate"`
	AgeDays       int             `json:"ageDays"`
	RecencyWeight float64         `json:"recencyWeight"`
}

// Result is the deterministic history output consumed by mining skills.
type Result struct {
	Rev                 string   `json:"rev"`
	Branch              string   `json:"branch"`
	Since               string   `json:"since"`
	AsOf                string   `json:"asOf"`
	State               string   `json:"state"`
	CommitsConsidered   int      `json:"commitsConsidered"`
	CommitsWithoutNotes []string `json:"commitsWithoutNotes"`
	NotesFound          int      `json:"notesFound"`
	Warnings            []string `json:"warnings"`
	Entries             []Record `json:"entries"`
}

var relativeWindowPattern = regexp.MustCompile(`^([0-9]+)(d|mo|y)$`)

// ParseWindow resolves a --since value against asOf. It returns the resolved
// RFC3339 cutoff (or "all"), whether a cutoff applies, and a UsageError for
// invalid or non-positive windows. Relative windows are computed from asOf:
// calendar days (AddDate 0,0,-N), months (AddDate 0,-N,0) and years
// (AddDate -N,0,0). Absolute values accept YYYY-MM-DD (UTC midnight) and
// RFC3339.
func ParseWindow(window string, asOf time.Time) (resolved string, cutoff time.Time, applies bool, err error) {
	window = strings.TrimSpace(window)
	if window == "" || window == "all" {
		return "all", time.Time{}, false, nil
	}
	if m := relativeWindowPattern.FindStringSubmatch(window); m != nil {
		n, convErr := strconv.Atoi(m[1])
		if convErr != nil || n <= 0 {
			return "", time.Time{}, false, &UsageError{Message: fmt.Sprintf("invalid --since window %q: count must be a positive integer", window)}
		}
		switch m[2] {
		case "d":
			cutoff = asOf.AddDate(0, 0, -n)
		case "mo":
			cutoff = asOf.AddDate(0, -n, 0)
		case "y":
			cutoff = asOf.AddDate(-n, 0, 0)
		}
		cutoff = cutoff.UTC()
		return cutoff.Format(time.RFC3339), cutoff, true, nil
	}
	if t, parseErr := time.Parse("2006-01-02", window); parseErr == nil {
		cutoff = t.UTC()
		return cutoff.Format(time.RFC3339), cutoff, true, nil
	}
	if t, parseErr := time.Parse(time.RFC3339Nano, window); parseErr == nil {
		cutoff = t.UTC()
		return cutoff.Format(time.RFC3339), cutoff, true, nil
	}
	return "", time.Time{}, false, &UsageError{Message: fmt.Sprintf("invalid --since window %q (expected all, Nd, Nmo, Ny, YYYY-MM-DD or RFC3339)", window)}
}

// recencyWeightFromAgeDays computes the bucketed tiered recency weight:
// 0-30 days weight 1, 31-60 days weight 0.5, 61-90 days weight 0.25, halving
// every further 30-day bucket. It is a bucket step function, not a continuous
// decay.
func recencyWeightFromAgeDays(ageDays int) float64 {
	if ageDays < 0 {
		ageDays = 0
	}
	bucket := 0
	if ageDays > 30 {
		bucket = (ageDays - 1) / 30
	}
	return math.Ldexp(1, -bucket)
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

type commitInfo struct {
	sha         string
	authorEmail string
	committerAt time.Time
}

func parseAsOf(opts Options) (time.Time, error) {
	if strings.TrimSpace(opts.AsOf) != "" {
		t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(opts.AsOf))
		if err != nil {
			return time.Time{}, &UsageError{Message: fmt.Sprintf("invalid --as-of %q (expected RFC3339)", opts.AsOf)}
		}
		return t.UTC().Truncate(time.Second), nil
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	return now().UTC().Truncate(time.Second), nil
}

// collectCommits walks reachable commits oldest-to-newest with their author
// email and committer date (commit date).
func collectCommits(r gitutil.Repo, spec string) ([]commitInfo, error) {
	out, _, err := r.Run("log", "--reverse", "--format=%H%x00%ae%x00%ct", spec)
	if err != nil {
		return nil, fmt.Errorf("could not read commit history for revision")
	}
	var commits []commitInfo
	for _, rawLine := range strings.Split(string(out), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x00")
		if len(fields) != 3 || fields[0] == "" {
			return nil, fmt.Errorf("could not parse commit history for revision")
		}
		ts, parseErr := strconv.ParseInt(fields[2], 10, 64)
		if parseErr != nil {
			return nil, fmt.Errorf("could not parse commit date for commit %s", shortSHA(fields[0]))
		}
		committer := time.Unix(ts, 0).UTC()
		commits = append(commits, commitInfo{
			sha:         fields[0],
			authorEmail: fields[1],
			committerAt: committer,
		})
	}
	return commits, nil
}

func resolveBranch(r gitutil.Repo, spec string) (string, error) {
	branch, err := r.RunString("rev-parse", "--abbrev-ref", spec)
	if err != nil {
		return "", fmt.Errorf("could not resolve branch for revision")
	}
	branch = strings.TrimSpace(branch)
	if branch == "HEAD" {
		if _, symErr := r.RunString("symbolic-ref", "--quiet", "HEAD"); symErr != nil {
			return DetachedBranch, nil
		}
	}
	return branch, nil
}

func resolveUserEmail(r gitutil.Repo) (string, error) {
	email, err := r.RunString("config", "--get", "user.email")
	if err != nil || strings.TrimSpace(email) == "" {
		return "", errors.New("git config user.email is not set; --mine requires a configured user.email")
	}
	return strings.TrimSpace(email), nil
}

type entryKey struct {
	source  string
	id      string
	entryID string
}

func keyOf(e logschema.Entry) entryKey {
	return entryKey{source: e.Conversation.Source, id: e.Conversation.ID, entryID: e.EntryID}
}

// Run builds the deterministic history result for repo. Redacted prompt logs
// only: notes are read through gitutil.Repo.ReadNote and logschema.ParseStream
// with no network access. Malformed notes in the considered range fail loud
// with value-free errors.
func Run(r gitutil.Repo, opts Options) (Result, error) {
	asOf, err := parseAsOf(opts)
	if err != nil {
		return Result{}, err
	}
	res := Result{
		AsOf:                asOf.Format(time.RFC3339),
		Since:               "all",
		State:               StateMissing,
		CommitsWithoutNotes: make([]string, 0),
		Warnings:            make([]string, 0),
		Entries:             make([]Record, 0),
	}

	spec := strings.TrimSpace(opts.Rev)
	if spec == "" {
		spec = "HEAD"
	}
	if spec == "" || strings.HasPrefix(spec, "-") {
		return Result{}, &UsageError{Message: fmt.Sprintf("invalid revision %q", opts.Rev)}
	}
	sha, err := r.RunString("rev-parse", "--verify", "--quiet", spec+"^{commit}")
	if err != nil || strings.TrimSpace(sha) == "" {
		return Result{}, &UsageError{Message: fmt.Sprintf("invalid revision %q", spec)}
	}
	res.Rev = spec

	allCommits, err := collectCommits(r, spec)
	if err != nil {
		return Result{}, err
	}
	branch, err := resolveBranch(r, spec)
	if err != nil {
		return Result{}, err
	}
	res.Branch = branch

	window := strings.TrimSpace(opts.Since)
	if window == "" {
		window = "all"
	}
	resolvedSince, cutoff, hasCutoff, err := ParseWindow(window, asOf)
	if err != nil {
		return Result{}, err
	}
	res.Since = resolvedSince

	var userEmail string
	if opts.Mine {
		userEmail, err = resolveUserEmail(r)
		if err != nil {
			return Result{}, err
		}
	}

	// Considered commits: reachable from rev, commit date >= cutoff when a
	// window applies, and author email matching user.email for --mine.
	type consideredCommit struct {
		sha         string
		committerAt time.Time
	}
	var considered []consideredCommit
	for _, c := range allCommits {
		if hasCutoff && c.committerAt.Before(cutoff) {
			continue
		}
		if opts.Mine && !strings.EqualFold(strings.TrimSpace(c.authorEmail), userEmail) {
			continue
		}
		considered = append(considered, consideredCommit{sha: c.sha, committerAt: c.committerAt})
	}
	res.CommitsConsidered = len(considered)

	seen := make(map[entryKey]bool)
	for _, c := range considered {
		short := shortSHA(c.sha)
		body, exists, readErr := r.ReadNote(logschema.NoteRef, c.sha)
		if readErr != nil {
			return Result{}, fmt.Errorf("reading note for commit %s: %v", short, readErr)
		}
		if !exists {
			res.CommitsWithoutNotes = append(res.CommitsWithoutNotes, c.sha)
			continue
		}
		res.NotesFound++
		entries, parseErr := logschema.ParseStream(body)
		if parseErr != nil {
			return Result{}, fmt.Errorf("note for commit %s is not a valid promptpacket log container", short)
		}
		commitDate := c.committerAt.UTC().Format(time.RFC3339)
		for idx, e := range entries {
			if !logschema.IsSupportedSchemaVersion(e.SchemaVersion) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("commit %s: entry schemaVersion is not a supported promptpacket log schema version (%s or %s); rendering recognised fields only", short, logschema.LegacySchemaVersion, logschema.SchemaVersion))
			}
			entryTime, ok := parseEntryTime(e.Timestamp)
			if !ok {
				entryTime = c.committerAt
				res.Warnings = append(res.Warnings, fmt.Sprintf("commit %s: entry %d has a missing or invalid timestamp; using the commit date", short, idx+1))
			}
			if hasCutoff && entryTime.Before(cutoff) {
				continue
			}
			k := keyOf(e)
			if seen[k] {
				continue
			}
			seen[k] = true
			ageDays := 0
			if entryTime.After(asOf) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("commit %s: entry %d timestamp is after --as-of; ageDays clamped to 0", short, idx+1))
			} else {
				ageDays = int(asOf.Sub(entryTime) / (24 * time.Hour))
			}
			res.Entries = append(res.Entries, Record{
				Entry:         e,
				Commit:        c.sha,
				CommitShort:   short,
				CommitDate:    commitDate,
				AgeDays:       ageDays,
				RecencyWeight: recencyWeightFromAgeDays(ageDays),
			})
		}
	}

	switch {
	case len(res.Entries) > 0:
		res.State = StatePresent
	case res.NotesFound > 0:
		res.State = StateEmpty
	default:
		res.State = StateMissing
	}
	return res, nil
}

func parseEntryTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}
