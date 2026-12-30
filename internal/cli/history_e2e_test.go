package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

func historyCommitAt(t *testing.T, r *testRepo, when time.Time, authorEmail, message string) string {
	t.Helper()
	date := when.UTC().Format(time.RFC3339)
	extra := []string{
		"GIT_AUTHOR_DATE=" + date,
		"GIT_COMMITTER_DATE=" + date,
	}
	if authorEmail != "" {
		extra = append(extra, "GIT_AUTHOR_EMAIL="+authorEmail, "GIT_COMMITTER_EMAIL="+authorEmail)
	}
	res := r.gitResEnv(extra, nil, "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", message)
	if res.code != 0 {
		t.Fatalf("git commit failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	return strings.TrimSpace(r.git("rev-parse", "HEAD"))
}

func historyCLIEntry(id, source, conversation string, seq int, timestamp, prompt string) logschema.Entry {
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

func writeHistoryCLINote(t *testing.T, r *testRepo, commit string, entries ...logschema.Entry) {
	t.Helper()
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	r.writeNoteRaw(commit, string(body))
}

type historyCLIJSON struct {
	Rev                 string   `json:"rev"`
	Branch              string   `json:"branch"`
	Since               string   `json:"since"`
	AsOf                string   `json:"asOf"`
	State               string   `json:"state"`
	CommitsConsidered   int      `json:"commitsConsidered"`
	CommitsWithoutNotes []string `json:"commitsWithoutNotes"`
	NotesFound          int      `json:"notesFound"`
	Warnings            []string `json:"warnings"`
	Entries             []struct {
		Entry         logschema.Entry `json:"entry"`
		Commit        string          `json:"commit"`
		CommitShort   string          `json:"commitShort"`
		CommitDate    string          `json:"commitDate"`
		AgeDays       int             `json:"ageDays"`
		RecencyWeight float64         `json:"recencyWeight"`
	} `json:"entries"`
}

func TestE2EHistoryDefaultHeadJSONAndFields(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)
	c1At := time.Date(2026, 6, 28, 12, 0, 0, 0, time.UTC)
	c2At := time.Date(2026, 6, 20, 12, 0, 0, 0, time.UTC)
	c3At := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	c1 := historyCommitAt(t, r, c1At, "", "First commit")
	c2 := historyCommitAt(t, r, c2At, "", "Second commit without note")
	c3 := historyCommitAt(t, r, c3At, "", "Third commit")
	writeHistoryCLINote(t, r, c1,
		historyCLIEntry("e1", "opencode", "ses_one", 1, "2026-06-29T12:00:00Z", "Fix the login bug with [REDACTED:api-key]."),
	)
	writeHistoryCLINote(t, r, c3,
		historyCLIEntry("e2", "copilot", "sess_two", 1, "2026-05-01T00:00:00Z", "Update the dashboard layout and <angle> & data."),
	)

	res := r.cli("history", "--as-of", asOfStr)
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("history = code %d stderr %q\nstdout:\n%s", res.code, res.stderr, res.stdout)
	}
	if !strings.HasPrefix(res.stdout, "{\n  \"rev\"") {
		t.Errorf("history stdout is not 2-space indented JSON:\n%s", res.stdout[:min(len(res.stdout), 100)])
	}
	if strings.Contains(res.stdout, `\u003c`) || strings.Contains(res.stdout, `\u0026`) {
		t.Errorf("history JSON HTML-escaped prompt characters:\n%s", res.stdout)
	}
	if strings.Contains(res.stdout, "e2e-test-secret") {
		t.Errorf("history output leaked a raw secret-like value")
	}
	var got historyCLIJSON
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatalf("history stdout not JSON: %v\n%s", err, res.stdout)
	}
	if got.Rev != "HEAD" || got.Branch != "main" || got.Since != "all" || got.AsOf != asOfStr {
		t.Errorf("history metadata = %+v", got)
	}
	if got.State != "present" || got.CommitsConsidered != 3 || got.NotesFound != 2 {
		t.Errorf("history state/counts = %+v", got)
	}
	if len(got.CommitsWithoutNotes) != 1 || got.CommitsWithoutNotes[0] != c2 {
		t.Errorf("commitsWithoutNotes = %v, want [%s]", got.CommitsWithoutNotes, c2)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", got.Warnings)
	}
	if len(got.Entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(got.Entries))
	}
	if got.Entries[0].Entry.EntryID != "e1" || got.Entries[0].Commit != c1 || got.Entries[0].CommitShort != c1[:7] {
		t.Errorf("entry 0 = %+v", got.Entries[0])
	}
	if got.Entries[0].CommitDate != c1At.Format(time.RFC3339) || got.Entries[0].AgeDays != 0 || got.Entries[0].RecencyWeight != 1 {
		t.Errorf("entry 0 age/weight/date = %d/%v/%q", got.Entries[0].AgeDays, got.Entries[0].RecencyWeight, got.Entries[0].CommitDate)
	}
	if got.Entries[0].Entry.Prompt != "Fix the login bug with [REDACTED:api-key]." {
		t.Errorf("entry 0 prompt = %q", got.Entries[0].Entry.Prompt)
	}
	if got.Entries[1].Entry.EntryID != "e2" || got.Entries[1].Commit != c3 || got.Entries[1].AgeDays != 60 || got.Entries[1].RecencyWeight != 0.5 {
		t.Errorf("entry 1 = %+v (age=%d weight=%v)", got.Entries[1], got.Entries[1].AgeDays, got.Entries[1].RecencyWeight)
	}
	if got.Entries[1].Entry.Prompt != "Update the dashboard layout and <angle> & data." {
		t.Errorf("entry 1 prompt = %q", got.Entries[1].Entry.Prompt)
	}
}

