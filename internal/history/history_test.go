package history

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

func historyGit(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func newHistoryRepo(t *testing.T, email string) (string, gitutil.Repo) {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	dir := t.TempDir()
	historyGit(t, dir, nil, "init", "-q", "-b", "main")
	historyGit(t, dir, nil, "config", "user.name", "History Test")
	if email != "" {
		historyGit(t, dir, nil, "config", "user.email", email)
	}
	historyGit(t, dir, nil, "config", "commit.gpgsign", "false")
	repo, err := gitutil.Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return dir, repo
}

func historyCommit(t *testing.T, dir string, when time.Time, authorEmail, message string) string {
	t.Helper()
	date := when.UTC().Format(time.RFC3339)
	extra := []string{
		"GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_DATE=" + date,
	}
	args := []string{"-c", "user.name=History Test", "-c", "commit.gpgsign=false"}
	if authorEmail != "" {
		extra = append(extra, "GIT_AUTHOR_EMAIL="+authorEmail, "GIT_COMMITTER_EMAIL="+authorEmail)
	}
	args = append(args, "commit", "--allow-empty", "-q", "-m", message)
	historyGit(t, dir, extra, args...)
	return historyGit(t, dir, nil, "rev-parse", "HEAD")
}

func historyEntry(id, source, conversation string, seq int, timestamp, prompt string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: source, ID: conversation},
		Sequence:      seq,
		Timestamp:     timestamp,
		Prompt:        prompt,
		Model: logschema.Model{
			Name:    "Claude Sonnet",
			Version: "4.5",
			RawID:   "claude-sonnet-4-5-20250929",
		},
		PromptOrigin: "human",
	}
}

func writeHistoryNote(t *testing.T, repo gitutil.Repo, sha string, entries ...logschema.Entry) {
	t.Helper()
	if entries == nil {
		entries = []logschema.Entry{}
	}
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.WriteNote(logschema.NoteRef, sha, body); err != nil {
		t.Fatalf("WriteNote: %v", err)
	}
}

func TestRunDefaultHeadMapsEntriesCommitsAndWeights(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	c1At := time.Date(2026, 6, 29, 12, 0, 0, 0, time.UTC)
	c2At := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	c3At := time.Date(2026, 3, 31, 0, 0, 0, 0, time.UTC)
	c1 := historyCommit(t, dir, c1At, "", "First commit")
	c2 := historyCommit(t, dir, c2At, "", "Second commit without note")
	c3 := historyCommit(t, dir, c3At, "", "Third commit")

	e1 := historyEntry("e1", "opencode", "ses_one", 1, asOf.Add(-1*24*time.Hour).Format(time.RFC3339), "Fix the login bug with [REDACTED:api-key].")
	e0 := historyEntry("e0", "opencode", "ses_one", 2, asOf.Format(time.RFC3339), "Second prompt")
	e2 := historyEntry("e2", "copilot", "sess_two", 1, asOf.Add(-90*24*time.Hour).Format(time.RFC3339), "Update the dashboard layout")
	writeHistoryNote(t, repo, c1, e1, e0)
	writeHistoryNote(t, repo, c3, e2)

	res, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Rev != "HEAD" || res.Branch != "main" || res.Since != "all" || res.AsOf != "2026-06-30T00:00:00Z" {
		t.Errorf("metadata = rev %q branch %q since %q asOf %q", res.Rev, res.Branch, res.Since, res.AsOf)
	}
	if res.State != StatePresent || res.CommitsConsidered != 3 || res.NotesFound != 2 {
		t.Errorf("state/counts = %q considered %d notes %d", res.State, res.CommitsConsidered, res.NotesFound)
	}
	if len(res.CommitsWithoutNotes) != 1 || res.CommitsWithoutNotes[0] != c2 {
		t.Errorf("commitsWithoutNotes = %v, want [%s]", res.CommitsWithoutNotes, c2)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(res.Entries))
	}
	if res.Entries[0].Entry.EntryID != "e1" || res.Entries[1].Entry.EntryID != "e0" || res.Entries[2].Entry.EntryID != "e2" {
		t.Errorf("entry order = %s, %s, %s", res.Entries[0].Entry.EntryID, res.Entries[1].Entry.EntryID, res.Entries[2].Entry.EntryID)
	}
	wantAge := []int{1, 0, 90}
	wantWeight := []float64{1, 1, 0.25}
	wantCommit := []string{c1, c1, c3}
	wantDate := []string{c1At.Format(time.RFC3339), c1At.Format(time.RFC3339), c3At.Format(time.RFC3339)}
	for i, rec := range res.Entries {
		if rec.Commit != wantCommit[i] || rec.CommitShort != wantCommit[i][:7] {
			t.Errorf("entry %d commit = %s/%s, want %s", i, rec.Commit, rec.CommitShort, wantCommit[i])
		}
		if rec.CommitDate != wantDate[i] {
			t.Errorf("entry %d commitDate = %q, want %q", i, rec.CommitDate, wantDate[i])
		}
		if rec.AgeDays != wantAge[i] {
			t.Errorf("entry %d ageDays = %d, want %d", i, rec.AgeDays, wantAge[i])
		}
		if rec.RecencyWeight != wantWeight[i] {
			t.Errorf("entry %d recencyWeight = %v, want %v", i, rec.RecencyWeight, wantWeight[i])
		}
	}
	if res.Entries[0].Entry.Prompt != "Fix the login bug with [REDACTED:api-key]." {
		t.Errorf("record entry prompt = %q", res.Entries[0].Entry.Prompt)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if res.Branch != "main" {
		t.Errorf("branch = %q", res.Branch)
	}
}

