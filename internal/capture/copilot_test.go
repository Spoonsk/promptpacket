package capture

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

func testFileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) >= 2 && p[1] == ':' {
		p = "/" + strings.ToLower(p[:1]) + "%3A" + p[2:]
	}
	return "file://" + p
}

func writeCopilotWorkspace(t *testing.T, userDataDir, workspaceID, workspaceJSON string) string {
	t.Helper()
	wsDir := filepath.Join(userDataDir, "User", "workspaceStorage", workspaceID)
	chatDir := filepath.Join(wsDir, "chatSessions")
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "workspace.json"), []byte(workspaceJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	return chatDir
}

func copilotJSONLLine(t *testing.T, kind int, key []any, v any) string {
	t.Helper()
	entry := map[string]any{"kind": kind, "v": v}
	if key != nil {
		entry["k"] = key
	}
	b, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func copilotSnapshotLine(t *testing.T, sessionID string, createdMs int64) string {
	t.Helper()
	v := map[string]any{
		"version":           3,
		"sessionId":         sessionID,
		"creationDate":      createdMs,
		"lastMessageDate":   createdMs,
		"initialLocation":   "panel",
		"requests":          []any{},
		"requesterUsername": "tester",
		"responderUsername": "Copilot",
	}
	return copilotJSONLLine(t, 0, nil, v)
}

func copilotRequest(id string, tsMs int64, modelID, text string, responses []any, meta map[string]any) map[string]any {
	req := map[string]any{
		"requestId": id,
		"timestamp": tsMs,
		"message":   map[string]any{"text": text},
		"response":  responses,
		"result":    map[string]any{"metadata": meta},
	}
	if modelID != "" {
		req["modelId"] = modelID
	}
	return req
}

func TestCopilotSyncCapturesRedactsAndIsIncremental(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	opts.ReasoningTailLength = 40
	userDataDir := t.TempDir()
	chatDir := writeCopilotWorkspace(t, userDataDir, "ws-local", `{"folder":"`+testFileURI(repo.Root)+`"}`)
	sessionID := "copilot-session-fixture"
	filePath := filepath.Join(chatDir, sessionID+".jsonl")
	created := int64(1798420000000)
	pathA := filepath.Join(repo.Root, "src", "a.ts")
	pathB := filepath.Join(repo.Root, "src", "b.ts")
	outside := filepath.Join(t.TempDir(), "other.ts")
	if err := os.MkdirAll(filepath.Dir(pathA), 0o755); err != nil {
		t.Fatal(err)
	}

	req1 := copilotRequest("req-1", created+1000, "copilot/auto",
		"Fix the Copilot issue with API_KEY="+syntheticKeySecret+" and keep [REDACTED:api-key]",
		[]any{
			map[string]any{"kind": "autoModeResolution", "resolvedModel": "copilot/gpt-5-mini"},
			map[string]any{"kind": "progressMessage", "value": "working"},
		},
		map[string]any{
			"promptTokens": 123,
			"outputTokens": 45,
			"toolCallRounds": []any{
				map[string]any{
					"response":  "Visible narration reasoning with " + syntheticReasonSecret + " trailing narration tail",
					"toolCalls": []any{map[string]any{"id": "call-1", "name": "apply_patch", "arguments": "*** Begin Patch\n*** Update File: " + filepath.ToSlash(pathA) + "\n*** End Patch"}},
				},
			},
		})
	// Empty request in source order must be skipped but keep request positions.
	reqEmpty := copilotRequest("req-empty", created+1500, "copilot/gpt-5-mini", "   ", nil, map[string]any{})
	req2 := copilotRequest("req-2", created+2000, "copilot/auto",
		"Second Copilot prompt with token "+syntheticGHToken,
		[]any{
			map[string]any{"kind": "textEditGroup", "uri": map[string]any{"scheme": "file", "fsPath": filepath.ToSlash(pathB)}},
			map[string]any{"kind": "thinking"},
		},
		map[string]any{
			"toolCallRounds": []any{
				map[string]any{
					"response":  "Second thinking",
					"toolCalls": []any{map[string]any{"id": "call-2", "name": "read_file", "arguments": `{"filePath": "` + strings.ReplaceAll(filepath.ToSlash(filepath.Join(repo.Root, "README.md")), `\`, `\\`) + `"}`}},
				},
			},
		})
	// A request whose only path evidence is outside the repo still belongs to a
	// direct single-repo session, but filesChanged must stay repo-relative.
	req3 := copilotRequest("req-3", created+2500, "copilot/gpt-5-mini",
		"Third direct-session prompt",
		[]any{
			map[string]any{"kind": "textEditGroup", "uri": map[string]any{"scheme": "file", "fsPath": filepath.ToSlash(outside)}},
		},
		map[string]any{})
	content := strings.Join([]string{
		copilotSnapshotLine(t, sessionID, created),
		copilotJSONLLine(t, 2, []any{"requests"}, []any{req1, reqEmpty, req2, req3}),
	}, "\n") + "\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{userDataDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync copilot: %v (warnings %v)", err, res.Warnings)
	}
	if res.CapturedEntries != 3 || res.PendingEntries != 3 {
		t.Fatalf("result = %+v warnings=%v", res, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 3 {
		t.Fatalf("pending entries = %d", len(entries))
	}
	if entries[0].Conversation.Source != SourceCopilot || entries[0].Conversation.ID != sessionID {
		t.Errorf("conversation = %+v", entries[0].Conversation)
	}
	if entries[0].EntryID != "req-1" || entries[0].Sequence != 1 {
		t.Errorf("entry0 id/seq = %q/%d", entries[0].EntryID, entries[0].Sequence)
	}
	if entries[0].PromptOrigin != PromptOriginHuman || strings.Contains(entries[0].Prompt, syntheticKeySecret) || !strings.Contains(entries[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("entry0 prompt = %q origin=%q", entries[0].Prompt, entries[0].PromptOrigin)
	}
	if entries[0].Model.RawID != "copilot/gpt-5-mini" || entries[0].Model.Name != "GPT-5 mini" || entries[0].Model.Unresolved {
		t.Errorf("entry0 resolved model = %+v", entries[0].Model)
	}
	if entries[0].ReasoningTail == "" || len([]rune(entries[0].ReasoningTail)) != 40 || strings.Contains(entries[0].ReasoningTail, syntheticReasonSecret) || !strings.Contains(entries[0].ReasoningTail, "narration tail") {
		t.Errorf("entry0 reasoningTail = %q", entries[0].ReasoningTail)
	}
	if got := entries[0].FilesChanged; len(got) != 1 || got[0] != "src/a.ts" {
		t.Errorf("entry0 filesChanged = %v", got)
	}
	if entries[0].Usage == nil || entries[0].Usage.InputTokens == nil || *entries[0].Usage.InputTokens != 123 ||
		entries[0].Usage.OutputTokens == nil || *entries[0].Usage.OutputTokens != 45 || entries[0].Usage.CacheReadTokens != nil {
		t.Errorf("entry0 usage = %+v", entries[0].Usage)
	}

	// req-empty was skipped; req-2 keeps its source request position (3).
	if entries[1].EntryID != "req-2" || entries[1].Sequence != 3 {
		t.Errorf("entry1 id/seq = %q/%d, want req-2/3", entries[1].EntryID, entries[1].Sequence)
	}
	if entries[1].Model.RawID != "copilot/auto" || !entries[1].Model.Unresolved || entries[1].Model.Name != "copilot/auto" || entries[1].Model.Version != "" {
		t.Errorf("entry1 unresolved model = %+v", entries[1].Model)
	}
	if strings.Contains(entries[1].Prompt, syntheticGHToken) || !strings.Contains(entries[1].Prompt, "[REDACTED:") {
		t.Errorf("entry1 prompt = %q", entries[1].Prompt)
	}
	if got := entries[1].FilesChanged; len(got) != 1 || got[0] != "src/b.ts" {
		t.Errorf("entry1 filesChanged = %v", got)
	}
	if entries[1].ReasoningTail != "Second thinking" {
		t.Errorf("entry1 reasoningTail = %q, want narration thinking preserved", entries[1].ReasoningTail)
	}
	if entries[2].EntryID != "req-3" || entries[2].Sequence != 4 {
		t.Errorf("entry2 id/seq = %q/%d", entries[2].EntryID, entries[2].Sequence)
	}
	if len(entries[2].FilesChanged) != 0 {
		t.Errorf("entry2 outside-repo changed path should be dropped from filesChanged: %v", entries[2].FilesChanged)
	}
	if entries[0].Model.RawID == entries[1].Model.RawID {
		t.Errorf("expected two distinct models")
	}

	for path, data := range walkFiles(t, repo.Root) {
		for _, f := range []string{syntheticKeySecret, syntheticGHToken, syntheticReasonSecret} {
			if strings.Contains(string(data), f) {
				t.Errorf("file %s leaked %q", path, f)
			}
		}
	}

	// Remove pending to check unchanged file is not rescanned and no duplicate.
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	wmPath := WatermarkPath(common)
	wmBefore, _ := os.ReadFile(wmPath)
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if res2.CapturedEntries != 0 || res2.PendingWritten || res2.WatermarkUpdated {
		t.Errorf("unchanged second sync = %+v", res2)
	}
	if len(res2.Providers) < 2 || res2.Providers[1].ScannedCount != 0 {
		t.Errorf("unchanged session file was parsed again: %+v", res2.Providers)
	}
	wmAfter, _ := os.ReadFile(wmPath)
	if string(wmAfter) != string(wmBefore) {
		t.Errorf("unchanged second sync rewrote watermark")
	}

	// Append one new request to the JSONL stream: only the new request is captured.
	req4 := copilotRequest("req-4", created+3000, "copilot/gpt-5-mini", "Incremental Copilot prompt "+syntheticKeySecret, nil, map[string]any{})
	f, err := os.OpenFile(filePath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(copilotJSONLLine(t, 2, []any{"requests"}, []any{req4}) + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // ensure size/mtime differs on coarse filesystems
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("incremental Sync: %v", err)
	}
	if res3.CapturedEntries != 1 || res3.PendingEntries != 1 {
		t.Fatalf("incremental result = %+v warnings=%v", res3, res3.Warnings)
	}
	entries3 := readPendingEntries(t, pending)
	if len(entries3) != 1 || entries3[0].EntryID != "req-4" || entries3[0].Sequence != 5 {
		t.Errorf("incremental entries = %+v", entries3)
	}
	if strings.Contains(entries3[0].Prompt, syntheticKeySecret) || !strings.Contains(entries3[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("incremental prompt not redacted: %q", entries3[0].Prompt)
	}
}

func TestCopilotRemoteDevContainerTopologyAndMissingOverrideWarning(t *testing.T) {
	parent := t.TempDir()
	repoDir := filepath.Join(parent, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repo, common, pending := newCaptureRepoAt(t, repoDir)
	opts := testOptions(t, repo, common, pending)
	userDataDir := t.TempDir()
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{"copilotide:" + userDataDir})
	// A dev-container workspace URI whose container path (/workspaces/repo) does
	// not equal the host temp checkout but has the matching folder basename.
	chatDir := writeCopilotWorkspace(t, userDataDir, "ws-devcontainer", `{"folder":"vscode-remote://dev-container%2Bsynthetichex/workspaces/repo"}`)
	inRepoPath := filepath.Join(repoDir, "src", "in.ts")
	otherRepoPath := filepath.Join(parent, "sibling", "src", "other.ts")
	if err := os.MkdirAll(filepath.Dir(inRepoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(otherRepoPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sessionID := "remote-session"
	reqIn := copilotRequest("remote-in", 1798430001000, "copilot/gpt-5-mini", "Remote prompt touching this repo",
		[]any{map[string]any{"kind": "textEditGroup", "uri": map[string]any{"fsPath": filepath.ToSlash(inRepoPath)}}}, map[string]any{})
	reqOut := copilotRequest("remote-out", 1798430002000, "copilot/gpt-5-mini", "Remote prompt touching a sibling repo",
		[]any{map[string]any{"kind": "textEditGroup", "uri": map[string]any{"fsPath": filepath.ToSlash(otherRepoPath)}}}, map[string]any{})
	reqNoEvidence := copilotRequest("remote-none", 1798430003000, "copilot/gpt-5-mini", "Remote prompt with no path evidence", nil, map[string]any{})
	content := strings.Join([]string{
		copilotSnapshotLine(t, sessionID, 1798430000000),
		copilotJSONLLine(t, 2, []any{"requests"}, []any{reqIn, reqOut, reqNoEvidence}),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(chatDir, sessionID+".jsonl"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("remote Sync: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 1 || res.ExcludedCount != 2 {
		t.Fatalf("remote result = %+v warnings=%v", res, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].EntryID != "remote-in" {
		t.Errorf("remote entries = %+v", entries)
	}
	if len(entries) == 1 && (len(entries[0].FilesChanged) != 1 || entries[0].FilesChanged[0] != "src/in.ts") {
		t.Errorf("remote filesChanged = %v", entries[0].FilesChanged)
	}

	// Configured override that does not exist is a loud missing-log warning and
	// captures nothing (never silently passes).
	missingUserData := filepath.Join(t.TempDir(), "not-mounted")
	opts2 := opts
	opts2.ProviderLocations = map[string][]string{
		SourceOpenCode: opts.ProviderLocations[SourceOpenCode],
		SourceCopilot:  {missingUserData},
	}
	opts2.PendingPath = filepath.Join(t.TempDir(), "pending.json")
	res2, err := Sync(context.Background(), opts2)
	if err != nil {
		t.Fatalf("missing override Sync: %v", err)
	}
	if res2.CapturedEntries != 0 || res2.PendingWritten {
		t.Errorf("missing override result = %+v", res2)
	}
	joined := strings.Join(res2.Warnings, "\n")
	if !strings.Contains(joined, "missing log") || !strings.Contains(joined, CopilotUserDataDirConfigKey) {
		t.Errorf("missing override warning not loud/specific: %v", res2.Warnings)
	}

	// Remote environment with no visible storage and no override warns loudly as a
	// missing log rather than silently passing.
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Setenv("REMOTE_CONTAINERS", "1")
		emptyConfig := t.TempDir()
		if runtime.GOOS == "windows" {
			t.Setenv("APPDATA", emptyConfig)
		} else {
			t.Setenv("XDG_CONFIG_HOME", emptyConfig)
		}
		opts3 := opts
		opts3.ProviderLocations = map[string][]string{
			SourceOpenCode: opts.ProviderLocations[SourceOpenCode],
		}
		opts3.PendingPath = filepath.Join(t.TempDir(), "pending.json")
		res3, err := Sync(context.Background(), opts3)
		if err != nil {
			t.Fatalf("remote missing visibility Sync: %v", err)
		}
		joined3 := strings.Join(res3.Warnings, "\n")
		if !strings.Contains(joined3, "not visible") || !strings.Contains(joined3, "missing log") {
			t.Errorf("remote missing visibility warning absent: %v", res3.Warnings)
		}
	}
}

func TestCopilotCursorAheadResetWarnsAndReprocesses(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	userDataDir := t.TempDir()
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{userDataDir})
	chatDir := writeCopilotWorkspace(t, userDataDir, "ws-trunc", `{"folder":"`+testFileURI(repo.Root)+`"}`)
	sessionID := "trunc-session"
	filePath := filepath.Join(chatDir, sessionID+".jsonl")
	req1 := copilotRequest("t-1", 1798440001000, "copilot/gpt-5-mini", "First trunc prompt", nil, map[string]any{})
	req2 := copilotRequest("t-2", 1798440002000, "copilot/gpt-5-mini", "Second trunc prompt", nil, map[string]any{})
	snapshot := copilotSnapshotLine(t, sessionID, 1798440000000)
	content := snapshot + "\n" + copilotJSONLLine(t, 2, []any{"requests"}, []any{req1, req2}) + "\n"
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if res, err := Sync(context.Background(), opts); err != nil || res.CapturedEntries != 2 {
		t.Fatalf("initial trunc sync: res=%+v err=%v", res, err)
	}
	// Truncate/replace the file to fewer requests; the watermark cursor is now ahead.
	if err := os.Rename(filePath, filePath+".bak"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	shortContent := snapshot + "\n" + copilotJSONLLine(t, 2, []any{"requests"}, []any{req1}) + "\n"
	if err := os.WriteFile(filePath, []byte(shortContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("truncated sync: %v", err)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "fewer requests than the watermark cursor") || !strings.Contains(joined, "reprocessing") {
		t.Errorf("cursor-ahead reset warning absent: %v", res.Warnings)
	}
	if res.CapturedEntries != 1 {
		t.Errorf("truncated reprocess captured %d entries, want 1", res.CapturedEntries)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].EntryID != "t-1" {
		t.Errorf("reprocessed entries = %+v", entries)
	}
}

func newCaptureRepoAt(t *testing.T, dir string) (gitutil.Repo, string, string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	common := filepath.Join(dir, ".git")
	isolateClaudeTestDiscovery(t)
	return gitutil.Repo{Root: dir, GitDir: common}, common, filepath.Join(common, "promptpacket", "pending.json")
}
