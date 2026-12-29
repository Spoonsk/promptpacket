package capture

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

func initClaudeCaptureRepoAt(t *testing.T, dir string) (gitutil.Repo, string, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	common := filepath.Join(dir, ".git")
	pending := filepath.Join(common, "promptpacket", "pending.json")
	isolateClaudeTestDiscovery(t)
	return gitutil.Repo{Root: dir, GitDir: common}, common, pending
}

func emptyClaudeUserDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, claudeProjectsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func claudeTestOptions(t *testing.T, repo gitutil.Repo, common, pending, configDir string) Options {
	t.Helper()
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t)})
	opts.ProviderLocations[SourceClaudeCode] = []string{claudeCodeExplicitPrefix + configDir}
	return opts
}

func claudeSessionPath(configDir, projectDirName, sessionID string) string {
	return filepath.Join(configDir, claudeProjectsDirName, projectDirName, sessionID+".jsonl")
}

func writeClaudeJSONL(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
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
}

func appendClaudeJSONL(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if _, err := f.Write(append(line, '\n')); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func claudeUserRecord(sessionID, cwd, uuid, ts string, content any, extra map[string]any) map[string]any {
	rec := map[string]any{
		"type":        "user",
		"uuid":        uuid,
		"sessionId":   sessionID,
		"timestamp":   ts,
		"cwd":         cwd,
		"isSidechain": false,
		"message": map[string]any{
			"role":    "user",
			"content": content,
		},
	}
	for k, v := range extra {
		rec[k] = v
	}
	return rec
}

func claudeAssistantRecord(sessionID, cwd, uuid, ts, model, messageID string, content []any, usage map[string]any, extra map[string]any) map[string]any {
	msg := map[string]any{
		"role":    "assistant",
		"model":   model,
		"id":      messageID,
		"content": content,
	}
	if usage != nil {
		msg["usage"] = usage
	}
	rec := map[string]any{
		"type":        "assistant",
		"uuid":        uuid,
		"sessionId":   sessionID,
		"timestamp":   ts,
		"cwd":         cwd,
		"isSidechain": false,
		"message":     msg,
	}
	for k, v := range extra {
		rec[k] = v
	}
	return rec
}

func providerInfoBySource(resProviderInfos []ProviderInfo, source string) ProviderInfo {
	for _, info := range resProviderInfos {
		if info.Source == source {
			return info
		}
	}
	return ProviderInfo{}
}

func TestClaudeCodeCapturesHumanPromptsRedactsAndClassifies(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "11111111-1111-4111-8111-111111111111"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)

	const keySecret = "sk-CORPUSfakeCORPUSfake"
	const ghSecret = "ghp_CORPUSfakeCORPUSfakeCORPUSfake"
	ts1 := "2026-12-29T01:00:00.123Z"
	ts2 := "2026-12-29T01:05:00.000Z"

	records := []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "u1", ts1, "Fix the login bug with API_KEY="+keySecret, nil),
		{"type": "future-bookkeeping", "note": "ignored forward-compatible record"},
		{"type": "system", "subtype": "hook_event", "content": "ignored system record"},
		{"type": "summary", "summary": "ignored title summary"},
		claudeAssistantRecord(sessionID, repo.Root, "a1", "2026-12-29T01:00:01.000Z",
			"claude-sonnet-4-5-20250929", "msg_a",
			[]any{
				map[string]any{"type": "thinking", "thinking": strings.Repeat("p", 90) + " " + keySecret + " final reasoning tail marker", "signature": "sig"},
				map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "login.go")}},
				map[string]any{"type": "tool_use", "id": "toolu_2", "name": "Write", "input": map[string]any{"file_path": "src/new.go"}},
				map[string]any{"type": "tool_use", "id": "toolu_3", "name": "Read", "input": map[string]any{"file_path": "src/read_only.go"}},
				map[string]any{"type": "tool_use", "id": "toolu_4", "name": "Bash", "input": map[string]any{"command": "cat src/shellhint.go"}},
				map[string]any{"type": "text", "text": "assistant narration is never stored"},
			},
			map[string]any{"input_tokens": 100, "output_tokens": 20, "cache_creation_input_tokens": 5, "cache_read_input_tokens": 7},
			nil),
		claudeAssistantRecord(sessionID, repo.Root, "a2", "2026-12-29T01:00:02.000Z",
			"claude-opus-4-1-20250805", "msg_b",
			[]any{
				map[string]any{"type": "thinking", "thinking": strings.Repeat("p", 90) + " " + keySecret + " final reasoning tail marker", "signature": "sig"},
				map[string]any{"type": "tool_use", "id": "toolu_5", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "login.go")}},
			},
			map[string]any{"input_tokens": 10, "output_tokens": 2, "cache_creation_input_tokens": 1, "cache_read_input_tokens": 3},
			nil),
		claudeUserRecord(sessionID, repo.Root, "tr1", "2026-12-29T01:00:03.000Z",
			[]any{map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "file edited with secret " + keySecret}}, nil),
		claudeUserRecord(sessionID, repo.Root, "meta1", "2026-12-29T01:00:04.000Z", "<local-command-caveat>caveat</local-command-caveat>", map[string]any{"isMeta": true}),
		claudeUserRecord(sessionID, repo.Root, "compact1", "2026-12-29T01:00:05.000Z", "This session is being continued from a previous conversation", map[string]any{"isCompactSummary": true}),
		claudeUserRecord(sessionID, repo.Root, "side1", "2026-12-29T01:00:06.000Z", "Subagent task prompt", map[string]any{"isSidechain": true}),
		claudeUserRecord(sessionID, repo.Root, "shell1", "2026-12-29T01:00:07.000Z", "<bash-input>ls -la</bash-input>", nil),
		claudeUserRecord(sessionID, repo.Root, "shell2", "2026-12-29T01:00:08.000Z", "!echo hi", nil),
		claudeUserRecord(sessionID, repo.Root, "slash1", "2026-12-29T01:00:09.000Z", "<command-name>/model</command-name>", nil),
		claudeUserRecord(sessionID, repo.Root, "warm1", "2026-12-29T01:00:10.000Z", "Warmup message from harness", nil),
		claudeUserRecord(sessionID, repo.Root, "task1", "2026-12-29T01:00:11.000Z", "<task-notification>done</task-notification>", nil),
		claudeUserRecord(sessionID, repo.Root, "u2", ts2, "Second prompt with token "+ghSecret, nil),
		claudeAssistantRecord(sessionID, repo.Root, "a3", "2026-12-29T01:05:01.000Z",
			"claude-sonnet-4-5-20250929", "msg_c",
			[]any{
				map[string]any{"type": "redacted_thinking", "data": "opaque-ciphertext-never-stored"},
				map[string]any{"type": "text", "text": "Done."},
			},
			nil, nil),
		claudeUserRecord(sessionID, repo.Root, "u3", "2026-12-29T01:06:00Z", "<system-reminder>ctx</system-reminder> real question after reminder", nil),
		claudeAssistantRecord(sessionID, repo.Root, "a4", "2026-12-29T01:06:01Z",
			"claude-sonnet-4-5-20250929", "msg_d",
			[]any{map[string]any{"type": "text", "text": "Answer."}}, nil, nil),
	}
	writeClaudeJSONL(t, path, records)

	opts := claudeTestOptions(t, repo, common, pending, configDir)
	opts.ReasoningTailLength = 80
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync Claude Code: %v (warnings %v)", err, res.Warnings)
	}
	if res.CapturedEntries != 3 || res.PendingEntries != 3 {
		t.Fatalf("result = %+v warnings=%v", res, res.Warnings)
	}
	claudeWarn := func(warnings []string) string {
		var kept []string
		for _, w := range warnings {
			lower := strings.ToLower(w)
			if strings.HasPrefix(lower, "opencode") || strings.HasPrefix(lower, "copilotide") || strings.HasPrefix(lower, "copilot") {
				continue
			}
			kept = append(kept, w)
		}
		return strings.Join(kept, "\n")
	}
	if joined := claudeWarn(res.Warnings); joined != "" {
		t.Errorf("unexpected Claude Code capture warnings: %q", joined)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 3 {
		t.Fatalf("pending entries = %d: %+v", len(entries), entries)
	}
	byID := map[string]int{}
	for i, e := range entries {
		if e.Conversation.Source != SourceClaudeCode || e.Conversation.ID != sessionID {
			t.Errorf("entry conversation = %+v", e.Conversation)
		}
		if e.PromptOrigin != PromptOriginHuman || e.Branch != "" || e.BranchBasis != "" {
			t.Errorf("entry origin/branch = %q/%q/%q", e.PromptOrigin, e.Branch, e.BranchBasis)
		}
		byID[e.EntryID] = i
	}
	e1, ok1 := byID["u1"]
	e2, ok2 := byID["u2"]
	e3, ok3 := byID["u3"]
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("entry ids = %v", byID)
	}
	if entries[e1].Sequence != 1 || entries[e2].Sequence != 2 || entries[e3].Sequence != 3 {
		t.Errorf("sequences = %d/%d/%d", entries[e1].Sequence, entries[e2].Sequence, entries[e3].Sequence)
	}
	if entries[e1].Timestamp != "2026-12-29T01:00:00.123Z" || entries[e2].Timestamp != "2026-12-29T01:05:00.000Z" {
		t.Errorf("timestamps = %q/%q", entries[e1].Timestamp, entries[e2].Timestamp)
	}
	if strings.Contains(entries[e1].Prompt, keySecret) || !strings.Contains(entries[e1].Prompt, "[REDACTED:") {
		t.Errorf("u1 prompt not redacted: %q", entries[e1].Prompt)
	}
	if strings.Contains(entries[e2].Prompt, ghSecret) || !strings.Contains(entries[e2].Prompt, "[REDACTED:") {
		t.Errorf("u2 prompt not redacted: %q", entries[e2].Prompt)
	}
	if strings.Contains(entries[e3].Prompt, "<system-reminder>") || !strings.Contains(entries[e3].Prompt, "real question after reminder") {
		t.Errorf("u3 system reminder not stripped: %q", entries[e3].Prompt)
	}
	if entries[e1].Model.RawID != "claude-sonnet-4-5-20250929" || entries[e1].Model.Name != "Claude Sonnet 4.5" {
		t.Errorf("u1 model = %+v", entries[e1].Model)
	}
	if len(entries[e1].MessageModels) != 2 || entries[e1].MessageModels[0].RawID != "claude-sonnet-4-5-20250929" || entries[e1].MessageModels[1].RawID != "claude-opus-4-1-20250805" {
		t.Errorf("u1 messageModels = %+v", entries[e1].MessageModels)
	}
	tail := entries[e1].ReasoningTail
	if tail == "" || len([]rune(tail)) > 80 || strings.Contains(tail, keySecret) || !strings.Contains(tail, "[REDACTED:") || !strings.Contains(tail, "final reasoning tail marker") {
		t.Errorf("u1 reasoningTail = %q", tail)
	}
	if strings.Contains(entries[e1].ReasoningTail, "assistant narration") || strings.Contains(entries[e1].ReasoningTail, "opaque-ciphertext") {
		t.Errorf("u1 reasoningTail contaminated: %q", tail)
	}
	if entries[e2].ReasoningTail != "" {
		t.Errorf("u2 opaque thinking produced tail: %q", entries[e2].ReasoningTail)
	}
	files := entries[e1].FilesChanged
	if len(files) != 2 || files[0] != "src/login.go" || files[1] != "src/new.go" {
		t.Errorf("u1 filesChanged = %v, want [src/login.go src/new.go]", files)
	}
	for _, f := range files {
		if strings.Contains(f, "read_only") || strings.Contains(f, "shellhint") {
			t.Errorf("u1 filesChanged included read/shell hint: %v", files)
		}
	}
	if entries[e1].Usage == nil || entries[e1].Usage.InputTokens == nil || *entries[e1].Usage.InputTokens != 110 ||
		entries[e1].Usage.OutputTokens == nil || *entries[e1].Usage.OutputTokens != 22 ||
		entries[e1].Usage.CacheWriteTokens == nil || *entries[e1].Usage.CacheWriteTokens != 6 ||
		entries[e1].Usage.CacheReadTokens == nil || *entries[e1].Usage.CacheReadTokens != 10 {
		t.Errorf("u1 usage = %+v", entries[e1].Usage)
	}
	assertFileLacks(t, pending, keySecret, ghSecret, "opaque-ciphertext-never-stored")
	// No branch/branchBasis fields are provider-stamped (attach-time reflog
	// attribution resolves them, ambiguous cases stay explicit unknown).
	if entries[e1].Branch != "" || entries[e1].BranchBasis != "" {
		t.Errorf("provider stamped branch: %+v", entries[e1])
	}
}

