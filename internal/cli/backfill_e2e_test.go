package cli

import (
	"database/sql"
	"encoding/json"
	"os"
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
	for _, want := range []string{
		"promptpacket backfill [--range <range>] [--include-stale] [--dry-run]",
		"--branch <branch>", "--base <base-ref>", "--include-stale",
		"--range main..HEAD --include-stale",
		"no default base branch", "no PR-number or forge lookup", "no --pr flag",
		"watermark override flag", "binary never", "posts forge comments", "existing notes are never overwritten",
		"org policy clamp or lock", "not a config override",
	} {
		if !strings.Contains(help.stdout, want) {
			t.Errorf("backfill --help missing %q:\n%s", want, help.stdout)
		}
	}

	usageCases := []struct {
		name string
		args []string
		want string
	}{
		{"dry-run with push", []string{"backfill", "--dry-run", "--push"}, "--push cannot be combined with --dry-run"},
		{"remote requires push", []string{"backfill", "--remote", "origin"}, "--remote requires --push"},
		{"range missing value", []string{"backfill", "--range"}, "--range requires a value"},
		{"branch missing value", []string{"backfill", "--branch"}, "--branch requires a value"},
		{"base missing value", []string{"backfill", "--base"}, "--base requires a value"},
		{"remote missing value", []string{"backfill", "--remote"}, "--remote requires a value"},
		{"unknown flag", []string{"backfill", "--nope"}, "unknown flag"},
		{"unexpected arg", []string{"backfill", "extra"}, "unexpected argument"},
		{"branch without base", []string{"backfill", "--branch", "feature"}, "--branch requires --base"},
		{"base without branch", []string{"backfill", "--base", "main"}, "--base requires --branch"},
		{"range and branch conflict", []string{"backfill", "--range", "main..HEAD", "--branch", "feature", "--base", "main"}, "--branch cannot be combined with --range"},
		{"range and base conflict", []string{"backfill", "--range", "main..HEAD", "--base", "main"}, "--base cannot be combined with --range"},
		{"empty branch", []string{"backfill", "--branch", "  ", "--base", "main"}, "--branch must be a non-empty"},
		{"empty branch equals", []string{"backfill", "--branch=", "--base", "main"}, "--branch must be a non-empty"},
		{"empty base", []string{"backfill", "--branch", "feature", "--base="}, "--base must be a non-empty"},
		{"option-like branch", []string{"backfill", "--branch=--feature", "--base", "main"}, "--branch must be a non-empty"},
		{"option-like base", []string{"backfill", "--branch", "feature", "--base=--main"}, "--base must be a non-empty"},
		{"invalid branch syntax", []string{"backfill", "--branch", "bad name", "--base", "main"}, "--branch must be a non-empty"},
		{"invalid base syntax", []string{"backfill", "--branch", "feature", "--base", "main..other"}, "--base must be a non-empty"},
		{"padded branch", []string{"backfill", "--branch", " feature", "--base", "main"}, "--branch must be a non-empty"},
		{"padded base", []string{"backfill", "--branch", "feature", "--base", "main "}, "--base must be a non-empty"},
	}
	for _, tc := range usageCases {
		res := r.cli(tc.args...)
		if res.code != 2 || res.stdout != "" || !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%s = (%d, %q, %q), want exit 2 containing %q", tc.name, res.code, res.stdout, res.stderr, tc.want)
		}
	}
	// Validation errors are value-free: the invalid ref values are not echoed.
	for _, tc := range []struct {
		args      []string
		forbidden string
	}{
		{[]string{"backfill", "--branch", "s3cr3t-branch name", "--base", "main"}, "s3cr3t-branch name"},
		{[]string{"backfill", "--branch", "feature", "--base", "s3cr3t..base"}, "s3cr3t..base"},
		{[]string{"backfill", "--branch", "--synthetic-option", "--base", "main"}, "--synthetic-option"},
	} {
		res := r.cli(tc.args...)
		if res.code != 2 || strings.Contains(res.stderr, tc.forbidden) || strings.Contains(res.stdout, tc.forbidden) {
			t.Errorf("usage %v = (%d, %q, %q), want exit 2 value-free (no %q)", tc.args, res.code, res.stdout, res.stderr, tc.forbidden)
		}
	}

	// Invalid range/commit is a repository error (exit 1).
	badRange := r.cli("backfill", "--range", "no-such-ref")
	if badRange.code != 1 || !strings.Contains(badRange.stderr, "invalid commit") {
		t.Errorf("invalid range = (%d, %q, %q), want exit 1 invalid commit", badRange.code, badRange.stdout, badRange.stderr)
	}
	// A failed target resolution must not print the --include-stale bypass
	// warning before the error.
	badStaleRange := r.cli("backfill", "--range", "no-such-ref", "--include-stale")
	if badStaleRange.code != 1 || !strings.Contains(badStaleRange.stderr, "invalid commit") || strings.Contains(badStaleRange.stderr, "--include-stale") {
		t.Errorf("--include-stale invalid range = (%d, %q, %q), want exit 1 without bypass warning", badStaleRange.code, badStaleRange.stdout, badStaleRange.stderr)
	}
	// Syntactically valid but nonexistent branch/base refs fail at range
	// resolution (exit 1) and never echo the ref values or the bypass warning.
	badBranch := r.cli("backfill", "--branch", "no-such-branch", "--base", "main", "--include-stale")
	if badBranch.code != 1 || !strings.Contains(badBranch.stderr, "invalid commit range") || strings.Contains(badBranch.stderr, "no-such-branch") || strings.Contains(badBranch.stderr, "--include-stale") {
		t.Errorf("nonexistent branch = (%d, %q, %q), want exit 1 value-free invalid commit range without bypass warning", badBranch.code, badBranch.stdout, badBranch.stderr)
	}
	// --push with no local notes ref to push is exit 1 (nothing attached and no ref).
	noRef := r.cli("backfill", "--range", "main..HEAD", "--push")
	if noRef.code != 1 || !strings.Contains(noRef.stderr, "no local refs/notes/promptpacket ref exists") {
		t.Errorf("--push without notes ref = (%d, %q, %q), want exit 1 no-local-ref", noRef.code, noRef.stdout, noRef.stderr)
	}
}

