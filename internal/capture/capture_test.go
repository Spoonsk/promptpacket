package capture

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/redaction"
)

func newCaptureRepo(t *testing.T) (gitutil.Repo, string, string) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	common := filepath.Join(dir, ".git")
	pending := filepath.Join(common, "promptpacket", "pending.json")
	// Isolate the Claude Code provider's default discovery from any ambient
	// host ~/.claude/projects store so capture tests stay hermetic.
	isolateClaudeTestDiscovery(t)
	return gitutil.Repo{Root: dir, GitDir: common}, common, pending
}

func isolateClaudeTestDiscovery(t *testing.T) {
	t.Helper()
	claudeConfig := filepath.Join(t.TempDir(), "claude-empty")
	if err := os.MkdirAll(filepath.Join(claudeConfig, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeConfig)
}

func testOptions(t *testing.T, repo gitutil.Repo, common, pending string) Options {
	t.Helper()
	return Options{
		Repo:                repo,
		CommonGitDir:        common,
		PendingPath:         pending,
		ReasoningTailLength: 180,
		Now:                 time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC),
		ProviderLocations:   map[string][]string{},
	}
}

func setTestProviderLocations(opts *Options, openCodePath string, copilotDirs []string) {
	if opts.ProviderLocations == nil {
		opts.ProviderLocations = map[string][]string{}
	}
	opts.ProviderLocations[SourceOpenCode] = []string{openCodePath}
	opts.ProviderLocations[SourceCopilot] = append([]string(nil), copilotDirs...)
}

func emptyCopilotUserDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "User", "workspaceStorage"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readPendingEntries(t *testing.T, path string) []logschema.Entry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := logschema.ParseStream(data)
	if err != nil {
		t.Fatalf("parse pending: %v", err)
	}
	return entries
}

func assertFileLacks(t *testing.T, path string, forbidden ...string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	s := string(data)
	for _, f := range forbidden {
		if strings.Contains(s, f) {
			t.Errorf("%s leaked forbidden value %q", filepath.Base(path), f)
		}
	}
}

func walkFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info == nil || info.IsDir() {
			return nil
		}
		if data, rerr := os.ReadFile(path); rerr == nil {
			files[path] = data
		}
		return nil
	})
	return files
}

func openFixtureDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open fixture sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE session_v2 (
			id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT, version TEXT, model TEXT,
			time_created INTEGER, time_updated INTEGER)`,
		`CREATE TABLE session_message (
			id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
			time_created INTEGER, time_updated INTEGER, data TEXT)`,
		`CREATE TABLE session_part (
			message_id TEXT, session_id TEXT, ordinal INTEGER, type TEXT, call_id TEXT,
			time_created INTEGER, time_updated INTEGER, data TEXT)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			db.Close()
			t.Fatalf("create fixture table: %v", err)
		}
	}
	return db
}

const (
	syntheticKeySecret     = "sk-CORPUSfakeCORPUSfake"
	syntheticGHToken       = "ghp_CORPUSfakeCORPUSfakeCORPUSfake"
	syntheticReasonSecret  = "sk-CORPUSfakeCORPUSfake"
	syntheticImageBodySent = "VEhJU19JU19BX1NZTlRIRVRJQ19JTUFHRV9CT0RZ"
)

type fixtureSession struct {
	id, parent, dir, title, model string
	created, updated              int64
}

func insertFixtureSession(t *testing.T, db *sql.DB, s fixtureSession) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO session_v2(id,parent_id,directory,title,version,model,time_created,time_updated)
		VALUES (?,?,?,?,?,?,?,?)`, s.id, nullable(s.parent), s.dir, s.title, "2.4.3", s.model, s.created, s.updated)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func insertFixtureMessage(t *testing.T, db *sql.DB, sessionID, id, typ string, seq, createdMs int64, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal message data: %v", err)
	}
	_, err = db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data)
		VALUES (?,?,?,?,?,?,?)`, id, sessionID, typ, seq, createdMs, createdMs, string(raw))
	if err != nil {
		t.Fatalf("insert message: %v", err)
	}
}

func insertFixturePart(t *testing.T, db *sql.DB, sessionID, messageID string, ordinal int, typ string, data any) {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal part data: %v", err)
	}
	_, err = db.Exec(`INSERT INTO session_part(message_id,session_id,ordinal,type,call_id,time_created,time_updated,data)
		VALUES (?,?,?,?,?,?,?,?)`, messageID, sessionID, ordinal, typ, nil, 1798410000000, 1798410000000, string(raw))
	if err != nil {
		t.Fatalf("insert part: %v", err)
	}
}

