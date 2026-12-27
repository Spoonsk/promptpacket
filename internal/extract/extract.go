// Package extract implements the deterministic extractor: it reads the
// promptreceipts notes for a commit range, flattens containers, orders and
// deduplicates entries, and reports whether the prompt log is missing, empty
// or present.
package extract

import (
	"fmt"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// Extract states. A missing log (no note on any commit in the range) is
// distinguishable from an attached log with zero entries.
const (
	StatePresent = "present"
	StateEmpty   = "empty"
	StateMissing = "missing"
)

// Result is the deterministic extractor output. State is one of present,
// empty or missing; entries are grouped and ordered per schema §5.3.
type Result struct {
	Range               string            `json:"range"`
	State               string            `json:"state"`
	Commits             []string          `json:"commits"`
	CommitsWithoutNotes []string          `json:"commitsWithoutNotes"`
	NotesFound          int               `json:"notesFound"`
	Warnings            []string          `json:"warnings"`
	Entries             []logschema.Entry `json:"entries"`
}

func resolveCommits(r gitutil.Repo, spec string) ([]string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty commit range")
	}
	if strings.Contains(spec, "..") {
		out, _, err := r.Run("rev-list", "--reverse", spec)
		if err != nil {
			return nil, fmt.Errorf("invalid commit range %q", spec)
		}
		commits := make([]string, 0)
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				commits = append(commits, line)
			}
		}
		return commits, nil
	}
	sha, err := r.RunString("rev-parse", "--verify", "--quiet", spec+"^{commit}")
	if err != nil || sha == "" {
		return nil, fmt.Errorf("invalid commit %q", spec)
	}
	return []string{sha}, nil
}

// ForRange reads notes for the given commit range. A spec containing `..` is
// resolved with `git rev-list --reverse` (chronological commit order); any
// other spec is a single commit (e.g. HEAD). notesFound counts commits in the
// range that carry a note. Missing vs empty: if no commit has a note the state
// is "missing"; if notes exist but flatten to zero entries the state is
// "empty".
func ForRange(r gitutil.Repo, spec string) (Result, error) {
	res := Result{
		Range:               spec,
		State:               StateMissing,
		Commits:             make([]string, 0),
		CommitsWithoutNotes: make([]string, 0),
		Warnings:            make([]string, 0),
		Entries:             make([]logschema.Entry, 0),
	}
	commits, err := resolveCommits(r, spec)
	if err != nil {
		return Result{}, err
	}
	res.Commits = commits
	var all []logschema.Entry
	for _, commit := range commits {
		body, exists, err := r.ReadNote(logschema.NoteRef, commit)
		if err != nil {
			return Result{}, fmt.Errorf("reading note for commit %s: %v", shortSHA(commit), err)
		}
		if !exists {
			res.CommitsWithoutNotes = append(res.CommitsWithoutNotes, commit)
			continue
		}
		res.NotesFound++
		entries, err := logschema.ParseStream(body)
		if err != nil {
			return Result{}, fmt.Errorf("note for commit %s is not a valid promptreceipts log container", shortSHA(commit))
		}
		short := shortSHA(commit)
		for _, e := range entries {
			if !logschema.IsSupportedSchemaVersion(e.SchemaVersion) {
				res.Warnings = append(res.Warnings, fmt.Sprintf("commit %s: entry schemaVersion is not a supported promptreceipts log schema version (%s or %s); rendering recognised fields only", short, logschema.LegacySchemaVersion, logschema.SchemaVersion))
			}
			all = append(all, e)
		}
	}
	all = logschema.Dedupe(all)
	all = logschema.SortEntries(all)
	if all == nil {
		all = make([]logschema.Entry, 0)
	}
	res.Entries = all
	switch {
	case len(all) > 0:
		res.State = StatePresent
	case res.NotesFound > 0:
		res.State = StateEmpty
	default:
		res.State = StateMissing
	}
	return res, nil
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