func TestClaudeCodeMalformedStructureFailsLoudValueFree(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	goodID := "22222222-2222-4222-8222-222222222222"
	badID := "33333333-3333-4333-8333-333333333333"
	goodPath := claudeSessionPath(configDir, projectDir, goodID)
	badPath := claudeSessionPath(configDir, projectDir, badID)

	const sentinel = "SENTINEL-CLAUDE-MALFORMED-CONTENT"
	writeClaudeJSONL(t, goodPath, []map[string]any{
		claudeUserRecord(goodID, repo.Root, "g1", "2026-12-29T01:00:00Z", "Good prompt", nil),
		claudeAssistantRecord(goodID, repo.Root, "ga1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "gm1", []any{map[string]any{"type": "text", "text": "ok"}}, nil, nil),
		// Malformed timestamp prompt is skipped with count-only warning and does
		// not block other prompts in the same session.
		claudeUserRecord(goodID, repo.Root, "g2", "not-a-timestamp", "Prompt with "+sentinel, nil),
		claudeUserRecord(goodID, repo.Root, "g3", "2026-12-29T01:02:00Z", "Second good prompt", nil),
		claudeAssistantRecord(goodID, repo.Root, "ga2", "2026-12-29T01:02:01Z", "claude-sonnet-4-5", "gm2", []any{map[string]any{"type": "text", "text": "ok"}}, nil, nil),
	})
	// Malformed JSON line and malformed required message shape: session must
	// fail loud value-free and emit no prompts.
	badLines := strings.Join([]string{
		`{"type":"user","uuid":"b1","sessionId":"` + badID + `","timestamp":"2026-12-29T01:00:00Z","cwd":` + `"x","message":{`,
		`{"type":"user","uuid":"b2","sessionId":"` + badID + `","timestamp":"2026-12-29T01:00:01Z","cwd":"x","message":{"role":"user","content":123}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(badPath, []byte(badLines), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync malformed: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("captured = %d, want 2 good prompts; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 {
		t.Fatalf("entries = %+v", entries)
	}
	for _, e := range entries {
		if e.Conversation.ID != goodID {
			t.Errorf("unexpected conversation entry: %+v", e)
		}
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "claudecode: session "+badID+" has 2 malformed transcript record(s)") {
		t.Errorf("malformed structure warning missing session/count: %q", joined)
	}
	if !strings.Contains(joined, "malformed timestamp") || !strings.Contains(joined, "1 prompt record") {
		t.Errorf("malformed timestamp warning missing: %q", joined)
	}
	if strings.Contains(joined, sentinel) || strings.Contains(joined, "Good prompt") {
		t.Errorf("warnings leaked prompt text: %q", joined)
	}
	if strings.Contains(joined, "future-bookkeeping") {
		t.Errorf("unknown record type should be tolerated silently: %q", joined)
	}
}

func TestClaudeCodeIncrementalCursorsNoRescanDedupeAndReset(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "44444444-4444-4444-8444-444444444444"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "i1", "2026-12-29T01:00:00Z", "First incremental prompt", nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil || res.CapturedEntries != 1 {
		t.Fatalf("first sync captured=%d err=%v warnings=%v", res.CapturedEntries, err, res.Warnings)
	}
	info := providerInfoBySource(res.Providers, SourceClaudeCode)
	if !info.Present || info.ScannedCount != 1 || info.VisibleCount != 1 {
		t.Errorf("first provider info = %+v", info)
	}

	// Unchanged second sync: provider file-identity cache skips parsing entirely.
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-cached.json")
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("cached sync: %v warnings=%v", err, res2.Warnings)
	}
	info2 := providerInfoBySource(res2.Providers, SourceClaudeCode)
	if res2.CapturedEntries != 0 || !info2.CachedSkip || info2.ScannedCount != 0 {
		t.Errorf("cached sync result=%+v info=%+v warnings=%v", res2, info2, res2.Warnings)
	}

	// Append a duplicate of u1 plus a new prompt: resume dedupe emits only the
	// new prompt with the next stable sequence.
	appendClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "i1", "2026-12-29T01:00:00Z", "First incremental prompt", nil),
		claudeUserRecord(sessionID, repo.Root, "i2", "2026-12-29T01:01:00Z", "Second appended prompt", nil),
	})
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-appended.json")
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("append sync: %v warnings=%v", err, res3.Warnings)
	}
	if res3.CapturedEntries != 1 {
		t.Fatalf("append sync captured=%d, want 1; warnings=%v", res3.CapturedEntries, res3.Warnings)
	}
	appended := readPendingEntries(t, opts.PendingPath)
	if len(appended) != 1 || appended[0].EntryID != "i2" || appended[0].Sequence != 2 {
		t.Errorf("appended entries = %+v", appended)
	}

	// Truncation/rewrite to a shorter transcript resets the cursor safely with
	// a loud value-free warning and reprocesses (at-least-once).
	if err := os.WriteFile(path, []byte(`{"type":"user","uuid":"i1","sessionId":"`+sessionID+`","timestamp":"2026-12-29T01:00:00Z","cwd":`+mustJSON(t, repo.Root)+`,"message":{"role":"user","content":"First incremental prompt"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-truncated.json")
	res4, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("truncated sync: %v warnings=%v", err, res4.Warnings)
	}
	joined := strings.Join(res4.Warnings, "\n")
	if !strings.Contains(joined, "transcript shrank, rotated or was replaced") || !strings.Contains(joined, "reprocessing conversation safely") {
		t.Errorf("truncation warning missing: %q", joined)
	}
	if res4.CapturedEntries == 0 {
		t.Errorf("truncated sync should safely reprocess the remaining prompt (at-least-once)")
	}

	// Rotation to a new file path for the same session id also warns and
	// reprocesses safely.
	newPath := claudeSessionPath(configDir, projectDir, sessionID+"-rotated")
	writeClaudeJSONL(t, newPath, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "i3", "2026-12-29T01:03:00Z", "Rotated transcript prompt", nil),
	})
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-rotated.json")
	res5, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("rotation sync: %v warnings=%v", err, res5.Warnings)
	}
	if joined5 := strings.Join(res5.Warnings, "\n"); !strings.Contains(joined5, "transcript shrank, rotated or was replaced") {
		t.Errorf("rotation warning missing: %q", joined5)
	}
	if res5.CapturedEntries != 1 {
		t.Errorf("rotation sync captured=%d, want 1; warnings=%v", res5.CapturedEntries, res5.Warnings)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestClaudeCodeMultiRepoFileEvidenceAndUnknownBranch(t *testing.T) {
	parent := t.TempDir()
	repoA, commonA, pendingA := initClaudeCaptureRepoAt(t, filepath.Join(parent, "repoA"))
	if err := os.MkdirAll(filepath.Join(parent, "repoB", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "55555555-5555-4555-8555-555555555555"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(parent))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, parent, "m1", "2026-12-29T01:00:00Z", "Prompt only touching repo A", nil),
		claudeAssistantRecord(sessionID, parent, "ma1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "mm1", []any{
			map[string]any{"type": "tool_use", "id": "t1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repoA.Root, "src", "a.go")}},
		}, nil, nil),
		claudeUserRecord(sessionID, parent, "m2", "2026-12-29T01:01:00Z", "Prompt touching sibling repo B", nil),
		claudeAssistantRecord(sessionID, parent, "ma2", "2026-12-29T01:01:01Z", "claude-sonnet-4-5", "mm2", []any{
			map[string]any{"type": "tool_use", "id": "t2", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(parent, "repoB", "src", "b.go")}},
		}, nil, nil),
		claudeUserRecord(sessionID, parent, "m3", "2026-12-29T01:02:00Z", "Prompt with no file evidence", nil),
		claudeAssistantRecord(sessionID, parent, "ma3", "2026-12-29T01:02:01Z", "claude-sonnet-4-5", "mm3", []any{map[string]any{"type": "text", "text": "answer"}}, nil, nil),
	})
	opts := claudeTestOptions(t, repoA, commonA, pendingA, configDir)
	// claudeTestOptions created Copilot temp dir; replace repo root only.
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync multi-repo: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 1 {
		t.Fatalf("captured = %d, want 1 in-repo prompt; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pendingA)
	if len(entries) != 1 || entries[0].EntryID != "m1" {
		t.Fatalf("entries = %+v", entries)
	}
	if len(entries[0].FilesChanged) != 1 || entries[0].FilesChanged[0] != "src/a.go" {
		t.Errorf("filesChanged = %v, want [src/a.go]", entries[0].FilesChanged)
	}
	if strings.Contains(entries[0].Prompt, "repo B") || strings.Contains(entries[0].Prompt, "no file evidence") {
		t.Errorf("sibling/no-evidence prompt leaked: %q", entries[0].Prompt)
	}
}

func TestClaudeCodeConfigOverrideAndCLAUDEConfigDir(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "66666666-6666-4666-8666-666666666666"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	writeClaudeJSONL(t, claudeSessionPath(configDir, projectDir, sessionID), []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "o1", "2026-12-29T01:00:00Z", "Prompt via local config", nil),
	})

	// (a) local per-clone git config override, no explicit claudecode location.
	setConfig := exec.Command("git", "config", "--local", ClaudeUserDataDirConfigKey, configDir)
	setConfig.Dir = repo.Root
	if out, err := setConfig.CombinedOutput(); err != nil {
		t.Fatalf("git config local: %v\n%s", err, out)
	}
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t)})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync git-config override: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 1 {
		t.Fatalf("captured = %d, want 1; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	// (b) missing override warns loudly as missing log.
	missing := filepath.Join(t.TempDir(), "not-mounted-claude")
	setConfig = exec.Command("git", "config", "--local", ClaudeUserDataDirConfigKey, missing)
	setConfig.Dir = repo.Root
	if out, err := setConfig.CombinedOutput(); err != nil {
		t.Fatalf("git config local missing: %v\n%s", err, out)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-missing.json")
	opts.CommonGitDir = common
	resMissing, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync missing override: %v warnings=%v", err, resMissing.Warnings)
	}
	if resMissing.CapturedEntries != 0 {
		t.Errorf("missing override captured = %d, want 0", resMissing.CapturedEntries)
	}
	joined := strings.Join(resMissing.Warnings, "\n")
	if !strings.Contains(joined, ClaudeUserDataDirConfigKey) || !strings.Contains(joined, "missing or unreadable") || !strings.Contains(joined, "missing log for this source") {
		t.Errorf("missing override warning = %q", joined)
	}
	// (c) empty override warns naming the key.
	setConfig = exec.Command("git", "config", "--local", ClaudeUserDataDirConfigKey, "")
	setConfig.Dir = repo.Root
	if out, err := setConfig.CombinedOutput(); err != nil {
		t.Fatalf("git config local empty: %v\n%s", err, out)
	}
	resEmpty, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync empty override: %v", err)
	}
	if joined := strings.Join(resEmpty.Warnings, "\n"); !strings.Contains(joined, ClaudeUserDataDirConfigKey) || !strings.Contains(joined, "empty value") {
		t.Errorf("empty override warning = %q", joined)
	}
	// (d) CLAUDE_CONFIG_DIR harness-native env works without explicit override.
	setConfig = exec.Command("git", "config", "--local", "--unset", ClaudeUserDataDirConfigKey)
	setConfig.Dir = repo.Root
	if out, err := setConfig.CombinedOutput(); err != nil && !strings.Contains(string(out), "not found") {
		t.Fatalf("git config unset: %v\n%s", err, out)
	}
	if err := os.Remove(WatermarkPath(common)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-env.json")
	opts.Now = time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	resEnv, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync CLAUDE_CONFIG_DIR: %v warnings=%v", err, resEnv.Warnings)
	}
	if resEnv.CapturedEntries != 1 {
		t.Errorf("CLAUDE_CONFIG_DIR captured = %d, want 1; warnings=%v", resEnv.CapturedEntries, resEnv.Warnings)
	}
	// (e) Windows UNC configured override rejected before filesystem access.
	if runtime.GOOS == "windows" {
		setConfig = exec.Command("git", "config", "--local", ClaudeUserDataDirConfigKey, `\\server\share\.claude`)
		setConfig.Dir = repo.Root
		if out, err := setConfig.CombinedOutput(); err != nil {
			t.Fatalf("git config UNC: %v\n%s", err, out)
		}
		unc, uerr := Sync(context.Background(), opts)
		if uerr != nil {
			t.Fatalf("sync UNC override: %v", uerr)
		}
		if joined := strings.Join(unc.Warnings, "\n"); !strings.Contains(joined, "non-local UNC/device path") {
			t.Errorf("UNC override warning = %q", joined)
		}
	}
}