func fixtureUserData(text string, attachImage bool) map[string]any {
	data := map[string]any{
		"time": map[string]any{"created": int64(1798410001000)},
		"text": text,
	}
	if attachImage {
		data["files"] = []any{map[string]any{
			"name":   "screenshot.png",
			"mime":   "image/png",
			"data":   syntheticImageBodySent,
			"source": "paste",
		}}
	}
	return data
}

func fixtureAssistantData(model string, tokens map[string]any, finish string, createdMs int64) map[string]any {
	return fixtureAssistantDataWithAgent(model, "build", tokens, finish, createdMs)
}

func fixtureAssistantDataWithAgent(model, agent string, tokens map[string]any, finish string, createdMs int64) map[string]any {
	return map[string]any{
		"time":    map[string]any{"created": createdMs, "completed": createdMs + 100},
		"agent":   agent,
		"model":   map[string]any{"id": model, "providerID": "synthetic"},
		"finish":  finish,
		"tokens":  tokens,
		"content": []any{},
	}
}

func TestDisplayModelMapsKnownIdentifiers(t *testing.T) {
	cases := []struct {
		raw       string
		wantName  string
		wantUnres bool
		wantRawID string
	}{
		{"copilot/auto", "copilot/auto", true, "copilot/auto"},
		{"", "unknown", true, "unknown"},
		{"copilot/unknown", "copilot/unknown", true, "copilot/unknown"},
		{"claude-sonnet-4-5-20250929", "Claude Sonnet 4.5", false, "claude-sonnet-4-5-20250929"},
		{"copilot/gpt-5-mini", "GPT-5 mini", false, "copilot/gpt-5-mini"},
		{"deepseek/deepseek-v4.1-flash", "DeepSeek v4.1 Flash", false, "deepseek/deepseek-v4.1-flash"},
	}
	for _, tc := range cases {
		got := DisplayModel(tc.raw)
		if got.Name != tc.wantName || got.Unresolved != tc.wantUnres || got.RawID != tc.wantRawID {
			t.Errorf("DisplayModel(%q) = %+v, want name=%q unresolved=%v rawId=%q", tc.raw, got, tc.wantName, tc.wantUnres, tc.wantRawID)
		}
		if got.Unresolved && got.Version != "" {
			t.Errorf("DisplayModel(%q) unresolved but has version", tc.raw)
		}
	}
}

