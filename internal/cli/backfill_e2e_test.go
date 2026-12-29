package cli

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func (r *testRepo) commitAt(when time.Time, msg string, files map[string]string) string {
	r.t.Helper()
	for rel, content := range files {
		r.writeFile(rel, content)
	}
	r.git("add", "-A")
	date := when.UTC().Format(time.RFC3339)
	res := r.gitResEnv([]string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}, nil, "commit", "-q", "-m", msg)
	if res.code != 0 {
		r.t.Fatalf("dated git commit failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	return strings.TrimSpace(r.git("rev-parse", "HEAD"))
}

func writeBackfillOpenCodeDB(t *testing.T, path, repoRoot string, promptAt time.Time, prompt string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT, version TEXT, model TEXT, time_created INTEGER, time_updated INTEGER)`,
		`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT)`,
		`CREATE TABLE session_part (message_id TEXT, session_id TEXT, ordinal INTEGER, type TEXT, call_id TEXT, time_created INTEGER, time_updated INTEGER, data TEXT)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	ms := promptAt.UTC().UnixMilli()
	dir := filepath.ToSlash(repoRoot)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	if _, err := db.Exec(`INSERT INTO session_v2(id,parent_id,directory,title,version,model,time_created,time_updated) VALUES (?,?,?,?,?,?,?,?)`,
		"ses_backfill_e2e", nil, dir, "", "2.4.3", `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`, ms, ms); err != nil {
		t.Fatal(err)
	}
	insert := func(id, typ string, seq int, at int64, data any) {
		raw, _ := json.Marshal(data)
		if _, err := db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
			id, "ses_backfill_e2e", typ, seq, at, at, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	insert("msg_backfill_u1", "user", 1, ms, map[string]any{
		"time": map[string]any{"created": ms},
		"text": prompt,
	})
	insert("msg_backfill_a1", "assistant", 2, ms+10, map[string]any{
		"time":    map[string]any{"created": ms + 10, "completed": ms + 20},
		"agent":   "build",
		"model":   map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
		"finish":  "stop",
		"tokens":  map[string]any{"input": 10, "output": 5},
		"content": []any{},
	})
}

func TestE2EBackfillCLIDryRunJSONValueFreeAndNoteAttach(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature")
	featureSHA := r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"feature.txt": "feature\n"})

	const secret = "sk-BACKFILLCLIE2Esecret1234567890"
	const prompt = "E2E backfill prompt marker with API_KEY=" + secret
	dbPath := filepath.Join(t.TempDir(), "opencode-backfill.db")
	writeBackfillOpenCodeDB(t, dbPath, r.dir, base.Add(10*time.Second), prompt)
	extra := []string{"OPENCODE_DB=" + dbPath}

	// Dry-run --json: structured schema, value-free (no prompt/secret text),
	// no note written.
	dry := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--dry-run", "--json")
	if dry.code != 0 {
		t.Fatalf("backfill --dry-run --json = code %d stderr %q", dry.code, dry.stderr)
	}
	var dryRep struct {
		SchemaVersion        string   `json:"schemaVersion"`
		Range                string   `json:"range"`
		DryRun               bool     `json:"dryRun"`
		CommitsConsidered    int      `json:"commitsConsidered"`
		CommitsAttached      int      `json:"commitsAttached"`
		EntriesAttached      int      `json:"entriesAttached"`
		CommitsAlreadyLogged int      `json:"commitsAlreadyLogged"`
		EntriesSkipped       int      `json:"entriesSkipped"`
		ExcludedCount        int      `json:"excludedCount"`
		Warnings             []string `json:"warnings"`
		Pushed               bool     `json:"pushed"`
		PushRemote           string   `json:"pushRemote"`
		Attachments          []struct {
			Commit      string `json:"commit"`
			ShortCommit string `json:"shortCommit"`
			Entries     int    `json:"entries"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(dry.stdout), &dryRep); err != nil {
		t.Fatalf("dry-run JSON: %v\n%s", err, dry.stdout)
	}
	if dryRep.SchemaVersion != "promptpacket-backfill/0.1" || dryRep.Range != "main..HEAD" || !dryRep.DryRun ||
		dryRep.CommitsConsidered != 1 || dryRep.CommitsAttached != 1 || dryRep.EntriesAttached != 1 ||
		dryRep.CommitsAlreadyLogged != 0 || dryRep.EntriesSkipped != 0 {
		t.Errorf("dry-run report = %+v", dryRep)
	}
	if len(dryRep.Attachments) != 1 || dryRep.Attachments[0].Commit != featureSHA || dryRep.Attachments[0].Entries != 1 {
		t.Errorf("dry-run attachments = %+v", dryRep.Attachments)
	}
	for _, text := range []string{dry.stdout, dry.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, "E2E backfill prompt marker") {
			t.Errorf("backfill --json output leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("dry-run wrote a note")
	}

	// Real run attaches the note with capture redaction and no trailers.
	res := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--json")
	if res.code != 0 {
		t.Fatalf("backfill --json = code %d stderr %q", res.code, res.stderr)
	}
	var rep struct {
		DryRun          bool `json:"dryRun"`
		CommitsAttached int  `json:"commitsAttached"`
		EntriesAttached int  `json:"entriesAttached"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
		t.Fatalf("backfill JSON: %v\n%s", err, res.stdout)
	}
	if rep.DryRun || rep.CommitsAttached != 1 || rep.EntriesAttached != 1 {
		t.Errorf("backfill report = %+v", rep)
	}
	if strings.Contains(res.stdout, secret) || strings.Contains(res.stderr, secret) || strings.Contains(res.stdout, "E2E backfill prompt marker") {
		t.Errorf("backfill output leaked prompt/secret:\nstdout=%s\nstderr=%s", res.stdout, res.stderr)
	}
	noteBody, ok := r.note(featureSHA)
	if !ok {
		t.Fatalf("backfill did not attach a note")
	}
	if strings.Contains(noteBody, secret) || !strings.Contains(noteBody, "[REDACTED:api-key]") || !strings.Contains(noteBody, "E2E backfill prompt marker") {
		t.Errorf("backfilled note not redacted as expected: %s", noteBody)
	}
	if msg := r.commitMessage(featureSHA); strings.Contains(msg, "PromptPacket-") {
		t.Errorf("backfill rewrote commit message: %q", msg)
	}
}