func TestRecencyWeightsExactBuckets(t *testing.T) {
	cases := []struct {
		ageDays int
		want    float64
	}{
		{0, 1}, {1, 1}, {15, 1}, {30, 1},
		{31, 0.5}, {45, 0.5}, {60, 0.5},
		{61, 0.25}, {75, 0.25}, {90, 0.25},
		{91, 0.125}, {100, 0.125}, {120, 0.125},
		{121, 0.0625},
	}
	for _, tc := range cases {
		if got := recencyWeightFromAgeDays(tc.ageDays); got != tc.want {
			t.Errorf("recencyWeightFromAgeDays(%d) = %v, want %v", tc.ageDays, got, tc.want)
		}
	}
	if got := recencyWeightFromAgeDays(-5); got != 1 {
		t.Errorf("recencyWeightFromAgeDays(-5) = %v, want 1", got)
	}
}

func TestRunWeightsAcrossExactAgeBuckets(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	sha := historyCommit(t, dir, asOf.AddDate(0, 0, -200), "", "Old commit")
	ages := []int{0, 30, 31, 60, 61, 90, 91}
	var entries []logschema.Entry
	for i, age := range ages {
		entries = append(entries, historyEntry(
			"e"+string(rune('a'+i)),
			"opencode",
			"ses_ages",
			i+1,
			asOf.Add(-time.Duration(age)*24*time.Hour).Format(time.RFC3339),
			"Prompt",
		))
	}
	writeHistoryNote(t, repo, sha, entries...)
	res, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Entries) != len(ages) {
		t.Fatalf("entries = %d, want %d", len(res.Entries), len(ages))
	}
	wantWeights := []float64{1, 1, 0.5, 0.5, 0.25, 0.25, 0.125}
	for i, rec := range res.Entries {
		if rec.AgeDays != ages[i] || rec.RecencyWeight != wantWeights[i] {
			t.Errorf("entry %d ageDays=%d weight=%v, want %d/%v", i, rec.AgeDays, rec.RecencyWeight, ages[i], wantWeights[i])
		}
	}
}

