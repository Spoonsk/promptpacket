package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func claudeCodeE2ERecords(t *testing.T, dir, sessionID string, ts time.Time, secret string) []map[string]any {
	t.Helper()
	tsStr := ts.UTC().Format("2006-01-02T15:04:05.000Z")
	tsAssistant := ts.Add(time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	return []map[string]any{
		{
			"type": "user", "uuid": "claude-e2e-u1", "sessionId": sessionID,
			"timestamp": tsStr, "cwd": dir, "isSidechain": false,
			"message": map[string]any{"role": "user", "content": "Claude Code E2E hook prompt API_KEY=" + secret},
		},
		{
			"type": "assistant", "uuid": "claude-e2e-a1", "sessionId": sessionID,
			"timestamp": tsAssistant, "cwd": dir, "isSidechain": false,
			"message": map[string]any{
				"role": "assistant", "model": "claude-sonnet-4-5-20250929", "id": "msg_e2e_claude",
				"content": []any{
					map[string]any{"type": "thinking", "thinking": "Claude Code E2E reasoning tail marker", "signature": "sig"},
					map[string]any{"type": "tool_use", "id": "toolu_e2e_claude", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(dir, "src", "claude.go")}},
				},
			},
		},
		{
			"type": "user", "uuid": "claude-e2e-tr1", "sessionId": sessionID,
			"timestamp": tsAssistant, "cwd": dir, "isSidechain": false,
			"message": map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "toolu_e2e_claude", "content": "edited"},
			}},
		},
	}
}

func writeClaudeCodeE2EFile(t *testing.T, configDir, projectName, sessionID string, records []map[string]any) string {
	t.Helper()
	dir := filepath.Join(configDir, "projects", projectName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sessionID+".jsonl")
	var b strings.Builder
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestE2ECaptureClaudeCodeHookAttachesRedactedNoteExtractReviewDoctor(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	configDir := t.TempDir()
	sessionID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const secret = "sk-CLAUDECLIe2efakekey000000000000000000"
	path := writeClaudeCodeE2EFile(t, configDir, "claude-project", sessionID, claudeCodeE2ERecords(t, r.dir, sessionID, time.Now().UTC().Add(-2*time.Minute), secret))
	r.git("config", "--local", "--add", "promptpacket.claudecodeUserDataDir", configDir)

	sha, res := r.commitWithEnv(nil, "Capture from Claude Code hook fixture", map[string]string{"src/claude.go": "package src\n"})
	if res.code != 0 {
		t.Fatalf("commit failed (%d): %s", res.code, res.stderr)
	}
	if strings.Contains(res.stderr, secret) || strings.Contains(res.stderr, "Claude Code E2E hook prompt") {
		t.Errorf("commit stderr leaked prompt/secret:\n%s", res.stderr)
	}
	entries := storedNoteEntries(t, r, sha)
	if len(entries) != 1 {
		t.Fatalf("note entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Conversation.Source != "claudecode" || e.Conversation.ID != sessionID || e.EntryID != "claude-e2e-u1" {
		t.Errorf("entry identity = %+v", e)
	}
	if strings.Contains(e.Prompt, secret) || !strings.Contains(e.Prompt, "[REDACTED:api-key]") {
		t.Errorf("prompt not capture-time redacted: %q", e.Prompt)
	}
	if e.Model.RawID != "claude-sonnet-4-5-20250929" || e.Model.Name != "Claude Sonnet 4.5" {
		t.Errorf("model = %+v", e.Model)
	}
	if len(e.FilesChanged) != 1 || e.FilesChanged[0] != "src/claude.go" {
		t.Errorf("filesChanged = %v, want [src/claude.go]", e.FilesChanged)
	}
	if e.ReasoningTail != "Claude Code E2E reasoning tail marker" {
		t.Errorf("reasoningTail = %q", e.ReasoningTail)
	}
	if e.PromptOrigin != "human" {
		t.Errorf("promptOrigin = %q, want human", e.PromptOrigin)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("session file disappeared: %v", err)
	}
	// No raw prompt/secret may exist in notes, trailers, hook files or the
	// per-clone watermark/pending directory.
	for _, dir := range []string{r.gitDir(), filepath.Join(r.dir, ".git")} {
		_ = filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if data, rerr := os.ReadFile(p); rerr == nil {
				if strings.Contains(string(data), secret) || strings.Contains(string(data), "Claude Code E2E hook prompt") {
					t.Errorf("file %s leaked raw prompt/secret", p)
				}
			}
			return nil
		})
	}
	extractRes := r.cli("extract", "HEAD")
	if extractRes.code != 0 {
		t.Fatalf("extract HEAD failed: %s", extractRes.stderr)
	}
	if !strings.Contains(extractRes.stdout, "[REDACTED:api-key]") || strings.Contains(extractRes.stdout, secret) {
		t.Errorf("extract output not redacted:\n%s", extractRes.stdout)
	}
	reviewRes := r.cli("review-table", "HEAD", "--criteria", "Synthetic Claude Code criterion")
	if reviewRes.code != 0 {
		t.Fatalf("review-table failed: %s", reviewRes.stderr)
	}
	if !strings.Contains(reviewRes.stdout, "Claude Sonnet 4.5") || strings.Contains(reviewRes.stdout, secret) {
		t.Errorf("review-table output wrong:\n%s", reviewRes.stdout)
	}
	doc := r.cli("doctor")
	if doc.code != 0 {
		t.Fatalf("doctor healthy Claude Code path = code %d\nstdout:\n%s\nstderr:%s", doc.code, doc.stdout, doc.stderr)
	}
	for _, want := range []string{"Prompt capture:", "Claude Code projects:", "present; 1 session file(s) visible", "Prompt capture is healthy"} {
		if !strings.Contains(doc.stdout, want) {
			t.Errorf("doctor output missing %q:\n%s", want, doc.stdout)
		}
	}
	if strings.Contains(doc.stdout, secret) || strings.Contains(doc.stdout, "Claude Code E2E hook prompt") || strings.Contains(doc.stdout, "Claude Code E2E reasoning tail marker") {
		t.Errorf("doctor output leaked prompt/reasoning content:\n%s", doc.stdout)
	}
	docJSON := r.cli("doctor", "--json")
	if docJSON.code != 0 {
		t.Fatalf("doctor --json = %d\n%s\n%s", docJSON.code, docJSON.stdout, docJSON.stderr)
	}
	if strings.Contains(docJSON.stdout, secret) || strings.Contains(docJSON.stdout, "Claude Code E2E hook prompt") {
		t.Errorf("doctor --json leaked prompt content:\n%s", docJSON.stdout)
	}
}