func TestBackfillCLIUsageFlagsAndExitCodes(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"a.txt": "a\n"})
	r.git("checkout", "-q", "-b", "feature")
	r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"b.txt": "b\n"})

	help := r.cli("backfill", "--help")
	if help.code != 0 || !strings.Contains(help.stdout, "promptpacket backfill") || !strings.Contains(help.stdout, "Usage:") {
		t.Errorf("backfill --help = code %d stdout %q stderr %q", help.code, help.stdout, help.stderr)
	}

	usageCases := []struct {
		name string
		args []string
		want string
	}{
		{"dry-run with push", []string{"backfill", "--dry-run", "--push"}, "--push cannot be combined with --dry-run"},
		{"remote requires push", []string{"backfill", "--remote", "origin"}, "--remote requires --push"},
		{"range missing value", []string{"backfill", "--range"}, "--range requires a value"},
		{"remote missing value", []string{"backfill", "--remote"}, "--remote requires a value"},
		{"unknown flag", []string{"backfill", "--nope"}, "unknown flag"},
		{"unexpected arg", []string{"backfill", "extra"}, "unexpected argument"},
	}
	for _, tc := range usageCases {
		res := r.cli(tc.args...)
		if res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%s = (%d, %q, %q), want exit 2 containing %q", tc.name, res.code, res.stdout, res.stderr, tc.want)
		}
	}

	// Invalid range/commit is a repository error (exit 1).
	badRange := r.cli("backfill", "--range", "no-such-ref")
	if badRange.code != 1 || !strings.Contains(badRange.stderr, "invalid commit") {
		t.Errorf("invalid range = (%d, %q, %q), want exit 1 invalid commit", badRange.code, badRange.stdout, badRange.stderr)
	}
	// --push with no local notes ref to push is exit 1 (nothing attached and no ref).
	noRef := r.cli("backfill", "--range", "main..HEAD", "--push")
	if noRef.code != 1 || !strings.Contains(noRef.stderr, "no local refs/notes/promptpacket ref exists") {
		t.Errorf("--push without notes ref = (%d, %q, %q), want exit 1 no-local-ref", noRef.code, noRef.stdout, noRef.stderr)
	}
}