func TestRunRevisionBranchAndDetachedMarker(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	ts := asOf.Add(-5 * 24 * time.Hour).Format(time.RFC3339)
	cMain := historyCommit(t, dir, asOf.AddDate(0, 0, -10), "", "Main commit")
	historyGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	cFeature := historyCommit(t, dir, asOf.AddDate(0, 0, -2), "", "Feature commit")
	writeHistoryNote(t, repo, cMain, historyEntry("m1", "opencode", "ses_main", 1, ts, "Main prompt"))
	writeHistoryNote(t, repo, cFeature, historyEntry("f1", "opencode", "ses_feature", 1, ts, "Feature prompt"))

	// Passing main as rev reports branch main and only main-reachable history.
	mainRes, err := Run(repo, Options{Rev: "main", AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run main: %v", err)
	}
	if mainRes.Rev != "main" || mainRes.Branch != "main" {
		t.Errorf("main rev metadata = rev %q branch %q", mainRes.Rev, mainRes.Branch)
	}
	if mainRes.CommitsConsidered != 1 || len(mainRes.Entries) != 1 || mainRes.Entries[0].Entry.EntryID != "m1" {
		t.Errorf("main result = considered %d entries %+v", mainRes.CommitsConsidered, mainRes.Entries)
	}

	// Default HEAD on feature walks both commits oldest to newest.
	featRes, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run feature: %v", err)
	}
	if featRes.Branch != "feature" || featRes.CommitsConsidered != 2 || len(featRes.Entries) != 2 {
		t.Errorf("feature result = branch %q considered %d entries %d", featRes.Branch, featRes.CommitsConsidered, len(featRes.Entries))
	}
	if featRes.Entries[0].Entry.EntryID != "m1" || featRes.Entries[1].Entry.EntryID != "f1" {
		t.Errorf("feature entry order = %s, %s", featRes.Entries[0].Entry.EntryID, featRes.Entries[1].Entry.EntryID)
	}

	// Detached HEAD reports the explicit detached marker.
	historyGit(t, dir, nil, "checkout", "-q", "--detach", "HEAD")
	detached, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run detached: %v", err)
	}
	if detached.Branch != DetachedBranch || !strings.Contains(detached.Branch, "detached") {
		t.Errorf("detached branch = %q, want %q", detached.Branch, DetachedBranch)
	}
	if !strings.Contains(detached.Branch, "detached") {
		t.Errorf("detached marker missing: %q", detached.Branch)
	}
}

func TestRunMissingEmptyPresentAndDedupe(t *testing.T) {
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)
	ts := asOf.Add(-2 * 24 * time.Hour).Format(time.RFC3339)

	t.Run("missing", func(t *testing.T) {
		dir, repo := newHistoryRepo(t, "test@example.com")
		c1 := historyCommit(t, dir, asOf.AddDate(0, 0, -3), "", "One")
		c2 := historyCommit(t, dir, asOf.AddDate(0, 0, -1), "", "Two")
		res, err := Run(repo, Options{AsOf: asOfStr})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.State != StateMissing || res.NotesFound != 0 || len(res.Entries) != 0 {
			t.Errorf("missing state = %q notes %d entries %d", res.State, res.NotesFound, len(res.Entries))
		}
		if len(res.CommitsWithoutNotes) != 2 || res.CommitsWithoutNotes[0] != c1 || res.CommitsWithoutNotes[1] != c2 {
			t.Errorf("commitsWithoutNotes = %v, want [%s %s]", res.CommitsWithoutNotes, c1, c2)
		}
		if res.Entries == nil || res.CommitsWithoutNotes == nil || res.Warnings == nil {
			t.Errorf("empty JSON arrays must be non-nil")
		}
	})

	t.Run("empty", func(t *testing.T) {
		dir, repo := newHistoryRepo(t, "test@example.com")
		c1 := historyCommit(t, dir, asOf.AddDate(0, 0, -3), "", "One")
		c2 := historyCommit(t, dir, asOf.AddDate(0, 0, -1), "", "Two")
		writeHistoryNote(t, repo, c1)
		res, err := Run(repo, Options{Rev: c1, AsOf: asOfStr})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.State != StateEmpty || res.NotesFound != 1 || len(res.Entries) != 0 {
			t.Errorf("empty state = %q notes %d entries %d", res.State, res.NotesFound, len(res.Entries))
		}
		if len(res.CommitsWithoutNotes) != 0 {
			t.Errorf("commitsWithoutNotes = %v, want none", res.CommitsWithoutNotes)
		}
		// Two commits, only c1 has a note: c2 is missing a note.
		resAll, err := Run(repo, Options{AsOf: asOfStr})
		if err != nil {
			t.Fatalf("Run all: %v", err)
		}
		if resAll.State != StateEmpty || resAll.NotesFound != 1 {
			t.Errorf("all empty state = %q notes %d", resAll.State, resAll.NotesFound)
		}
		if len(resAll.CommitsWithoutNotes) != 1 || resAll.CommitsWithoutNotes[0] != c2 {
			t.Errorf("all commitsWithoutNotes = %v, want [%s]", resAll.CommitsWithoutNotes, c2)
		}
	})

	t.Run("dedupe keeps first in oldest-to-newest order", func(t *testing.T) {
		dir, repo := newHistoryRepo(t, "test@example.com")
		c1 := historyCommit(t, dir, asOf.AddDate(0, 0, -4), "", "First")
		c2 := historyCommit(t, dir, asOf.AddDate(0, 0, -1), "", "Second")
		dup := historyEntry("dup", "opencode", "ses_dup", 1, ts, "First occurrence prompt")
		dupCopy := dup
		dupCopy.Prompt = "Later duplicate prompt"
		e2 := historyEntry("e2", "opencode", "ses_dup", 2, ts, "Second sequence")
		writeHistoryNote(t, repo, c1, dup, dup)
		writeHistoryNote(t, repo, c2, dupCopy, e2)
		res, err := Run(repo, Options{AsOf: asOfStr})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(res.Entries) != 2 {
			t.Fatalf("entries = %d, want 2: %+v", len(res.Entries), res.Entries)
		}
		if res.Entries[0].Entry.EntryID != "dup" || res.Entries[0].Commit != c1 || res.Entries[0].Entry.Prompt != "First occurrence prompt" {
			t.Errorf("deduped first = %+v", res.Entries[0])
		}
		if res.Entries[1].Entry.EntryID != "e2" || res.Entries[1].Commit != c2 {
			t.Errorf("deduped second = %+v", res.Entries[1])
		}
		if res.NotesFound != 2 || res.State != StatePresent {
			t.Errorf("state/counts = %q notes %d", res.State, res.NotesFound)
		}
	})
}