func TestE2EHistoryRevSinceMineAndUsageErrors(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)
	cMain := historyCommitAt(t, r, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), "alice@example.com", "Main commit")
	r.git("checkout", "-q", "-b", "feature")
	cFeature := historyCommitAt(t, r, time.Date(2026, 6, 25, 12, 0, 0, 0, time.UTC), "bob@example.com", "Feature commit")
	cFeatureMine := historyCommitAt(t, r, time.Date(2026, 6, 26, 12, 0, 0, 0, time.UTC), "alice@example.com", "Feature mine commit")
	writeHistoryCLINote(t, r, cMain, historyCLIEntry("m1", "opencode", "ses_main", 1, "2026-01-16T00:00:00Z", "Main prompt"))
	writeHistoryCLINote(t, r, cFeature, historyCLIEntry("f1", "opencode", "ses_feature", 1, "2026-06-25T00:00:00Z", "Feature prompt"))
	writeHistoryCLINote(t, r, cFeatureMine, historyCLIEntry("a1", "opencode", "ses_mine", 1, "2026-06-26T00:00:00Z", "Mine prompt"))

	// Passing main reports main branch and only main history; window filters it out.
	mainRes := r.cli("history", "main", "--since", "2026-02-01", "--as-of", asOfStr)
	if mainRes.code != 0 || mainRes.stderr != "" {
		t.Fatalf("history main --since = code %d stderr %q", mainRes.code, mainRes.stderr)
	}
	var mainGot historyCLIJSON
	if err := json.Unmarshal([]byte(mainRes.stdout), &mainGot); err != nil {
		t.Fatalf("main JSON: %v\n%s", err, mainRes.stdout)
	}
	if mainGot.Rev != "main" || mainGot.Branch != "main" || mainGot.Since != "2026-02-01T00:00:00Z" || mainGot.State != "missing" || mainGot.CommitsConsidered != 0 {
		t.Errorf("main windowed result = %+v", mainGot)
	}

	// HEAD on feature with main..? No: default HEAD walks all 3 commits oldest to newest.
	featRes := r.cli("history", "--since=6mo", "--as-of="+asOfStr)
	if featRes.code != 0 || featRes.stderr != "" {
		t.Fatalf("history feature = code %d stderr %q", featRes.code, featRes.stderr)
	}
	var featGot historyCLIJSON
	if err := json.Unmarshal([]byte(featRes.stdout), &featGot); err != nil {
		t.Fatalf("feature JSON: %v\n%s", err, featRes.stdout)
	}
	if featGot.Since != "2025-12-30T00:00:00Z" || featGot.Branch != "feature" || featGot.CommitsConsidered != 3 || len(featGot.Entries) != 3 {
		t.Errorf("feature 6mo result = %+v", featGot)
	}
	if featGot.Entries[0].Entry.EntryID != "m1" || featGot.Entries[2].Entry.EntryID != "a1" {
		t.Errorf("feature entry order = %s..%s", featGot.Entries[0].Entry.EntryID, featGot.Entries[len(featGot.Entries)-1].Entry.EntryID)
	}

	// 30d window keeps only the two June feature commits.
	relRes := r.cli("history", "--since", "30d", "--as-of", asOfStr)
	var relGot historyCLIJSON
	if relRes.code != 0 {
		t.Fatalf("history 30d = code %d stderr %q", relRes.code, relRes.stderr)
	}
	if err := json.Unmarshal([]byte(relRes.stdout), &relGot); err != nil {
		t.Fatal(err)
	}
	if relGot.Since != "2026-05-31T00:00:00Z" || relGot.CommitsConsidered != 2 || len(relGot.Entries) != 2 {
		t.Errorf("30d result = %+v", relGot)
	}

	// --mine uses local user.email as commit-author proxy, case-insensitively.
	r.git("config", "user.email", "ALICE@Example.COM")
	mineRes := r.cli("history", "--mine", "--as-of", asOfStr)
	if mineRes.code != 0 || mineRes.stderr != "" {
		t.Fatalf("history --mine = code %d stderr %q\n%s", mineRes.code, mineRes.stderr, mineRes.stdout)
	}
	var mineGot historyCLIJSON
	if err := json.Unmarshal([]byte(mineRes.stdout), &mineGot); err != nil {
		t.Fatal(err)
	}
	if mineGot.CommitsConsidered != 2 || len(mineGot.Entries) != 2 || mineGot.Entries[0].Commit != cMain || mineGot.Entries[1].Commit != cFeatureMine {
		t.Errorf("--mine result = considered %d entries %+v", mineGot.CommitsConsidered, mineGot.Entries)
	}
	for _, output := range []string{mineRes.stdout, mineRes.stderr} {
		for _, leak := range []string{"alice@example.com", "ALICE@Example.COM", "bob@example.com"} {
			if strings.Contains(strings.ToLower(output), strings.ToLower(leak)) {
				t.Errorf("--mine output leaked author email %q", leak)
			}
		}
	}

	// Missing user.email fails exit 1 naming user.email, value-free.
	rMissing := newTestRepo(t, env)
	historyCommitAt(t, rMissing, asOf.AddDate(0, 0, -1), "alice@example.com", "Commit")
	rMissing.git("config", "--unset", "user.email")
	missing := rMissing.cli("history", "--mine", "--as-of", asOfStr)
	if missing.code != 1 || missing.stdout != "" || !strings.Contains(missing.stderr, "user.email") {
		t.Errorf("--mine without user.email = code %d stdout %q stderr %q, want exit 1 naming user.email", missing.code, missing.stdout, missing.stderr)
	}
	if strings.Contains(strings.ToLower(missing.stderr), "alice@example.com") {
		t.Errorf("missing user.email error leaked configured email: %q", missing.stderr)
	}

	// Invalid flags/window/as-of/rev are usage errors (exit 2).
	for _, args := range [][]string{
		{"history", "--nope"},
		{"history", "HEAD", "extra"},
		{"history", "--since"},
		{"history", "--since="},
		{"history", "--since", "0d"},
		{"history", "--since", "bogus"},
		{"history", "--as-of"},
		{"history", "--as-of", "not-rfc3339"},
		{"history", "no-such-revision"},
	} {
		res := r.cli(args...)
		if res.code != 2 || res.stdout != "" {
			t.Errorf("args %v = code %d stdout %q stderr %q, want exit 2 with no stdout", args, res.code, res.stdout, res.stderr)
		}
	}
}