func TestClaudeCodeDoctorInspectReadOnlyValueFreeAndAhead(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "77777777-7777-4777-8777-777777777777"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	const sentinel = "SENTINEL-CLAUDE-PROMPT-DOCTOR"
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "d1", "2026-12-29T01:00:00Z", "Prompt "+sentinel, nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	now := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	opts.Now = now
	insp := InspectForDoctor(context.Background(), DoctorInspectOptions{
		Repo:              repo,
		CommonGitDir:      common,
		Now:               now,
		ProviderLocations: opts.ProviderLocations,
	})
	var claude ProviderInspection
	for _, p := range insp.Providers {
		if p.Source == SourceClaudeCode {
			claude = p
		}
	}
	if claude.Source == "" || !claude.Present || claude.Name != "Claude Code" {
		t.Fatalf("Claude Code doctor inspection = %+v", claude)
	}
	if claude.VisibleCount != 1 || claude.RecentCount != 1 {
		t.Errorf("doctor visible/recent = %d/%d, want 1/1", claude.VisibleCount, claude.RecentCount)
	}
	joined := strings.Join(append(append(append([]string{}, claude.Details...), claude.Warnings...), claude.Fixes...), "\n")
	if !strings.Contains(joined, "Claude Code projects:") || !strings.Contains(joined, "present; 1 session file(s) visible") {
		t.Errorf("doctor details = %q", joined)
	}
	if strings.Contains(joined, sentinel) || strings.Contains(joined, "Prompt SENTINEL") {
		t.Errorf("doctor output leaked prompt content: %q", joined)
	}
	// Doctor is read-only: the session file and watermark path remain untouched.
	if _, err := os.Stat(WatermarkPath(common)); !os.IsNotExist(err) {
		t.Errorf("doctor wrote a watermark (err=%v)", err)
	}
	infoBefore, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Ahead watermark checks: stale file stamp larger than current size, and
	// missing session file.
	cursorJSON, _ := json.Marshal(claudecodeCursor{
		Store: "claudecode",
		Files: []claudecodeFileStamp{{Path: path, Size: infoBefore.Size() + 100, ModTimeUnixNano: infoBefore.ModTime().UnixNano()}},
	})
	missingCursor, _ := json.Marshal(claudecodeCursor{
		Store: "claudecode",
		Files: []claudecodeFileStamp{{Path: filepath.Join(configDir, "gone.jsonl"), Size: 10, ModTimeUnixNano: 1}},
	})
	futureStamp := now.Add(-time.Minute).Format(time.RFC3339)
	wm := Watermark{
		SchemaVersion: WatermarkSchemaVersion,
		UpdatedAt:     futureStamp,
		LastSyncAt:    futureStamp,
		Conversations: map[string]ConversationState{
			SourceClaudeCode + "/" + sessionID: {
				Source: SourceClaudeCode, ConversationID: sessionID, Cursor: cursorJSON, UpdatedAt: futureStamp,
			},
			SourceClaudeCode + "/missing": {
				Source: SourceClaudeCode, ConversationID: "missing", Cursor: missingCursor, UpdatedAt: futureStamp,
			},
		},
	}
	if err := SaveWatermark(common, &wm); err != nil {
		t.Fatal(err)
	}
	insp2 := InspectForDoctor(context.Background(), DoctorInspectOptions{
		Repo:              repo,
		CommonGitDir:      common,
		Now:               now,
		ProviderLocations: opts.ProviderLocations,
	})
	if !insp2.WatermarkAhead {
		t.Errorf("ahead watermark not flagged: %+v", insp2)
	}
	ahead := strings.Join(insp2.AheadReasons, "\n")
	if !strings.Contains(ahead, "Claude Code session file whose size shrank") || !strings.Contains(ahead, "no longer exists") {
		t.Errorf("ahead reasons = %q", ahead)
	}
}