func TestE2EBackfillCLIBranchBaseTargeting(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature")
	featureSHA := r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"feature.txt": "feature\n"})

	const secret = "sk-BACKFILLBRANCHsecret1234567890"
	const marker = "E2E branch targeting prompt marker"
	const prompt = marker + " with API_KEY=" + secret
	dbPath := filepath.Join(t.TempDir(), "opencode-backfill-branch.db")
	writeBackfillOpenCodeDB(t, dbPath, r.dir, base.Add(10*time.Second), prompt)
	extra := []string{"OPENCODE_DB=" + dbPath}

	// Human dry-run reports the resolved <base>..<branch> range.
	human := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--dry-run")
	if human.code != 0 {
		t.Fatalf("backfill --branch --base --dry-run = code %d stderr %q", human.code, human.stderr)
	}
	if !strings.Contains(human.stdout, "main..feature") || !strings.Contains(human.stdout, "would attach") {
		t.Errorf("human dry-run stdout = %q, want resolved range and would-attach", human.stdout)
	}
	for _, text := range []string{human.stdout, human.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("branch targeting human output leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("branch targeting dry-run wrote a note")
	}

	// JSON dry-run: resolved range, additive includeStale indicator, value-free.
	dry := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--dry-run", "--json")
	if dry.code != 0 {
		t.Fatalf("backfill --branch --base --dry-run --json = code %d stderr %q", dry.code, dry.stderr)
	}
	var dryRep struct {
		SchemaVersion   string   `json:"schemaVersion"`
		Range           string   `json:"range"`
		DryRun          bool     `json:"dryRun"`
		IncludeStale    bool     `json:"includeStale"`
		CommitsAttached int      `json:"commitsAttached"`
		EntriesAttached int      `json:"entriesAttached"`
		EntriesSkipped  int      `json:"entriesSkipped"`
		Warnings        []string `json:"warnings"`
		Attachments     []struct {
			Commit  string `json:"commit"`
			Entries int    `json:"entries"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(dry.stdout), &dryRep); err != nil {
		t.Fatalf("branch targeting JSON: %v\n%s", err, dry.stdout)
	}
	if dryRep.SchemaVersion != "promptpacket-backfill/0.1" || dryRep.Range != "main..feature" || !dryRep.DryRun || dryRep.IncludeStale ||
		dryRep.CommitsAttached != 1 || dryRep.EntriesAttached != 1 || dryRep.EntriesSkipped != 0 {
		t.Errorf("branch targeting dry-run report = %+v", dryRep)
	}
	if len(dryRep.Attachments) != 1 || dryRep.Attachments[0].Commit != featureSHA || dryRep.Attachments[0].Entries != 1 {
		t.Errorf("branch targeting dry-run attachments = %+v", dryRep.Attachments)
	}
	if !strings.Contains(dry.stdout, `"includeStale": false`) {
		t.Errorf("branch targeting JSON missing includeStale indicator:\n%s", dry.stdout)
	}
	for _, text := range []string{dry.stdout, dry.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("branch targeting JSON output leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("branch targeting JSON dry-run wrote a note")
	}

	// Real run attaches the note with redaction and no trailers.
	res := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--json")
	if res.code != 0 {
		t.Fatalf("backfill --branch --base --json = code %d stderr %q", res.code, res.stderr)
	}
	var rep struct {
		Range           string `json:"range"`
		DryRun          bool   `json:"dryRun"`
		IncludeStale    bool   `json:"includeStale"`
		CommitsAttached int    `json:"commitsAttached"`
		EntriesAttached int    `json:"entriesAttached"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
		t.Fatalf("branch targeting backfill JSON: %v\n%s", err, res.stdout)
	}
	if rep.Range != "main..feature" || rep.DryRun || rep.IncludeStale || rep.CommitsAttached != 1 || rep.EntriesAttached != 1 {
		t.Errorf("branch targeting backfill report = %+v", rep)
	}
	noteBody, ok := r.note(featureSHA)
	if !ok {
		t.Fatalf("branch targeting backfill did not attach a note")
	}
	if strings.Contains(noteBody, secret) || !strings.Contains(noteBody, "[REDACTED:api-key]") || !strings.Contains(noteBody, marker) {
		t.Errorf("branch targeting backfilled note not redacted as expected")
	}
	if msg := r.commitMessage(featureSHA); strings.Contains(msg, "PromptPacket-") {
		t.Errorf("backfill rewrote commit message: %q", msg)
	}
}

func TestE2EBackfillCLIIncludeStale(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	// Base commit 100 days ago, feature commit 60 days after it: the prompt
	// (10s after base) is ~60 days older than the feature commit, beyond the
	// default 30-day attachStaleWindowDays cutoff.
	base := time.Now().UTC().Add(-100 * 24 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature")
	featureSHA := r.commitAt(base.Add(60*24*time.Hour), "feature commit", map[string]string{"feature.txt": "feature\n"})

	const secret = "sk-BACKFILLSTALECLIsecret12345678"
	const marker = "E2E stale prompt marker"
	const prompt = marker + " with API_KEY=" + secret
	dbPath := filepath.Join(t.TempDir(), "opencode-backfill-stale.db")
	writeBackfillOpenCodeDB(t, dbPath, r.dir, base.Add(10*time.Second), prompt)
	extra := []string{"OPENCODE_DB=" + dbPath}
	watermarkPath := filepath.Join(r.gitDir(), "promptpacket", "capture-watermark.json")

	type staleReport struct {
		SchemaVersion        string   `json:"schemaVersion"`
		Range                string   `json:"range"`
		DryRun               bool     `json:"dryRun"`
		IncludeStale         bool     `json:"includeStale"`
		CommitsConsidered    int      `json:"commitsConsidered"`
		CommitsAttached      int      `json:"commitsAttached"`
		EntriesAttached      int      `json:"entriesAttached"`
		CommitsAlreadyLogged int      `json:"commitsAlreadyLogged"`
		EntriesSkipped       int      `json:"entriesSkipped"`
		Warnings             []string `json:"warnings"`
	}
	decode := func(t *testing.T, text string) staleReport {
		t.Helper()
		var rep staleReport
		if err := json.Unmarshal([]byte(text), &rep); err != nil {
			t.Fatalf("include-stale JSON: %v\n%s", err, text)
		}
		return rep
	}

	// Default: stale entries are still skipped; no override warning.
	defaultRun := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--dry-run", "--json")
	if defaultRun.code != 0 {
		t.Fatalf("default stale --dry-run = code %d stderr %q", defaultRun.code, defaultRun.stderr)
	}
	var defaultRep staleReport
	if err := json.Unmarshal([]byte(defaultRun.stdout), &defaultRep); err != nil {
		t.Fatalf("default stale JSON: %v\n%s", err, defaultRun.stdout)
	}
	if defaultRep.Range != "main..feature" || !defaultRep.DryRun || defaultRep.IncludeStale || defaultRep.EntriesAttached != 0 || defaultRep.CommitsAttached != 0 || defaultRep.EntriesSkipped != 1 {
		t.Errorf("default stale report = %+v", defaultRep)
	}
	if strings.Contains(defaultRun.stdout, "--include-stale") || strings.Contains(defaultRun.stderr, "--include-stale") {
		t.Errorf("default run mentioned include-stale: stdout=%q stderr=%q", defaultRun.stdout, defaultRun.stderr)
	}

	// --include-stale works with --range targeting too (the flag is independent
	// of branch/base targeting): same override, range echoed as given, nothing
	// written on --dry-run.
	rangeDry := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--include-stale", "--dry-run", "--json")
	if rangeDry.code != 0 {
		t.Fatalf("--range --include-stale --dry-run --json = code %d stderr %q", rangeDry.code, rangeDry.stderr)
	}
	rangeRep := decode(t, rangeDry.stdout)
	if rangeRep.Range != "main..HEAD" || !rangeRep.DryRun || !rangeRep.IncludeStale || rangeRep.CommitsAttached != 1 || rangeRep.EntriesAttached != 1 || rangeRep.EntriesSkipped != 0 {
		t.Errorf("--range --include-stale report = %+v", rangeRep)
	}
	rangeWarn := strings.Join(rangeRep.Warnings, "\n")
	if !strings.Contains(rangeWarn, "--include-stale") || !strings.Contains(rangeWarn, "30-day") || !strings.Contains(rangeDry.stderr, "--include-stale") || !strings.Contains(rangeDry.stderr, "30-day") {
		t.Errorf("--range --include-stale warnings = %q stderr=%q", rangeWarn, rangeDry.stderr)
	}
	for _, text := range []string{rangeDry.stdout, rangeDry.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("--range --include-stale output leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("--range --include-stale --dry-run wrote a note")
	}
	if _, err := os.Stat(watermarkPath); err == nil {
		t.Errorf("--range --include-stale --dry-run wrote a capture watermark")
	}

	// --include-stale --dry-run human: loud value-free warning, resolved range,
	// no note and no watermark written.
	humanDry := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--include-stale", "--dry-run")
	if humanDry.code != 0 {
		t.Fatalf("--include-stale --dry-run = code %d stderr %q", humanDry.code, humanDry.stderr)
	}
	if !strings.Contains(humanDry.stdout, "main..feature") || !strings.Contains(humanDry.stdout, "--include-stale") || !strings.Contains(humanDry.stdout, "would attach") {
		t.Errorf("human include-stale dry-run stdout = %q", humanDry.stdout)
	}
	if !strings.Contains(humanDry.stderr, "--include-stale") || !strings.Contains(humanDry.stderr, "30-day") {
		t.Errorf("human include-stale dry-run stderr = %q, want loud warning with effective N-day value", humanDry.stderr)
	}
	for _, text := range []string{humanDry.stdout, humanDry.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("include-stale human output leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("--include-stale --dry-run wrote a note")
	}
	if _, err := os.Stat(watermarkPath); err == nil {
		t.Errorf("--include-stale --dry-run wrote a capture watermark")
	}

	// --include-stale --dry-run --json: indicator, warning with N-day value,
	// nothing written, value-free.
	dry := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--include-stale", "--dry-run", "--json")
	if dry.code != 0 {
		t.Fatalf("--include-stale --dry-run --json = code %d stderr %q", dry.code, dry.stderr)
	}
	dryRep := decode(t, dry.stdout)
	if dryRep.SchemaVersion != "promptpacket-backfill/0.1" || dryRep.Range != "main..feature" || !dryRep.DryRun || !dryRep.IncludeStale ||
		dryRep.CommitsConsidered != 1 || dryRep.CommitsAttached != 1 || dryRep.EntriesAttached != 1 || dryRep.EntriesSkipped != 0 {
		t.Errorf("include-stale dry-run report = %+v", dryRep)
	}
	dryWarn := strings.Join(dryRep.Warnings, "\n")
	if !strings.Contains(dryWarn, "--include-stale") || !strings.Contains(dryWarn, "30-day") || !strings.Contains(dry.stderr, "--include-stale") || !strings.Contains(dry.stderr, "30-day") {
		t.Errorf("include-stale dry-run warnings = %q stderr=%q", dryWarn, dry.stderr)
	}
	if !strings.Contains(dry.stdout, `"includeStale": true`) {
		t.Errorf("include-stale JSON missing includeStale indicator:\n%s", dry.stdout)
	}
	for _, text := range []string{dry.stdout, dry.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("include-stale dry-run JSON leaked prompt/secret:\n%s", text)
		}
	}
	if _, ok := r.note(featureSHA); ok {
		t.Errorf("--include-stale --dry-run --json wrote a note")
	}
	if _, err := os.Stat(watermarkPath); err == nil {
		t.Errorf("--include-stale --dry-run --json wrote a capture watermark")
	}

	// Real --include-stale run attaches the stale entry and lets the unchanged
	// watermark gate advance (no skips, newest entry <= last processed commit).
	out := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--include-stale", "--json")
	if out.code != 0 {
		t.Fatalf("--include-stale --json = code %d stderr %q", out.code, out.stderr)
	}
	outRep := decode(t, out.stdout)
	if outRep.Range != "main..feature" || outRep.DryRun || !outRep.IncludeStale || outRep.CommitsAttached != 1 || outRep.EntriesAttached != 1 || outRep.EntriesSkipped != 0 {
		t.Errorf("include-stale report = %+v", outRep)
	}
	if !strings.Contains(out.stderr, "--include-stale") || !strings.Contains(out.stderr, "30-day") {
		t.Errorf("include-stale real run stderr missing warning: %q", out.stderr)
	}
	for _, text := range []string{out.stdout, out.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) {
			t.Errorf("include-stale real output leaked prompt/secret:\n%s", text)
		}
	}
	firstNote, ok := r.note(featureSHA)
	if !ok {
		t.Fatalf("--include-stale did not attach the stale prompt note")
	}
	if strings.Contains(firstNote, secret) || !strings.Contains(firstNote, "[REDACTED:api-key]") || !strings.Contains(firstNote, marker) {
		t.Errorf("include-stale backfilled note not redacted as expected")
	}
	if _, err := os.Stat(watermarkPath); err != nil {
		t.Errorf("watermark did not advance under unchanged gate: %v", err)
	}

	// Rerun with --include-stale (after removing the watermark): existing note
	// preserved, entries skipped, watermark gate stays closed.
	if err := os.Remove(watermarkPath); err != nil {
		t.Fatalf("remove watermark: %v", err)
	}
	again := r.cliEnv(extra, "backfill", "--branch", "feature", "--base", "main", "--include-stale", "--json")
	if again.code != 0 {
		t.Fatalf("--include-stale rerun = code %d stderr %q", again.code, again.stderr)
	}
	againRep := decode(t, again.stdout)
	if !againRep.IncludeStale || againRep.CommitsAlreadyLogged != 1 || againRep.CommitsAttached != 0 || againRep.EntriesAttached != 0 || againRep.EntriesSkipped != 1 {
		t.Errorf("include-stale rerun report = %+v", againRep)
	}
	secondNote, ok := r.note(featureSHA)
	if !ok || secondNote != firstNote {
		t.Errorf("existing note overwritten on rerun")
	}
	if _, err := os.Stat(watermarkPath); err == nil {
		t.Errorf("watermark advanced despite skipped existing-note entries under --include-stale")
	}
}