func TestE2EHistoryMalformedNoteAndSchemaWarning(t *testing.T) {
	env := newE2EEnv(t)
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	asOfStr := asOf.Format(time.RFC3339)

	bad := newTestRepo(t, env)
	cBad := historyCommitAt(t, bad, asOf.AddDate(0, 0, -1), "", "Malformed note commit")
	bad.writeNoteRaw(cBad, `{"entries":"SENTINEL-MALFORMED-NOTE"}`+"\n")
	malformed := bad.cli("history", "--as-of", asOfStr)
	if malformed.code != 1 || malformed.stdout != "" {
		t.Errorf("malformed note = code %d stdout %q stderr %q, want exit 1", malformed.code, malformed.stdout, malformed.stderr)
	}
	if !strings.Contains(malformed.stderr, "not a valid promptpacket log container") || strings.Contains(malformed.stderr, "SENTINEL-MALFORMED-NOTE") {
		t.Errorf("malformed note stderr = %q, want value-free invalid-container error", malformed.stderr)
	}

	warn := newTestRepo(t, env)
	cWarn := historyCommitAt(t, warn, asOf.AddDate(0, 0, -1), "", "Unsupported schema commit")
	entry := historyCLIEntry("u1", "opencode", "ses_warn", 1, "2026-06-29T00:00:00Z", "Prompt [REDACTED:api-key]")
	entry.SchemaVersion = "promptpacket-log/9.9"
	writeHistoryCLINote(t, warn, cWarn, entry)
	res := warn.cli("history", "--as-of", asOfStr)
	if res.code != 0 || !strings.Contains(res.stderr, "warning:") || !strings.Contains(res.stderr, "not a supported promptpacket log schema version") {
		t.Errorf("unsupported schema = code %d stderr %q, want exit 0 with schema warning on stderr", res.code, res.stderr)
	}
	var got historyCLIJSON
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatalf("unsupported schema stdout not JSON: %v\n%s", err, res.stdout)
	}
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], "not a supported promptpacket log schema version") {
		t.Errorf("warnings = %v, want one schema warning in JSON", got.Warnings)
	}
	if len(got.Entries) != 1 {
		t.Errorf("entries = %d, want 1", len(got.Entries))
	}
}

func TestE2EHistoryHelp(t *testing.T) {
	for _, args := range [][]string{{"history", "--help"}, {"history", "-h"}, {"help", "history"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("args %v = code %d stderr %q", args, code, stderr)
		}
		for _, want := range []string{
			"promptpacket history —",
			"Usage:\n  promptpacket history [<rev>] [--since <window>] [--mine] [--as-of <RFC3339>]",
			"--since",
			"--mine",
			"--as-of",
			"commit-author proxy",
			"user.email",
			"recencyWeight",
			"0-30 days weight 1",
			"61-90 days weight 0.25",
			"Exit codes:",
			"docs/skills.md",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v help missing %q:\n%s", args, want, stdout)
			}
		}
	}
	_, rootHelp, _ := run(t, "--help")
	for _, want := range []string{"history", "embedded review and mining skills"} {
		if !strings.Contains(rootHelp, want) {
			t.Errorf("root help missing %q:\n%s", want, rootHelp)
		}
	}
}