func TestRunSinceWindowAbsoluteRelativeAndEntryFilter(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)
	cOld := historyCommit(t, dir, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), "", "Old")
	cMid := historyCommit(t, dir, time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC), "", "Mid")
	cNew := historyCommit(t, dir, time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC), "", "New")

	writeHistoryNote(t, repo, cOld, historyEntry("old", "opencode", "ses_old", 1, time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "Old prompt"))
	writeHistoryNote(t, repo, cMid, historyEntry("mid", "opencode", "ses_mid", 1, time.Date(2026, 4, 20, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "Mid prompt"))
	// New commit carries one entry inside a 30d window and one before it.
	writeHistoryNote(t, repo, cNew,
		historyEntry("in", "opencode", "ses_new", 1, time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "In-window prompt"),
		historyEntry("out", "opencode", "ses_new", 2, time.Date(2026, 5, 30, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "Out-of-window prompt"),
	)

	// Relative 30d against injected as-of: cutoff 2026-05-31 UTC. Only cNew's
	// commit date and one of its entries pass; the other entry is filtered.
	rel, err := Run(repo, Options{Since: "30d", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run 30d: %v", err)
	}
	if rel.Since != "2026-05-31T00:00:00Z" {
		t.Errorf("since = %q, want 2026-05-31T00:00:00Z", rel.Since)
	}
	if rel.CommitsConsidered != 1 || rel.NotesFound != 1 || len(rel.CommitsWithoutNotes) != 0 {
		t.Errorf("relative considered=%d notes=%d without=%v", rel.CommitsConsidered, rel.NotesFound, rel.CommitsWithoutNotes)
	}
	if len(rel.Entries) != 1 || rel.Entries[0].Entry.EntryID != "in" || rel.Entries[0].Commit != cNew {
		t.Errorf("relative entries = %+v", rel.Entries)
	}
	if rel.State != StatePresent {
		t.Errorf("relative state = %q", rel.State)
	}

	// Absolute YYYY-MM-DD: cutoff 2026-04-01T00:00:00Z -> cMid and cNew.
	abs, err := Run(repo, Options{Since: "2026-04-01", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run absolute date: %v", err)
	}
	if abs.Since != "2026-04-01T00:00:00Z" || abs.CommitsConsidered != 2 || abs.NotesFound != 2 {
		t.Errorf("absolute result since=%q considered=%d notes=%d", abs.Since, abs.CommitsConsidered, abs.NotesFound)
	}
	if len(abs.Entries) != 3 {
		t.Errorf("absolute entries = %d, want 3 (mid + two new)", len(abs.Entries))
	}
	if abs.Entries[0].Commit != cMid || abs.Entries[1].Commit != cNew {
		t.Errorf("absolute commits = %s, %s", abs.Entries[0].Commit, abs.Entries[1].Commit)
	}

	// Absolute RFC3339.
	absTime, err := Run(repo, Options{Since: "2026-04-15T12:00:00Z", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run absolute RFC3339: %v", err)
	}
	if absTime.Since != "2026-04-15T12:00:00Z" || absTime.CommitsConsidered != 2 {
		t.Errorf("absolute RFC3339 = since %q considered %d", absTime.Since, absTime.CommitsConsidered)
	}

	// 6mo window from 2026-06-30 is 2025-12-30T00:00:00Z -> all three commits.
	six, err := Run(repo, Options{Since: "6mo", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run 6mo: %v", err)
	}
	if six.Since != "2025-12-30T00:00:00Z" || six.CommitsConsidered != 3 {
		t.Errorf("6mo = since %q considered %d", six.Since, six.CommitsConsidered)
	}

	// Entry-window-only: a since window that excludes all entries of a
	// considered note yields state empty (note existed, zero entries).
	dirEmpty, repoEmpty := newHistoryRepo(t, "test@example.com")
	cEmptyAt := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	cEmpty := historyCommit(t, dirEmpty, cEmptyAt, "", "Empty-window commit")
	writeHistoryNote(t, repoEmpty, cEmpty,
		historyEntry("early", "opencode", "ses_empty", 1, time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "Early prompt"),
		historyEntry("early2", "opencode", "ses_empty", 2, time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC).Format(time.RFC3339), "Another early prompt"),
	)
	loose, err := Run(repoEmpty, Options{Rev: cEmpty, Since: "2026-06-19", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run entry filter empty: %v", err)
	}
	if loose.CommitsConsidered != 1 || loose.NotesFound != 1 || len(loose.Entries) != 0 || loose.State != StateEmpty {
		t.Errorf("entry-filtered result considered=%d notes=%d entries=%d state=%q", loose.CommitsConsidered, loose.NotesFound, len(loose.Entries), loose.State)
	}

	// Window newer than every commit: no commits considered -> missing.
	none, err := Run(repo, Options{Since: "2026-07-01", AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run future window: %v", err)
	}
	if none.CommitsConsidered != 0 || none.NotesFound != 0 || len(none.Entries) != 0 || none.State != StateMissing {
		t.Errorf("future window considered=%d notes=%d entries=%d state=%q", none.CommitsConsidered, none.NotesFound, len(none.Entries), none.State)
	}
}

func TestParseWindow(t *testing.T) {
	asOf := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		window  string
		want    string
		applies bool
	}{
		{"", "all", false},
		{"all", "all", false},
		{"30d", "2026-05-31T12:00:00Z", true},
		{"3mo", "2026-03-30T12:00:00Z", true},
		{"6mo", "2025-12-30T12:00:00Z", true},
		{"1y", "2025-06-30T12:00:00Z", true},
		{"2026-01-01", "2026-01-01T00:00:00Z", true},
		{"2026-01-01T05:00:00+02:00", "2026-01-01T03:00:00Z", true},
	}
	for _, tc := range cases {
		resolved, _, applies, err := ParseWindow(tc.window, asOf)
		if err != nil {
			t.Errorf("ParseWindow(%q) error: %v", tc.window, err)
			continue
		}
		if resolved != tc.want || applies != tc.applies {
			t.Errorf("ParseWindow(%q) = %q applies=%v, want %q applies=%v", tc.window, resolved, applies, tc.want, tc.applies)
		}
	}
	for _, bad := range []string{"0d", "-5d", "5w", "6month", "abc", "2026-13-99", "d"} {
		if _, _, _, err := ParseWindow(bad, asOf); err == nil || !IsUsageError(err) {
			t.Errorf("ParseWindow(%q) error = %v, want usage error", bad, err)
		}
	}
}

func TestRunFallbackTimestampWarningsAndSchemaWarning(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	commitAt := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sha := historyCommit(t, dir, commitAt, "", "Commit")
	missingTs := historyEntry("missing-ts", "opencode", "ses_warn", 1, "", "Prompt with missing timestamp [REDACTED:api-key]")
	missingTs.Timestamp = "not-a-timestamp"
	unsupported := historyEntry("unsupported", "opencode", "ses_warn", 2, asOf.Add(-1*24*time.Hour).Format(time.RFC3339), "Prompt with unsupported schema")
	unsupported.SchemaVersion = "promptpacket-log/9.9"
	future := historyEntry("future", "opencode", "ses_warn", 3, asOf.Add(48*time.Hour).Format(time.RFC3339), "Prompt from the future")
	writeHistoryNote(t, repo, sha, missingTs, unsupported, future)

	res, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(res.Entries))
	}
	joinedWarnings := strings.Join(res.Warnings, "\n")
	for _, want := range []string{
		"missing or invalid timestamp; using the commit date",
		"entry schemaVersion is not a supported promptpacket log schema version",
		"timestamp is after --as-of; ageDays clamped to 0",
	} {
		if !strings.Contains(joinedWarnings, want) {
			t.Errorf("warnings missing %q:\n%s", want, joinedWarnings)
		}
	}
	for _, leak := range []string{"Prompt with missing", "Prompt from the future", "[REDACTED:api-key]"} {
		if strings.Contains(joinedWarnings, leak) {
			t.Errorf("warnings leaked prompt text %q:\n%s", leak, joinedWarnings)
		}
	}
	// Fallback age uses the commit date.
	if got := res.Entries[0].AgeDays; got != 29 {
		t.Errorf("fallback ageDays = %d, want 29", got)
	}
	if got := res.Entries[0].RecencyWeight; got != 1 {
		t.Errorf("fallback recencyWeight = %v, want 1", got)
	}
	// Future timestamp clamps to 0 / weight 1.
	if got := res.Entries[2].AgeDays; got != 0 {
		t.Errorf("future ageDays = %d, want 0", got)
	}
	if got := res.Entries[2].RecencyWeight; got != 1 {
		t.Errorf("future recencyWeight = %v, want 1", got)
	}
}

func TestRunMalformedNoteFailsLoudValueFree(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	sha := historyCommit(t, dir, asOf.AddDate(0, 0, -1), "", "Commit")
	sentinel := "SENTINEL-MALFORMED-NOTE-BODY"
	if err := repo.WriteNote(logschema.NoteRef, sha, []byte(`{"entries":"`+sentinel+`"}`+"\n")); err != nil {
		t.Fatal(err)
	}
	_, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err == nil {
		t.Fatal("malformed note did not fail")
	}
	if IsUsageError(err) {
		t.Errorf("malformed note classified as usage error: %v", err)
	}
	if !strings.Contains(err.Error(), "not a valid promptpacket log container") {
		t.Errorf("error = %q, want invalid container message", err)
	}
	if strings.Contains(err.Error(), sentinel) {
		t.Errorf("error echoed note content: %q", err)
	}
}

func TestRunMineFiltersByAuthorProxyAndMissingUserEmailFails(t *testing.T) {
	dir, repo := newHistoryRepo(t, "ALICE@Example.COM")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)
	ts := asOf.Add(-1 * 24 * time.Hour).Format(time.RFC3339)
	shaBob := historyCommit(t, dir, asOf.AddDate(0, 0, -3), "bob@example.com", "Bob commit")
	shaAlice := historyCommit(t, dir, asOf.AddDate(0, 0, -1), "alice@example.com", "Alice commit")
	writeHistoryNote(t, repo, shaBob, historyEntry("b", "opencode", "ses_bob", 1, ts, "Bob prompt"))
	writeHistoryNote(t, repo, shaAlice, historyEntry("a", "opencode", "ses_alice", 1, ts, "Alice prompt"))

	mine, err := Run(repo, Options{Mine: true, AsOf: asOfStr})
	if err != nil {
		t.Fatalf("Run --mine: %v", err)
	}
	if mine.CommitsConsidered != 1 || mine.NotesFound != 1 || len(mine.Entries) != 1 || mine.Entries[0].Commit != shaAlice {
		t.Errorf("--mine result considered=%d notes=%d entries=%+v", mine.CommitsConsidered, mine.NotesFound, mine.Entries)
	}
	if len(mine.CommitsWithoutNotes) != 0 {
		t.Errorf("--mine commitsWithoutNotes = %v, want none (non-matching commit filtered out)", mine.CommitsWithoutNotes)
	}
	data, err := json.Marshal(mine)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"alice@example.com", "ALICE@Example.COM", "bob@example.com"} {
		if strings.Contains(strings.ToLower(string(data)), strings.ToLower(leak)) {
			t.Errorf("--mine output leaked author email %q", leak)
		}
	}

	// Missing user.email: fail loud naming user.email, never the value.
	dir2, repo2 := newHistoryRepo(t, "alice@example.com")
	sha2 := historyCommit(t, dir2, asOf.AddDate(0, 0, -1), "", "Commit")
	writeHistoryNote(t, repo2, sha2, historyEntry("a", "opencode", "ses_a", 1, ts, "Prompt"))
	historyGit(t, dir2, nil, "config", "--unset", "user.email")
	_, err = Run(repo2, Options{Mine: true, AsOf: asOfStr})
	if err == nil {
		t.Fatal("--mine with unset user.email did not fail")
	}
	if IsUsageError(err) {
		t.Errorf("unset user.email classified as usage error: %v", err)
	}
	if !strings.Contains(err.Error(), "user.email") {
		t.Errorf("error = %q, want naming user.email", err)
	}
	if strings.Contains(err.Error(), "alice@example.com") {
		t.Errorf("error echoed configured email: %q", err)
	}
}

func TestRunUsageErrorsAndFutureAsOf(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	historyCommit(t, dir, asOf.AddDate(0, 0, -1), "", "Commit")

	if _, err := Run(repo, Options{Rev: "does-not-exist", AsOf: asOf.Format(time.RFC3339)}); !IsUsageError(err) {
		t.Errorf("invalid rev error = %v, want usage error", err)
	}
	if _, err := Run(repo, Options{Since: "0d", AsOf: asOf.Format(time.RFC3339)}); !IsUsageError(err) {
		t.Errorf("invalid window error = %v, want usage error", err)
	}
	if _, err := Run(repo, Options{AsOf: "not-rfc3339"}); !IsUsageError(err) {
		t.Errorf("invalid as-of error = %v, want usage error", err)
	}

	// Default Now seam computes asOf without --as-of; as-of is truncated to seconds.
	res, err := Run(repo, Options{Now: func() time.Time { return asOf.Add(500 * time.Millisecond) }})
	if err != nil {
		t.Fatalf("Run with Now: %v", err)
	}
	if res.AsOf != asOf.Format(time.RFC3339) {
		t.Errorf("asOf = %q, want truncated second RFC3339 %q", res.AsOf, asOf.Format(time.RFC3339))
	}
	// Explicit --as-of with fractional seconds truncates to a whole second.
	resFrac, err := Run(repo, Options{AsOf: "2026-06-30T00:00:00.750Z"})
	if err != nil {
		t.Errorf("Run with fractional as-of error: %v", err)
	} else if resFrac.AsOf != "2026-06-30T00:00:00Z" {
		t.Errorf("fractional asOf = %q, want truncated second", resFrac.AsOf)
	}
}

func TestResultJSONIsStableAndNumberFriendly(t *testing.T) {
	dir, repo := newHistoryRepo(t, "test@example.com")
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	sha := historyCommit(t, dir, asOf.AddDate(0, 0, -60), "", "Commit")
	writeHistoryNote(t, repo, sha, historyEntry("e1", "opencode", "ses_json", 1, asOf.Add(-45*24*time.Hour).Format(time.RFC3339), "Prompt with <angle> & [REDACTED:api-key]"))
	res, err := Run(repo, Options{AsOf: asOf.Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Mimic the CLI encoder: 2-space indent, no HTML escaping.
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		t.Fatalf("encode: %v", err)
	}
	out := b.String()
	if strings.Contains(out, `\u003c`) || strings.Contains(out, `\u0026`) {
		t.Errorf("JSON HTML-escaped prompt characters:\n%s", out)
	}
	if !strings.Contains(out, `"recencyWeight": 0.5`) || !strings.Contains(out, `"ageDays": 45`) {
		t.Errorf("JSON missing numeric age/weight fields:\n%s", out)
	}
	if math.IsNaN(res.Entries[0].RecencyWeight) {
		t.Errorf("recencyWeight is NaN")
	}
	var roundTrip Result
	if err := json.Unmarshal([]byte(out), &roundTrip); err != nil {
		t.Fatalf("output not valid JSON: %v\n%s", err, out)
	}
	if roundTrip.Entries[0].Entry.Prompt != res.Entries[0].Entry.Prompt {
		t.Errorf("round-trip prompt mismatch")
	}
}