func TestMapPromptEntryRedactsPromptReasoningAndPaths(t *testing.T) {
	opts := testOptions(t, gitutil.Repo{}, "", "")
	opts.ReasoningTailLength = 40
	ruleJSON := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-fixture","pattern":"ACME_[A-Z0-9]{8,}","type":"token"}]}`
	set, err := redaction.ParseRulesBytes([]byte(ruleJSON))
	if err != nil {
		t.Fatalf("parse rules: %v", err)
	}
	opts.RuleSets = []*redaction.RuleSet{set}
	reasoning := strings.Repeat("r", 40) + " secret " + syntheticReasonSecret + " and ACME_FIXTESTSECRET end"
	rec := PromptRecord{
		Source:         SourceOpenCode,
		ConversationID: "ses_redact",
		EntryID:        "msg_redact_1",
		Sequence:       1,
		Timestamp:      time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		Prompt:         "Please keep the existing [REDACTED:api-key] placeholder. Fix the bug using API_KEY=" + syntheticKeySecret + " and ACME_FIXTESTSECRET",
		Model:          "claude-sonnet-4-5-20250929",
		Reasoning:      reasoning,
		PromptOrigin:   PromptOriginHuman,
		Usage:          &logschema.Usage{InputTokens: intPtr(12), OutputTokens: intPtr(3)},
	}
	got, ok, counts, err := mapPromptEntry(rec, []string{"src/" + syntheticKeySecret + ".go", "src/safe.go"}, opts)
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry = ok %v err %v", ok, err)
	}
	if got.SchemaVersion != logschema.SchemaVersion || got.Conversation.Source != SourceOpenCode {
		t.Errorf("entry core = %+v", got)
	}
	for _, forbidden := range []string{syntheticKeySecret, syntheticReasonSecret, "ACME_FIXTESTSECRET"} {
		if strings.Contains(got.Prompt, forbidden) || strings.Contains(got.ReasoningTail, forbidden) {
			t.Errorf("mapped entry leaked raw value %q", forbidden)
		}
		if data, merr := json.Marshal(got); merr != nil || strings.Contains(string(data), forbidden) {
			t.Errorf("marshaled entry leaked raw value %q", forbidden)
		}
	}
	if !strings.Contains(got.Prompt, "[REDACTED:api-key]") || !strings.Contains(got.Prompt, "[REDACTED:token]") {
		t.Errorf("typed placeholders missing: %q", got.Prompt)
	}
	if !strings.HasPrefix(got.Prompt, "Please keep the existing [REDACTED:api-key] placeholder.") {
		t.Errorf("existing placeholder/near-miss text not preserved: %q", got.Prompt)
	}
	// Redaction is idempotent: the stored text carries stable typed placeholders.
	if again, rerr := redaction.RedactWithRules(got.Prompt, set); rerr != nil || again.Text != got.Prompt {
		t.Errorf("redacted stored prompt is not idempotent: %q -> %q (err %v)", got.Prompt, again.Text, rerr)
	}
	if len([]rune(got.ReasoningTail)) > 40 {
		t.Errorf("reasoning tail length = %d, want <= 40", len([]rune(got.ReasoningTail)))
	}
	if !strings.Contains(got.ReasoningTail, "end") {
		t.Errorf("reasoning tail should keep the end of redacted reasoning: %q", got.ReasoningTail)
	}
	sawSafe, sawRedacted := false, false
	for _, p := range got.FilesChanged {
		if strings.Contains(p, syntheticKeySecret) {
			t.Errorf("filesChanged path leaked raw secret: %q", p)
		}
		if p == "src/safe.go" {
			sawSafe = true
		}
		if strings.Contains(p, "[REDACTED:api-key]") {
			sawRedacted = true
		}
	}
	if !sawSafe || !sawRedacted {
		t.Errorf("filesChanged = %v, want safe path preserved and secret-bearing path redacted", got.FilesChanged)
	}
	if got.Usage == nil || got.Usage.InputTokens == nil || *got.Usage.InputTokens != 12 || *got.Usage.OutputTokens != 3 || got.Usage.CacheReadTokens != nil {
		t.Errorf("usage = %+v", got.Usage)
	}
	if got.Model.Name != "Claude Sonnet 4.5" || got.Model.RawID != "claude-sonnet-4-5-20250929" {
		t.Errorf("model = %+v", got.Model)
	}
	if counts[redaction.TypeAPIKey] == 0 || counts[redaction.TypeToken] == 0 {
		t.Errorf("redaction counts = %v", counts)
	}
}

func intPtr(v int) *int { return &v }

func TestMapPromptEntryDropsBinaryAndOrchestrator(t *testing.T) {
	opts := testOptions(t, gitutil.Repo{}, "", "")
	if _, ok, _, err := mapPromptEntry(PromptRecord{
		Source: SourceOpenCode, ConversationID: "ses_x", Sequence: 1,
		Timestamp: time.Now().UTC(), Prompt: "binary\x00prompt", Model: "m", PromptOrigin: PromptOriginHuman,
	}, nil, opts); err != nil || ok {
		t.Errorf("binary prompt was not dropped: ok=%v err=%v", ok, err)
	}
	if _, ok, _, err := mapPromptEntry(PromptRecord{
		Source: SourceOpenCode, ConversationID: "ses_x", Sequence: 1,
		Timestamp: time.Now().UTC(), Prompt: "valid prompt", Model: "m", PromptOrigin: PromptOriginOrchestrator,
	}, nil, opts); err != nil || ok {
		t.Errorf("orchestrator prompt was not excluded: ok=%v err=%v", ok, err)
	}
}

func TestReasoningTailRedactThenTruncateHonorsLength(t *testing.T) {
	base := PromptRecord{
		Source: SourceOpenCode, ConversationID: "ses_reason", Sequence: 1,
		Timestamp: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
		Prompt:    "normal prompt", Model: "gpt-5", PromptOrigin: PromptOriginHuman,
		Reasoning: "leading text then " + syntheticReasonSecret + " trailing end",
	}
	const whole = "leading text then [REDACTED:api-key] trailing end"
	for _, tc := range []struct {
		length int
		want   string
	}{
		{0, whole},
		{-1, whole},
		{2000, whole},
		// Window starts inside the [REDACTED:api-key] token; the cut advances
		// to the next word start ("trailing end") instead of starting mid-word.
		{30, "trailing end"},
	} {
		opts := testOptions(t, gitutil.Repo{}, "", "")
		opts.ReasoningTailLength = tc.length
		rec := base
		entry, ok, _, err := mapPromptEntry(rec, nil, opts)
		if err != nil || !ok {
			t.Fatalf("length %d: mapPromptEntry err=%v ok=%v", tc.length, err, ok)
		}
		if entry.ReasoningTail != tc.want {
			t.Errorf("length %d: tail = %q, want %q", tc.length, entry.ReasoningTail, tc.want)
		}
		if tc.length > 0 && len([]rune(entry.ReasoningTail)) > tc.length {
			t.Errorf("length %d: tail runes = %d exceeds budget", tc.length, len([]rune(entry.ReasoningTail)))
		}
		if strings.Contains(entry.ReasoningTail, syntheticReasonSecret) {
			t.Errorf("length %d: raw reasoning secret leaked", tc.length)
		}
	}
}