func TestClaudeCodeOversizedSessionFileSkipped(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	bigPath := claudeSessionPath(configDir, projectDir, "88888888-8888-4888-8888-888888888888")
	if err := os.MkdirAll(filepath.Dir(bigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	big, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(maxClaudeSessionFileBytes + 1); err != nil {
		_ = big.Close()
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync oversized: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 0 {
		t.Errorf("captured = %d, want 0; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "oversized session file") || !strings.Contains(joined, "missing log for that session") {
		t.Errorf("oversized warning missing: %q", joined)
	}
}

func TestClaudeCodeSymlinkSessionFileAndProjectDirSkipped(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	outside := t.TempDir()

	outsideFile := filepath.Join(outside, "outside.jsonl")
	if err := os.WriteFile(outsideFile, []byte(`{"type":"user","uuid":"sym","sessionId":"sym","timestamp":"2026-12-29T01:00:00Z","cwd":`+mustJSON(t, repo.Root)+`,"message":{"role":"user","content":"SYMLINK-FILE-ESCAPE"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symFile := claudeSessionPath(configDir, projectDir, "symlinked-session")
	if err := os.MkdirAll(filepath.Dir(symFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, symFile); err != nil {
		t.Skipf("symlinked session file fixture unavailable on this host: %v", err)
	}
	defer os.Remove(symFile)

	outsideProject := filepath.Join(outside, "outside-project")
	writeClaudeJSONL(t, filepath.Join(outsideProject, "symlinked-project-session.jsonl"), []map[string]any{
		claudeUserRecord("sym-project", repo.Root, "symp1", "2026-12-29T01:01:00Z", "SYMLINK-PROJECT-ESCAPE", nil),
	})
	linkProject := filepath.Join(configDir, claudeProjectsDirName, "symlinked-project-dir")
	if err := os.Symlink(outsideProject, linkProject); err != nil {
		t.Skipf("symlinked project directory fixture unavailable on this host: %v", err)
	}
	defer os.Remove(linkProject)

	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync symlinks: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 0 {
		t.Errorf("captured = %d, want 0; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "skipped symlinked Claude Code session entry") {
		t.Errorf("symlink warning missing: %q", joined)
	}
	for _, leaked := range []string{"SYMLINK-FILE-ESCAPE", "SYMLINK-PROJECT-ESCAPE"} {
		if strings.Contains(joined, leaked) {
			t.Errorf("warning leaked symlink prompt: %q", joined)
		}
	}
	if _, statErr := os.Stat(pending); !os.IsNotExist(statErr) {
		t.Errorf("symlinked prompts wrote pending spool: err=%v", statErr)
	}
}

func TestClaudeCodeLayoutEncodingAndNestedOrphanChecks(t *testing.T) {
	cases := map[string]string{
		"/Users/me/My Projects(1)/app": "-Users-me-My-Projects-1--app",
		`C:\Users\Admin\code\app`:      "C--Users-Admin-code-app",
		"/home/me/proj-1":              "-home-me-proj-1",
	}
	for in, want := range cases {
		if got := encodeClaudeProjectDirName(in); got != want {
			t.Errorf("encodeClaudeProjectDirName(%q) = %q, want %q", in, got, want)
		}
	}
	if claudeProjectsCandidate("/tmp/claude") != filepath.Join("/tmp/claude", "projects") {
		// filepath.Join on Windows may normalize separators; compare base name.
		if filepath.Base(claudeProjectsCandidate("/tmp/claude")) != "projects" {
			t.Errorf("config dir candidate not projects root: %q", claudeProjectsCandidate("/tmp/claude"))
		}
	}
	if got := claudeProjectsCandidate("/tmp/claude/projects"); filepath.Base(got) != "projects" || strings.Contains(filepath.Base(filepath.Dir(got)), "projects") {
		t.Errorf("projects dir candidate resolved strangely: %q", got)
	}
	if claudeSafeSessionLabel("a/b") != "(unnamed session)" || claudeSafeSessionLabel("safe-id-1") != "safe-id-1" {
		t.Errorf("safe session label behavior changed")
	}

	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	mainPath := claudeSessionPath(configDir, projectDir, sessionID)
	writeClaudeJSONL(t, mainPath, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "main1", "2026-12-29T01:00:00Z", "Main layout prompt", nil),
		claudeUserRecord(sessionID, repo.Root, "", "2026-12-29T01:00:30Z", "Fallback id prompt without uuid", nil),
	})
	// Nested subagent transcript, tool-results JSONL and orphaned/superseded
	// backups must not be read as main-session prompts.
	nested := filepath.Join(filepath.Dir(mainPath), sessionID, "subagents", "agent-1.jsonl")
	writeClaudeJSONL(t, nested, []map[string]any{
		claudeUserRecord("agent-1", repo.Root, "sub1", "2026-12-29T01:01:00Z", "NESTED-SUBAGENT-NOT-PROMPT", nil),
	})
	toolResults := filepath.Join(filepath.Dir(mainPath), sessionID, "tool-results", "not-a-session.jsonl")
	writeClaudeJSONL(t, toolResults, []map[string]any{
		claudeUserRecord("tr-file", repo.Root, "trfile", "2026-12-29T01:02:00Z", "TOOL-RESULT-FILE-NOT-PROMPT", nil),
	})
	orphaned := filepath.Join(filepath.Dir(mainPath), sessionID+".orphaned-20261229-001.jsonl")
	writeClaudeJSONL(t, orphaned, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "orph1", "2026-12-29T01:03:00Z", "ORPHANED-BACKUP-NOT-PROMPT", nil),
	})
	superseded := filepath.Join(filepath.Dir(mainPath), sessionID+".jsonl.superseded-20261229-001")
	if err := os.WriteFile(superseded, []byte(`{"type":"user","message":{"role":"user","content":"SUPERSEDED-NOT-PROMPT"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("layout Sync: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("layout captured = %d, want 2; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 || entries[0].EntryID != "main1" || entries[1].EntryID != sessionID+"#2" || entries[1].Sequence != 2 {
		t.Fatalf("layout entries = %+v", entries)
	}
	for _, e := range entries {
		if strings.Contains(e.Prompt, "NOT-PROMPT") {
			t.Errorf("non-main transcript leaked prompt: %q", e.Prompt)
		}
	}
}

func claudeClassifiedUserRecord(sessionID, cwd, uuid, ts string, content any, extra map[string]any) map[string]any {
	rec := map[string]any{
		"type":        "user",
		"uuid":        uuid,
		"sessionId":   sessionID,
		"timestamp":   ts,
		"cwd":         cwd,
		"isSidechain": false,
		"message":     map[string]any{"role": "user", "content": content},
	}
	for k, v := range extra {
		rec[k] = v
	}
	return rec
}

func TestClaudeCodeTimestampOrderingChronologicalMixedPrecisionAndOffsets(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	// pA is later in the file and raw-lexicographically later ("02:00..."),
	// but chronologically earlier (00:00Z via +02:00). The assistant following
	// pB at "...:00.500Z" is raw-lexicographically earlier than pB's "...:00Z"
	// ("." < "Z"); it must still sort after pB.
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "pB", "2026-12-29T01:00:00Z", "Prompt B", nil),
		claudeAssistantRecord(sessionID, repo.Root, "aB", "2026-12-29T01:00:00.500Z",
			"claude-sonnet-4-5-20250929", "msg_b",
			[]any{map[string]any{"type": "tool_use", "id": "tb", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "b.go")}}},
			nil, nil),
		claudeUserRecord(sessionID, repo.Root, "pA", "2026-12-29T02:00:00+02:00", "Prompt A", nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync timestamp ordering: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("captured = %d, want 2; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	byID := map[string]int{}
	for i, e := range entries {
		byID[e.EntryID] = i
	}
	pa, okA := byID["pA"]
	pb, okB := byID["pB"]
	if !okA || !okB {
		t.Fatalf("entry ids = %v", byID)
	}
	if entries[pa].Sequence != 1 || entries[pb].Sequence != 2 {
		t.Errorf("chronological sequences = pA %d / pB %d, want 1/2", entries[pa].Sequence, entries[pb].Sequence)
	}
	if entries[pa].Timestamp != "2026-12-29T00:00:00.000Z" || entries[pb].Timestamp != "2026-12-29T01:00:00.000Z" {
		t.Errorf("UTC timestamps = pA %q / pB %q", entries[pa].Timestamp, entries[pb].Timestamp)
	}
	if entries[pb].Model.RawID != "claude-sonnet-4-5-20250929" {
		t.Errorf("pB did not receive following assistant model: %+v", entries[pb].Model)
	}
	if len(entries[pb].FilesChanged) != 1 || entries[pb].FilesChanged[0] != "src/b.go" {
		t.Errorf("pB filesChanged = %v, want [src/b.go]", entries[pb].FilesChanged)
	}
}

func TestClaudeCodeRecordOrderingTotalWithMixedValidAndMalformedTimestamps(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.jsonl")
	mk := func(uuid, raw string, line int) claudeRecord {
		ts, ok := parseClaudeTimestamp(raw)
		return claudeRecord{UUID: uuid, Timestamp: raw, TimestampTime: ts, TimestampOK: ok, File: file, Line: line}
	}
	// Under a mixed valid/invalid fallback-to-file-or-line comparator these form
	// a cycle: pValid<bad (line 1<2), bad<p2Valid (line 2<3), p2Valid<pValid
	// (chronological 01:00<02:00). The rank-first total order breaks it:
	// parseable by time first, then unparseable by file/line.
	pValid := mk("p-late-valid", "2026-12-29T02:00:00Z", 1)
	bad := mk("bad", "not-a-timestamp", 2)
	p2Valid := mk("p-early-valid", "2026-12-29T01:00:00Z", 3)
	wantOrder := []string{"p-early-valid", "p-late-valid", "bad"}
	base := []claudeRecord{pValid, bad, p2Valid}
	perms := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, perm := range perms {
		input := []claudeRecord{base[perm[0]], base[perm[1]], base[perm[2]]}
		got := dedupeClaudeRecords(input)
		if len(got) != len(wantOrder) {
			t.Fatalf("permutation %v dedupe len = %d", perm, len(got))
		}
		for i := range wantOrder {
			if got[i].UUID != wantOrder[i] {
				t.Fatalf("permutation %v order = %v, want %v", perm, []string{got[0].UUID, got[1].UUID, got[2].UUID}, wantOrder)
			}
		}
		// Sorted order must satisfy the strict weak order pairwise: every
		// earlier item compares less than every later item and not the reverse.
		for i := 0; i < len(got); i++ {
			for j := i + 1; j < len(got); j++ {
				if !claudeRecordLess(got[i], got[j]) || claudeRecordLess(got[j], got[i]) {
					t.Errorf("permutation %v pair %d/%d violates total order: %+v vs %+v", perm, i, j, got[i], got[j])
				}
			}
		}
		for i := 0; i < len(got); i++ {
			for j := 0; j < len(got); j++ {
				for k := 0; k < len(got); k++ {
					if claudeRecordLess(got[i], got[j]) && claudeRecordLess(got[j], got[k]) && !claudeRecordLess(got[i], got[k]) {
						t.Errorf("comparator not transitive for %v/%v/%v", got[i].UUID, got[j].UUID, got[k].UUID)
					}
				}
			}
		}
	}
	// Unparseable records still fall back deterministically to file/line.
	badLater := mk("bad-later", "also-not-a-timestamp", 4)
	if !claudeRecordLess(bad, badLater) || claudeRecordLess(badLater, bad) {
		t.Errorf("unparseable timestamp file/line fallback not deterministic: bad=%+v badLater=%+v", bad, badLater)
	}
}

func TestClaudeCodeIncrementalMultiRootEvidenceParity(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	outside := t.TempDir()
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "m1", "2026-12-29T01:00:00Z", "Prompt one touches repo and sibling", nil),
		claudeAssistantRecord(sessionID, repo.Root, "ma1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "mm1", []any{
			map[string]any{"type": "tool_use", "id": "t1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "a.go")}},
			map[string]any{"type": "tool_use", "id": "t2", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(outside, "b.go")}},
		}, nil, nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res1, err := Sync(context.Background(), opts)
	if err != nil || res1.CapturedEntries != 1 {
		t.Fatalf("first sync captured=%d err=%v warnings=%v", res1.CapturedEntries, err, res1.Warnings)
	}
	appendClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "m2", "2026-12-29T01:01:00Z", "Prompt two has no tool evidence yet", nil),
		claudeAssistantRecord(sessionID, repo.Root, "ma2", "2026-12-29T01:01:01Z", "claude-sonnet-4-5", "mm2", []any{
			map[string]any{"type": "text", "text": "answer without paths"},
		}, nil, nil),
	})
	// Full scan/backfill parity: session-wide evidence from prompt one keeps
	// Direct=false, so prompt two without evidence is skipped.
	scanOpts := claudeTestOptions(t, repo, common, filepath.Join(t.TempDir(), "pending-scan.json"), configDir)
	scan, err := FullScan(context.Background(), scanOpts)
	if err != nil {
		t.Fatalf("FullScan parity: %v warnings=%v", err, scan.Result.Warnings)
	}
	if len(scan.Entries) != 1 || scan.Entries[0].EntryID != "m1" {
		t.Fatalf("FullScan entries = %+v, want only m1", scan.Entries)
	}
	// Incremental hook: prompt one is already captured/dropped from emitted
	// records; session-wide evidence from all parsed records must still keep
	// Direct=false so prompt two is skipped identically.
	incrementalPending := filepath.Join(t.TempDir(), "pending-incremental.json")
	opts.PendingPath = incrementalPending
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("incremental multi-root sync: %v warnings=%v", err, res2.Warnings)
	}
	if res2.CapturedEntries != 0 {
		t.Errorf("incremental captured = %d, want 0 (evidence from earlier prompt must keep multi-root targeting)", res2.CapturedEntries)
	}
	if _, statErr := os.Stat(incrementalPending); !os.IsNotExist(statErr) {
		t.Errorf("incremental multi-root sync wrote pending spool for skipped prompt: err=%v", statErr)
	}
}

func TestClaudeCodeAssistantOnlyAppendPersistsStateWithoutPendingWrite(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "s1", "2026-12-29T01:00:00Z", "Initial prompt", nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res1, err := Sync(context.Background(), opts)
	if err != nil || res1.CapturedEntries != 1 || !res1.WatermarkUpdated {
		t.Fatalf("initial sync = %+v err=%v warnings=%v", res1, err, res1.Warnings)
	}
	wmBefore, err := os.ReadFile(WatermarkPath(common))
	if err != nil {
		t.Fatal(err)
	}
	// Append only assistant/tool records: no new human prompt, but the file
	// identity and conversation cursor must still persist without touching the
	// pending spool.
	appendClaudeJSONL(t, path, []map[string]any{
		claudeAssistantRecord(sessionID, repo.Root, "sa1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "sm1", []any{
			map[string]any{"type": "thinking", "thinking": "assistant-only appended reasoning"},
			map[string]any{"type": "tool_use", "id": "st1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "late.go")}},
		}, nil, nil),
	})
	noWritePending := filepath.Join(t.TempDir(), "pending-assistant-only.json")
	opts.PendingPath = noWritePending
	// Dry-run must not persist provider state either.
	dry := opts
	dry.DryRun = true
	dryRes, err := Sync(context.Background(), dry)
	if err != nil {
		t.Fatalf("dry assistant-only sync: %v", err)
	}
	if dryRes.CapturedEntries != 0 || dryRes.WatermarkUpdated {
		t.Errorf("dry-run assistant-only sync = %+v", dryRes)
	}
	if wmAfterDry, _ := os.ReadFile(WatermarkPath(common)); string(wmAfterDry) != string(wmBefore) {
		t.Errorf("dry-run rewrote watermark on assistant-only append")
	}
	// Real run persists cursor/provider state with no pending write.
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("assistant-only sync: %v warnings=%v", err, res2.Warnings)
	}
	if res2.CapturedEntries != 0 || res2.PendingWritten || !res2.WatermarkUpdated {
		t.Errorf("assistant-only sync result = %+v, want 0 entries, no pending write, watermark updated", res2)
	}
	if _, statErr := os.Stat(noWritePending); !os.IsNotExist(statErr) {
		t.Errorf("assistant-only sync wrote pending spool: err=%v", statErr)
	}
	wmAfter, err := os.ReadFile(WatermarkPath(common))
	if err != nil {
		t.Fatal(err)
	}
	if string(wmAfter) == string(wmBefore) {
		t.Errorf("assistant-only append did not persist cursor/provider state")
	}
	wm, _, wmErr := LoadWatermark(common)
	if wmErr != nil {
		t.Fatalf("load watermark: %v", wmErr)
	}
	st := wm.Conversations[SourceClaudeCode+"/"+sessionID]
	var cursor claudecodeCursor
	if json.Unmarshal(st.Cursor, &cursor) != nil || len(cursor.Files) != 1 || cursor.Files[0].Size != fileSize(t, path) {
		t.Errorf("cursor not updated to appended file stamp: %+v", st)
	}
	if !strings.Contains(string(wm.Providers[SourceClaudeCode]), fmt.Sprintf("%d", fileSize(t, path))) {
		t.Errorf("provider state file identity not updated: %s", wm.Providers[SourceClaudeCode])
	}
	// Unchanged follow-up skips via state and leaves the watermark byte-identical.
	wmBefore2 := append([]byte(nil), wmAfter...)
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("unchanged sync after assistant-only append: %v warnings=%v", err, res3.Warnings)
	}
	if res3.CapturedEntries != 0 || res3.WatermarkUpdated {
		t.Errorf("unchanged sync after state persist = %+v", res3)
	}
	info := providerInfoBySource(res3.Providers, SourceClaudeCode)
	if !info.CachedSkip || info.ScannedCount != 0 {
		t.Errorf("unchanged sync should CachedSkip after persisted state: %+v", info)
	}
	if wmAfter2, _ := os.ReadFile(WatermarkPath(common)); string(wmAfter2) != string(wmBefore2) {
		t.Errorf("unchanged sync rewrote watermark after persisted state")
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestClaudeCodeNonHumanOriginClosesPendingPrompt(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "ffffffff-ffff-4fff-8fff-ffffffffffff"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	writeClaudeJSONL(t, path, []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "o1", "2026-12-29T01:00:00Z", "First prompt", nil),
		claudeAssistantRecord(sessionID, repo.Root, "oa1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "om1", []any{
			map[string]any{"type": "tool_use", "id": "ot1", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "a.go")}},
		}, map[string]any{"input_tokens": 5}, nil),
		claudeClassifiedUserRecord(sessionID, repo.Root, "oext1", "2026-12-29T01:00:02Z", "runtime note", map[string]any{"origin": map[string]any{"kind": "auto-continuation"}}),
		claudeAssistantRecord(sessionID, repo.Root, "oa2", "2026-12-29T01:00:03Z", "claude-opus-4-1", "om2", []any{
			map[string]any{"type": "tool_use", "id": "ot2", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "leaked.go")}},
		}, map[string]any{"input_tokens": 999}, nil),
		claudeUserRecord(sessionID, repo.Root, "o2", "2026-12-29T01:01:00Z", "Second prompt", nil),
		claudeAssistantRecord(sessionID, repo.Root, "oa3", "2026-12-29T01:01:01Z", "claude-sonnet-4-5", "om3", []any{
			map[string]any{"type": "tool_use", "id": "ot3", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "c.go")}},
		}, map[string]any{"input_tokens": 7}, nil),
		claudeClassifiedUserRecord(sessionID, repo.Root, "otext2", "2026-12-29T01:01:02Z", "task note", map[string]any{"turnOrigin": "task_notification"}),
		claudeAssistantRecord(sessionID, repo.Root, "oa4", "2026-12-29T01:01:03Z", "claude-opus-4-1", "om4", []any{
			map[string]any{"type": "tool_use", "id": "ot4", "name": "Edit", "input": map[string]any{"file_path": filepath.Join(repo.Root, "src", "leaked2.go")}},
		}, map[string]any{"input_tokens": 888}, nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync non-human origin: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("captured = %d, want 2; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	byID := map[string]int{}
	for i, e := range entries {
		byID[e.EntryID] = i
	}
	for id, wantFile := range map[string]string{"o1": "src/a.go", "o2": "src/c.go"} {
		idx, ok := byID[id]
		if !ok {
			t.Fatalf("missing entry %s; entries=%+v", id, entries)
		}
		e := entries[idx]
		if e.Model.RawID != "claude-sonnet-4-5" {
			t.Errorf("%s model = %+v, want claude-sonnet-4-5 (later assistant after non-human record must not attach)", id, e.Model)
		}
		if len(e.MessageModels) != 0 {
			t.Errorf("%s messageModels = %+v, want absent", id, e.MessageModels)
		}
		if len(e.FilesChanged) != 1 || e.FilesChanged[0] != wantFile {
			t.Errorf("%s filesChanged = %v, want [%s]", id, e.FilesChanged, wantFile)
		}
		if e.Usage == nil || e.Usage.InputTokens == nil || (*e.Usage.InputTokens != 5 && *e.Usage.InputTokens != 7) {
			t.Errorf("%s usage = %+v, want original assistant usage only", id, e.Usage)
		}
	}
	for _, e := range entries {
		for _, f := range e.FilesChanged {
			if strings.Contains(f, "leaked") {
				t.Errorf("post-boundary assistant evidence leaked into prompt: %v", e.FilesChanged)
			}
		}
		if e.Usage != nil && e.Usage.InputTokens != nil && (*e.Usage.InputTokens == 999 || *e.Usage.InputTokens == 888) {
			t.Errorf("post-boundary assistant usage leaked into prompt: %d", *e.Usage.InputTokens)
		}
	}
}

func TestClaudeCodeClassifierNearMissHumanPrompts(t *testing.T) {
	cases := []struct {
		text string
		skip bool
	}{
		{"Warmup the cache before running tests", false},
		{"Warmup", true},
		{"Warmup message from harness", true},
		{"Warmup prompt for setup", true},
		{"!important: please fix the login flow", false},
		{"! Urgent change needed", false},
		{"!hello there", false},
		{"!echo hi", true},
		{"!git status", true},
		{"!./scripts/test.sh", true},
		{"!FOO=bar command", true},
		{"!make test", true},
		{"<bash-input>ls</bash-input>", true},
	}
	for _, tc := range cases {
		_, _, skip := classifyClaudeUserText(tc.text)
		if skip != tc.skip {
			t.Errorf("classifyClaudeUserText(%q) skip=%v, want %v", tc.text, skip, tc.skip)
		}
	}
	// End-to-end near-miss prompts are captured as human prompts.
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "12121212-1212-4212-8212-121212121212"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	writeClaudeJSONL(t, claudeSessionPath(configDir, projectDir, sessionID), []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "n1", "2026-12-29T01:00:00Z", "Warmup the cache before running tests", nil),
		claudeUserRecord(sessionID, repo.Root, "n2", "2026-12-29T01:00:01Z", "!important: please fix the login flow", nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil || res.CapturedEntries != 2 {
		t.Fatalf("near-miss sync captured=%d err=%v warnings=%v", res.CapturedEntries, err, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	got := map[string]bool{}
	for _, e := range entries {
		got[e.EntryID] = true
	}
	if !got["n1"] || !got["n2"] {
		t.Errorf("near-miss human prompts not captured: %+v", entries)
	}
}

func TestClaudeCodeMalformedExcludedRecordsDoNotFailSession(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "13131313-1313-4313-8313-131313131313"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	path := claudeSessionPath(configDir, projectDir, sessionID)
	base := func(typ, uuid, ts string) map[string]any {
		return map[string]any{"type": typ, "uuid": uuid, "sessionId": sessionID, "timestamp": ts, "cwd": repo.Root}
	}
	records := []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "me1", "2026-12-29T01:00:00Z", "Valid prompt one", nil),
		claudeAssistantRecord(sessionID, repo.Root, "mea1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5", "mem1", []any{map[string]any{"type": "text", "text": "ok"}}, nil, nil),
		func() map[string]any {
			r := base("user", "mmeta", "2026-12-29T01:00:02Z")
			r["isMeta"] = true
			r["message"] = map[string]any{"role": "user", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("user", "mside", "2026-12-29T01:00:03Z")
			r["isSidechain"] = true
			r["message"] = map[string]any{"role": "user", "content": map[string]any{"bad": true}}
			return r
		}(),
		func() map[string]any {
			r := base("user", "mcompact", "2026-12-29T01:00:04Z")
			r["isCompactSummary"] = true
			r["message"] = map[string]any{"role": "user", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("user", "mapi", "2026-12-29T01:00:05Z")
			r["isApiErrorMessage"] = true
			return r
		}(),
		func() map[string]any {
			r := base("user", "morigin", "2026-12-29T01:00:06Z")
			r["origin"] = map[string]any{"kind": "task-notification"}
			r["message"] = map[string]any{"role": "user", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("user", "mturn", "2026-12-29T01:00:07Z")
			r["turnOrigin"] = "task_notification"
			r["message"] = map[string]any{"role": "user", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("assistant", "maside", "2026-12-29T01:00:08Z")
			r["isSidechain"] = true
			r["message"] = map[string]any{"role": "assistant", "model": "claude-opus", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("assistant", "mameta", "2026-12-29T01:00:09Z")
			r["isMeta"] = true
			return r
		}(),
		func() map[string]any {
			r := base("assistant", "maapi", "2026-12-29T01:00:10Z")
			r["isApiErrorMessage"] = true
			r["message"] = map[string]any{"role": "assistant", "content": 123}
			return r
		}(),
		func() map[string]any {
			r := base("assistant", "masynth", "2026-12-29T01:00:11Z")
			r["message"] = map[string]any{"role": "assistant", "model": "<synthetic>", "content": 123}
			return r
		}(),
		claudeUserRecord(sessionID, repo.Root, "me2", "2026-12-29T01:01:00Z", "Valid prompt two", nil),
		claudeAssistantRecord(sessionID, repo.Root, "mea2", "2026-12-29T01:01:01Z", "claude-sonnet-4-5", "mem2", []any{map[string]any{"type": "text", "text": "ok"}}, nil, nil),
	}
	writeClaudeJSONL(t, path, records)
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync malformed excluded records: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("captured = %d, want 2 valid prompts; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	if joined := strings.Join(res.Warnings, "\n"); strings.Contains(joined, "malformed") {
		t.Errorf("malformed excluded records failed loud: %q", joined)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 || entries[0].EntryID != "me1" || entries[1].EntryID != "me2" {
		t.Errorf("entries = %+v", entries)
	}
}

func TestClaudeSafeSessionLabelRunesAndCharset(t *testing.T) {
	uuid := "11111111-2222-4333-8444-555555555555"
	cases := []struct {
		in   string
		want string
	}{
		{uuid, uuid},
		{"safe-id_1.v2", "safe-id_1.v2"},
		{"a/b", "(unnamed session)"},
		{`a\b`, "(unnamed session)"},
		{"has space", "(unnamed session)"},
		{"colon:id", "(unnamed session)"},
		{"", "(unnamed session)"},
		{".", "(unnamed session)"},
		{"..", "(unnamed session)"},
		{strings.Repeat("é", 130), "(unnamed session)"},
		{"good\xffbad", "(unnamed session)"},
		{strings.Repeat("a", 130), strings.Repeat("a", 128)},
	}
	for _, tc := range cases {
		got := claudeSafeSessionLabel(tc.in)
		if got != tc.want {
			t.Errorf("claudeSafeSessionLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("claudeSafeSessionLabel(%q) produced invalid UTF-8", tc.in)
		}
	}
}

func TestClaudeCodeFullScanBackfillIntegration(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	configDir := emptyClaudeUserDataDir(t)
	sessionID := "99999999-9999-4999-8999-999999999999"
	projectDir := encodeClaudeProjectDirName(normalizeAbs(repo.Root))
	const secret = "sk-CORPUSfakeCORPUSfake"
	writeClaudeJSONL(t, claudeSessionPath(configDir, projectDir, sessionID), []map[string]any{
		claudeUserRecord(sessionID, repo.Root, "f1", "2026-12-29T01:00:00Z", "Backfill scan prompt API_KEY="+secret, nil),
		claudeAssistantRecord(sessionID, repo.Root, "fa1", "2026-12-29T01:00:01Z", "claude-sonnet-4-5-20250929", "fm1", []any{map[string]any{"type": "text", "text": "ok"}}, nil, nil),
	})
	opts := claudeTestOptions(t, repo, common, pending, configDir)
	scan, err := FullScan(context.Background(), opts)
	if err != nil {
		t.Fatalf("FullScan Claude Code: %v warnings=%v", err, scan.Result.Warnings)
	}
	if len(scan.Entries) != 1 || scan.Result.CapturedEntries != 1 {
		t.Fatalf("FullScan entries = %d result=%+v warnings=%v", len(scan.Entries), scan.Result, scan.Result.Warnings)
	}
	e := scan.Entries[0]
	if e.Conversation.Source != SourceClaudeCode || e.Conversation.ID != sessionID || e.EntryID != "f1" {
		t.Errorf("backfill entry identity = %+v", e)
	}
	if strings.Contains(e.Prompt, secret) || !strings.Contains(e.Prompt, "[REDACTED:") {
		t.Errorf("backfill entry not redacted: %q", e.Prompt)
	}
	if !scan.MaxEntryTimestamp().Equal(time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)) {
		t.Errorf("max timestamp = %v", scan.MaxEntryTimestamp())
	}
}