func TestTargetPromptForRepoMultiRootSafeRules(t *testing.T) {
	root := t.TempDir()
	repoA := filepath.Join(root, "A")
	repoB := filepath.Join(root, "B")
	if err := os.MkdirAll(filepath.Join(repoA, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoB, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	session := CapturedSession{Source: SourceCopilot, ConversationID: "sid", WorkspaceRoots: []string{root}, Direct: false}
	aPath := filepath.Join(repoA, "src", "a.go")
	bPath := filepath.Join(repoB, "src", "b.go")
	cases := []struct {
		name       string
		hints      []string
		wantA      bool
		wantB      bool
		wantReason string
	}{
		{"a-only", []string{aPath}, true, false, ""},
		{"b-only", []string{bPath}, false, true, ""},
		{"both", []string{aPath, bPath}, true, true, ""},
		{"none", nil, false, false, "insufficient path evidence"},
		{"outside", []string{filepath.Join(t.TempDir(), "other.txt")}, false, false, "outside this repository"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := PromptRecord{PathHints: tc.hints, FilesChanged: tc.hints}
			incA, changedA, reasonA := targetPromptForRepo(rec, session, repoA)
			incB, changedB, reasonB := targetPromptForRepo(rec, session, repoB)
			if incA != tc.wantA || incB != tc.wantB {
				t.Errorf("include A/B = %v/%v, want %v/%v (reasons %q/%q)", incA, incB, tc.wantA, tc.wantB, reasonA, reasonB)
			}
			if !tc.wantA && tc.wantReason != "" && !strings.Contains(reasonA, tc.wantReason) {
				t.Errorf("A reason = %q, want contains %q", reasonA, tc.wantReason)
			}
			if tc.wantA && len(changedA) != 1 {
				t.Errorf("A filesChanged = %v", changedA)
			}
			if tc.wantB && len(changedB) != 1 {
				t.Errorf("B filesChanged = %v", changedB)
			}
			// Direct single-repo session attributes even without path evidence.
			direct := session
			direct.Direct = true
			if inc, _, _ := targetPromptForRepo(PromptRecord{}, direct, repoA); !inc {
				t.Errorf("direct session prompt without evidence was not attributed")
			}
		})
	}
}

func TestOpenCodeSyncCapturesRedactsWatermarksAndSkipsUnchanged(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	sessDir := filepath.ToSlash(repo.Root)
	if runtime.GOOS == "windows" {
		sessDir = strings.ToLower(sessDir)
	}
	sessionID := "ses_live_fixture"
	insertFixtureSession(t, db, fixtureSession{
		id: sessionID, dir: sessDir,
		model:   `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`,
		created: 1798410000000, updated: 1798410010000,
	})
	// Child/subagent session: must be classified orchestrator and excluded.
	insertFixtureSession(t, db, fixtureSession{
		id: "ses_child_orchestrator", parent: sessionID, dir: sessDir,
		model:   `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`,
		created: 1798410000000, updated: 1798410020000,
	})
	insertFixtureMessage(t, db, "ses_child_orchestrator", "msg_child_u", "user", 1, 1798410005000,
		fixtureUserData("CHILD-ORCHESTRATOR-PROMPT should never be emitted", false))
	insertFixtureMessage(t, db, "ses_child_orchestrator", "msg_child_a", "assistant", 2, 1798410006000,
		fixtureAssistantData("claude-sonnet-4-5-20250929", nil, "stop", 1798410006000))

	// Prompt 1: synthetic secrets in prompt + reasoning + changed paths; two assistant models.
	insertFixtureMessage(t, db, sessionID, "msg_u1", "user", 4, 1798410001000,
		fixtureUserData("Fix the login flow with API_KEY="+syntheticKeySecret+" and keep [REDACTED:api-key]", true))
	insertFixtureMessage(t, db, sessionID, "msg_a1", "assistant", 5, 1798410002000,
		fixtureAssistantData("claude-sonnet-4-5-20250929",
			map[string]any{"input": 100, "output": 20, "reasoning": 7, "cache": map[string]any{"read": 50, "write": 0}},
			"tool-calls", 1798410002000))
	insertFixturePart(t, db, sessionID, "msg_a1", 0, "reasoning",
		map[string]any{"type": "reasoning", "text": strings.Repeat("r", 260) + " " + syntheticReasonSecret + " final reasoning tail"})
	insertFixturePart(t, db, sessionID, "msg_a1", 1, "tool",
		map[string]any{"type": "tool", "name": "edit", "state": map[string]any{"status": "completed", "input": map[string]any{"path": filepath.Join(repo.Root, "src", "login.go"), "oldString": "a", "newString": "b"}}})
	insertFixturePart(t, db, sessionID, "msg_a1", 2, "tool",
		map[string]any{"type": "tool", "name": "read", "state": map[string]any{"status": "completed", "input": map[string]any{"path": filepath.Join(repo.Root, "go.mod")}}})
	insertFixtureMessage(t, db, sessionID, "msg_a2", "assistant", 6, 1798410003000,
		fixtureAssistantData("gpt-5", map[string]any{"input": 10, "output": 2}, "stop", 1798410003000))
	insertFixturePart(t, db, sessionID, "msg_a2", 0, "tool",
		map[string]any{"type": "tool", "name": "write", "state": map[string]any{"status": "completed", "input": map[string]any{"path": filepath.Join(repo.Root, "src", "new_file.go"), "content": "package x"}}})
	insertFixtureMessage(t, db, sessionID, "msg_idle1", "idle", 7, 1798410003500, map[string]any{"outcome": "succeeded"})

	// Scaffolding/records that must not become prompts.
	insertFixtureMessage(t, db, sessionID, "msg_sys", "system", 8, 1798410003600, map[string]any{"text": "SENTINEL-SYSTEM-INJECTED"})
	insertFixtureMessage(t, db, sessionID, "msg_syn", "synthetic", 9, 1798410003700, map[string]any{"text": "SENTINEL-SYNTHETIC"})
	insertFixtureMessage(t, db, sessionID, "msg_shell", "shell", 10, 1798410003800, map[string]any{"command": "ls -la", "status": "exited", "exit": 0})
	insertFixtureMessage(t, db, sessionID, "msg_comp", "compaction", 11, 1798410003900, map[string]any{"status": "completed", "reason": "auto", "summary": "SENTINEL-COMPACTION"})

	// Prompt 2: near-miss normal prompt with another secret; single assistant model.
	insertFixtureMessage(t, db, sessionID, "msg_u2", "user", 12, 1798410004000,
		fixtureUserData("Second prompt with token "+syntheticGHToken+" and normal README instructions", false))
	insertFixtureMessage(t, db, sessionID, "msg_a3", "assistant", 13, 1798410004500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410004500))
	insertFixtureMessage(t, db, sessionID, "msg_idle2", "idle", 14, 1798410004700, map[string]any{"outcome": "succeeded"})

	// Binary/attachment-only user records must be dropped and images never captured.
	insertFixtureMessage(t, db, sessionID, "msg_u_bin", "user", 15, 1798410004800, fixtureUserData("binary\x00prompt "+syntheticKeySecret, false))
	insertFixtureMessage(t, db, sessionID, "msg_a_bin", "assistant", 16, 1798410004850,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410004850))
	insertFixtureMessage(t, db, sessionID, "msg_u_img", "user", 17, 1798410004900, fixtureUserData("", true))
	insertFixtureMessage(t, db, sessionID, "msg_a_img", "assistant", 18, 1798410004950,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410004950))

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})

	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync: %v\nwarnings: %v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 || !res.PendingWritten || !res.WatermarkUpdated {
		t.Fatalf("result = %+v warnings=%v", res, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 {
		t.Fatalf("pending entries = %d, want 2", len(entries))
	}
	if entries[0].Conversation.Source != SourceOpenCode || entries[0].Conversation.ID != sessionID {
		t.Errorf("entry conversation = %+v", entries[0].Conversation)
	}
	if entries[0].EntryID != "msg_u1" || entries[0].Sequence != 1 {
		t.Errorf("entry 0 identity = %q seq %d", entries[0].EntryID, entries[0].Sequence)
	}
	if entries[1].EntryID != "msg_u2" || entries[1].Sequence != 2 {
		t.Errorf("entry 1 identity = %q seq %d", entries[1].EntryID, entries[1].Sequence)
	}
	if entries[0].PromptOrigin != PromptOriginHuman || entries[1].PromptOrigin != PromptOriginHuman {
		t.Errorf("promptOrigin = %q/%q", entries[0].PromptOrigin, entries[1].PromptOrigin)
	}
	if _, err := time.Parse(time.RFC3339Nano, entries[0].Timestamp); err != nil || !strings.HasSuffix(entries[0].Timestamp, "Z") {
		t.Errorf("timestamp not UTC RFC3339: %q (%v)", entries[0].Timestamp, err)
	}
	if entries[0].Model.Name != "Claude Sonnet 4.5" || entries[0].Model.RawID != "claude-sonnet-4-5-20250929" {
		t.Errorf("model = %+v", entries[0].Model)
	}
	if len(entries[0].MessageModels) != 2 || entries[0].MessageModels[0].RawID != "claude-sonnet-4-5-20250929" || entries[0].MessageModels[1].RawID != "gpt-5" {
		t.Errorf("messageModels = %+v", entries[0].MessageModels)
	}
	if entries[1].MessageModels != nil {
		t.Errorf("single-model messageModels should be omitted: %+v", entries[1].MessageModels)
	}
	// Default test capture length 180 with word-boundary truncation: the
	// window starts inside the repeated "r" run, so the tail starts at the
	// next word boundary (the redacted placeholder) and never mid-word.
	if entries[0].ReasoningTail != "[REDACTED:api-key] final reasoning tail" || strings.Contains(entries[0].ReasoningTail, syntheticReasonSecret) {
		t.Errorf("reasoning tail = %q", entries[0].ReasoningTail)
	}
	if got := entries[0].FilesChanged; len(got) != 2 || got[0] != "src/login.go" || got[1] != "src/new_file.go" {
		t.Errorf("filesChanged = %v", got)
	}
	if entries[0].Usage == nil || entries[0].Usage.InputTokens == nil || *entries[0].Usage.InputTokens != 110 ||
		entries[0].Usage.OutputTokens == nil || *entries[0].Usage.OutputTokens != 22 ||
		entries[0].Usage.ReasoningTokens == nil || *entries[0].Usage.ReasoningTokens != 7 ||
		entries[0].Usage.CacheReadTokens == nil || *entries[0].Usage.CacheReadTokens != 50 ||
		entries[0].Usage.CacheWriteTokens == nil || *entries[0].Usage.CacheWriteTokens != 0 {
		t.Errorf("usage = %+v", entries[0].Usage)
	}
	if entries[1].Usage != nil {
		t.Errorf("entry without tokens should omit usage")
	}

	// Raw values must never reach pending, watermark or any file under the repo.
	forbidden := []string{syntheticKeySecret, syntheticGHToken, syntheticReasonSecret, "CHILD-ORCHESTRATOR-PROMPT", "SENTINEL-SYSTEM-INJECTED", "SENTINEL-SYNTHETIC", "SENTINEL-COMPACTION", syntheticImageBodySent, "binary\x00prompt"}
	forbidden = append(forbidden, base64.StdEncoding.EncodeToString([]byte(syntheticImageBodySent)))
	for path, data := range walkFiles(t, repo.Root) {
		for _, f := range forbidden {
			if strings.Contains(string(data), f) {
				t.Errorf("file %s leaked forbidden value %q", path, f)
			}
		}
		if strings.Contains(path, ".specstory") || strings.Contains(path, "debug") {
			t.Errorf("capture wrote unexpected side file %s", path)
		}
	}
	wmPath := WatermarkPath(common)
	wmBytes, err := os.ReadFile(wmPath)
	if err != nil {
		t.Fatalf("watermark not written: %v", err)
	}
	for _, f := range forbidden {
		if strings.Contains(string(wmBytes), f) {
			t.Errorf("watermark leaked forbidden value %q", f)
		}
	}
	var wm Watermark
	if err := json.Unmarshal(wmBytes, &wm); err != nil {
		t.Fatalf("watermark JSON: %v", err)
	}
	st, ok := wm.Conversations[conversationKey(SourceOpenCode, sessionID)]
	var savedCursor openCodeCursor
	if !ok || json.Unmarshal(st.Cursor, &savedCursor) != nil || st.LastEntryID != "msg_u2" || st.LastSequence != 2 || savedCursor.LastRowSeq != 18 {
		t.Errorf("watermark state = %+v (ok=%v cursor=%+v)", st, ok, savedCursor)
	}
	if _, ok := wm.Providers[SourceOpenCode]; !ok {
		t.Errorf("watermark missing OpenCode provider identity state")
	}
	if _, ok := wm.Conversations[conversationKey(SourceOpenCode, "ses_child_orchestrator")]; ok {
		t.Errorf("orchestrator child session should not be watermarked/captured")
	}

	// No new prompts: pending spool untouched, watermark unchanged, no rescans.
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	wmBefore := append([]byte(nil), wmBytes...)
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if res2.CapturedEntries != 0 || res2.PendingWritten || res2.WatermarkUpdated {
		t.Errorf("unchanged second sync result = %+v", res2)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Errorf("no-new-prompts commit touched pending spool: err=%v", err)
	}
	wmAfter, _ := os.ReadFile(wmPath)
	if string(wmAfter) != string(wmBefore) {
		t.Errorf("no-new-prompts commit rewrote watermark")
	}
	if len(res2.Providers) == 0 || res2.Providers[0].ScannedCount != 0 || !res2.Providers[0].CachedSkip {
		t.Errorf("unchanged OpenCode database/session should skip SQLite reopen and message scan: %+v", res2.Providers)
	}

	// Append a third prompt: only new appended data is read/captured (no rescan of history).
	db = openFixtureDBForAppend(t, dbPath)
	insertFixtureMessage(t, db, sessionID, "msg_u3", "user", 19, 1798410006000,
		fixtureUserData("Third incremental prompt with key "+syntheticKeySecret, false))
	insertFixtureMessage(t, db, sessionID, "msg_a4", "assistant", 20, 1798410006500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410006500))
	insertFixtureMessage(t, db, sessionID, "msg_idle3", "idle", 21, 1798410006700, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("third Sync: %v", err)
	}
	if res3.CapturedEntries != 1 || res3.PendingEntries != 1 {
		t.Fatalf("incremental sync = %+v", res3)
	}
	entries3 := readPendingEntries(t, pending)
	if len(entries3) != 1 || entries3[0].EntryID != "msg_u3" || entries3[0].Sequence != 3 {
		t.Errorf("incremental pending entries = %+v", entries3)
	}
	if strings.Contains(entries3[0].Prompt, syntheticKeySecret) || !strings.Contains(entries3[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("incremental prompt not redacted: %q", entries3[0].Prompt)
	}
	for _, f := range []string{syntheticKeySecret, syntheticGHToken, syntheticReasonSecret} {
		assertFileLacks(t, pending, f)
		assertFileLacks(t, wmPath, f)
	}
}

func openFixtureDBForAppend(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("reopen fixture sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	return db
}

func TestOpenCodeIncompleteTurnWaitsForNextCommit(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	sessionID := "ses_midturn"
	insertFixtureSession(t, db, fixtureSession{id: sessionID, dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, sessionID, "msg_u1", "user", 1, 1798410001000, fixtureUserData("Mid-turn prompt", false))
	insertFixtureMessage(t, db, sessionID, "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "tool-calls", 1798410001500))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync mid-turn: %v", err)
	}
	if res.CapturedEntries != 0 || res.PendingWritten {
		t.Errorf("mid-turn prompt should wait: %+v", res)
	}
	// Complete the turn with a stop assistant row + idle; next sync captures it.
	db = openFixtureDBForAppend(t, dbPath)
	insertFixtureMessage(t, db, sessionID, "msg_a2", "assistant", 3, 1798410002000,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410002000))
	insertFixtureMessage(t, db, sessionID, "msg_idle", "idle", 4, 1798410002200, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync completed turn: %v", err)
	}
	if res2.CapturedEntries != 1 || res2.PendingEntries != 1 {
		t.Errorf("completed turn sync = %+v", res2)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].Prompt != "Mid-turn prompt" || entries[0].EntryID != "msg_u1" {
		t.Errorf("entries = %+v", entries)
	}
}

func TestSyncWatermarkNotAdvancedWhenPendingWriteFails(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	insertFixtureSession(t, db, fixtureSession{id: "ses_fail", dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, "ses_fail", "msg_u1", "user", 1, 1798410001000, fixtureUserData("Write failure prompt", false))
	insertFixtureMessage(t, db, "ses_fail", "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410001500))
	insertFixtureMessage(t, db, "ses_fail", "msg_idle", "idle", 3, 1798410001600, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})

	// Inject a failure immediately before the durable pending write.
	opts.onBeforePendingWrite = func() error { return errors.New("injected pending write failure") }
	_, err := Sync(context.Background(), opts)
	if err == nil {
		t.Fatalf("Sync succeeded despite pending write failure")
	}
	if _, statErr := os.Stat(WatermarkPath(common)); !os.IsNotExist(statErr) {
		t.Errorf("watermark advanced despite failed pending write: err=%v", statErr)
	}
	// Error text must not contain raw prompt text.
	if strings.Contains(err.Error(), "Write failure prompt") {
		t.Errorf("capture error leaked prompt text: %v", err)
	}
}

func TestSyncMergesExistingPendingWithoutLossOrDuplicates(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	insertFixtureSession(t, db, fixtureSession{id: "ses_merge", dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, "ses_merge", "msg_u1", "user", 1, 1798410001000, fixtureUserData("New merged prompt with "+syntheticKeySecret, false))
	insertFixtureMessage(t, db, "ses_merge", "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410001500))
	insertFixtureMessage(t, db, "ses_merge", "msg_idle", "idle", 3, 1798410001600, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	emptyOverride := emptyCopilotUserDataDir(t)
	setTestProviderLocations(&opts, dbPath, []string{emptyOverride})

	existing := logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       "existing-1",
		Conversation:  logschema.Conversation{Source: "copilot", ID: "session-existing"},
		Sequence:      1,
		Timestamp:     "2026-12-27T10:00:00.000Z",
		Prompt:        "Existing pending prompt [REDACTED:api-key]",
		Model:         logschema.Model{Name: "GPT-5 mini", RawID: "copilot/gpt-5-mini"},
		PromptOrigin:  "human",
	}
	existing2 := logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       "existing-2",
		Conversation:  logschema.Conversation{Source: "copilot", ID: "session-existing"},
		Sequence:      2,
		Timestamp:     "2026-12-27T10:01:00.000Z",
		Prompt:        "Second existing pending prompt [REDACTED:token]",
		Model:         logschema.Model{Name: "GPT-5 mini", RawID: "copilot/gpt-5-mini"},
		PromptOrigin:  "human",
	}
	body, err := logschema.EncodeContainer([]logschema.Entry{existing, existing2})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, body, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("merge Sync: %v", err)
	}
	if !res.PendingWritten || !res.WatermarkUpdated || res.PendingExisting != 2 || res.PendingEntries != 3 || res.CapturedEntries != 1 {
		t.Errorf("merge result = %+v", res)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 3 {
		t.Fatalf("merged pending entries = %d, want 3", len(entries))
	}
	if entries[0].EntryID != "existing-1" || entries[0].Prompt != existing.Prompt {
		t.Errorf("existing pending entry not preserved first: %+v", entries[0])
	}
	if entries[1].EntryID != "existing-2" || entries[1].Prompt != existing2.Prompt {
		t.Errorf("second existing pending entry not preserved: %+v", entries[1])
	}
	if entries[2].EntryID != "msg_u1" || !strings.Contains(entries[2].Prompt, "[REDACTED:api-key]") || strings.Contains(entries[2].Prompt, syntheticKeySecret) {
		t.Errorf("new captured entry missing/not redacted: %+v", entries[2])
	}
}

func TestSyncPreservesExistingPendingAndRefusesInvalidSpool(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	insertFixtureSession(t, db, fixtureSession{id: "ses_existing", dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, "ses_existing", "msg_u1", "user", 1, 1798410001000, fixtureUserData("Existing pending prompt", false))
	insertFixtureMessage(t, db, "ses_existing", "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410001500))
	insertFixtureMessage(t, db, "ses_existing", "msg_idle", "idle", 3, 1798410001600, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})

	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, []byte("{not-valid-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(pending)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("invalid existing spool should be warn-only, got err: %v", err)
	}
	if !res.PendingParseError || res.PendingWritten || res.WatermarkUpdated {
		t.Errorf("invalid spool result = %+v", res)
	}
	if len(res.Warnings) == 0 || !strings.Contains(strings.Join(res.Warnings, "\n"), "pending spool") {
		t.Errorf("missing invalid spool warning: %v", res.Warnings)
	}
	after, _ := os.ReadFile(pending)
	if string(before) != string(after) {
		t.Errorf("invalid existing spool was overwritten")
	}
	if _, statErr := os.Stat(WatermarkPath(common)); !os.IsNotExist(statErr) {
		t.Errorf("watermark advanced despite invalid spool")
	}
}
