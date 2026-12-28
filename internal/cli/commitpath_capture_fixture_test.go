package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/capture"
)

// commitPathCaptureFixture wires real OpenCode SQLite and Copilot workspace
// storage fixtures into the commit-path benchmark/harness so capture discovery
// is configured explicitly (never ambient host paths). The large fixture
// pre-seeds a capture watermark for its long-lived synthetic history and then
// appends one new prompt per provider, so the warmup commit exercises the real
// incremental capture path rather than rescanning six thousand history entries.
type commitPathCaptureFixture struct {
	dbPath             string
	copilotUserDataDir string
	sessionUnits       int // OpenCode sessions + Copilot session files
	entries            int // initial + appended synthetic prompt entries
	expectedCaptureIDs []string
}

const (
	commitPathSmallOpenCodeEntries   = 2
	commitPathSmallCopilotEntries    = 2
	commitPathLargeOpenCodeSessions  = 150
	commitPathLargeCopilotFiles      = 150
	commitPathLargeEntriesPerSession = 20
)

func commitPathFixturePrompt(format string, args ...any) string {
	return fmt.Sprintf(format, args...) + " synthetic commit-path fixture prompt with [REDACTED:api-key] and no real data"
}

func commitPathTimestampMS(ordinarySecond int64, offsetMS int64) int64 {
	return ordinarySecond*1000 + offsetMS
}

func commitPathPromptTimestamp(ordinarySecond int64, offsetMS int64) string {
	return time.UnixMilli(commitPathTimestampMS(ordinarySecond, offsetMS)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func writeCommitPathOpenCodeDB(tb testing.TB, dbPath, repoRoot string, sessionCount, entriesPerSession int, ordinarySecond int64) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		tb.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{
		`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT, version TEXT, model TEXT, time_created INTEGER, time_updated INTEGER)`,
		`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			tb.Fatal(err)
		}
	}
	sessDir := filepath.ToSlash(repoRoot)
	if runtime.GOOS == "windows" {
		sessDir = strings.ToLower(sessDir)
	}
	tx, err := db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	defer tx.Rollback()
	insert := func(id, sessionID, typ string, seq, ms int64, data any) {
		raw, merr := json.Marshal(data)
		if merr != nil {
			tb.Fatal(merr)
		}
		if _, err := tx.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
			id, sessionID, typ, seq, ms, ms, string(raw)); err != nil {
			tb.Fatal(err)
		}
	}
	for i := 0; i < sessionCount; i++ {
		sessionID := fmt.Sprintf("cp-oc-%04d", i)
		created := commitPathTimestampMS(ordinarySecond, 0)
		if _, err := tx.Exec(`INSERT INTO session_v2(id,parent_id,directory,title,version,model,time_created,time_updated) VALUES (?,?,?,?,?,?,?,?)`,
			sessionID, nil, sessDir, "", "2.4.3", `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`, created, created); err != nil {
			tb.Fatal(err)
		}
		for j := 0; j < entriesPerSession; j++ {
			baseSeq := int64(j * 2)
			ms := commitPathTimestampMS(ordinarySecond, int64(j*1000))
			userID := fmt.Sprintf("hist-oc-%04d-%02d", i, j)
			text := commitPathFixturePrompt("Synthetic OpenCode history prompt session=%d entry=%d", i, j)
			if sessionCount == 1 && entriesPerSession == commitPathSmallOpenCodeEntries {
				userID = fmt.Sprintf("cp-small-oc-%d", j+1)
				text = commitPathFixturePrompt("Synthetic small OpenCode prompt %d", j+1)
			}
			insert(userID, sessionID, "user", baseSeq+1, ms, map[string]any{
				"time": map[string]any{"created": ms},
				"text": text,
			})
			insert(userID+"-a", sessionID, "assistant", baseSeq+2, ms+10, map[string]any{
				"time":    map[string]any{"created": ms + 10, "completed": ms + 20},
				"agent":   "build",
				"model":   map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
				"finish":  "stop",
				"tokens":  map[string]any{"input": 10, "output": 5},
				"content": []any{},
			})
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
}

func appendCommitPathOpenCodePrompt(tb testing.TB, dbPath, sessionID, entryID string, seq int64, ms int64, text string) {
	tb.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		tb.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rawUser, _ := json.Marshal(map[string]any{"time": map[string]any{"created": ms}, "text": text})
	if _, err := db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
		entryID, sessionID, "user", seq, ms, ms, string(rawUser)); err != nil {
		tb.Fatal(err)
	}
	rawAssistant, _ := json.Marshal(map[string]any{
		"time": map[string]any{"created": ms + 10, "completed": ms + 20}, "agent": "build",
		"model":  map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
		"finish": "stop", "content": []any{},
	})
	if _, err := db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
		entryID+"-a", sessionID, "assistant", seq+1, ms+10, ms+10, string(rawAssistant)); err != nil {
		tb.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE session_v2 SET time_updated = ? WHERE id = ?`, ms+10, sessionID); err != nil {
		tb.Fatal(err)
	}
}

func commitPathCopilotRequest(id string, tsMs int64, text string) map[string]any {
	return map[string]any{
		"requestId": id,
		"timestamp": tsMs,
		"modelId":   "copilot/gpt-5-mini",
		"message":   map[string]any{"text": text},
		"response":  []any{},
		"result":    map[string]any{"metadata": map[string]any{}},
	}
}

func commitPathCopilotSnapshotLine(tb testing.TB, sessionID string, createdMs int64) string {
	tb.Helper()
	v := map[string]any{
		"version": 3, "sessionId": sessionID, "creationDate": createdMs, "lastMessageDate": createdMs,
		"initialLocation": "panel", "requests": []any{},
	}
	raw, err := json.Marshal(map[string]any{"kind": 0, "v": v})
	if err != nil {
		tb.Fatal(err)
	}
	return string(raw)
}

func commitPathCopilotAppendLine(tb testing.TB, requests []any) string {
	tb.Helper()
	raw, err := json.Marshal(map[string]any{"kind": 2, "k": []any{"requests"}, "v": requests})
	if err != nil {
		tb.Fatal(err)
	}
	return string(raw)
}

type commitPathWatermarkFileIdentity struct {
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	WALSize            int64  `json:"walSize,omitempty"`
	WALModTimeUnixNano int64  `json:"walModTimeUnixNano,omitempty"`
}

func writeCommitPathWatermark(tb testing.TB, commonGitDir string, wm capture.Watermark) {
	tb.Helper()
	path := capture.WatermarkPath(commonGitDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatal(err)
	}
	body, err := json.Marshal(wm)
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		tb.Fatal(err)
	}
}

func writeCommitPathSessionFixtures(tb testing.TB, workspace, repoRoot, commonGitDir string, large bool, ordinarySecond int64) *commitPathCaptureFixture {
	tb.Helper()
	f := &commitPathCaptureFixture{}
	dbPath := filepath.Join(workspace, "sessions", "opencode", "opencode.db")
	copilotUserDataDir := filepath.Join(workspace, "sessions", "copilot-userdata")
	copilotWS := filepath.Join(copilotUserDataDir, "User", "workspaceStorage", "commitpath-workspace")
	copilotChat := filepath.Join(copilotWS, "chatSessions")
	if err := os.MkdirAll(copilotChat, 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copilotWS, "workspace.json"), []byte(`{"folder":"`+cliFileURI(repoRoot)+`"}`), 0o644); err != nil {
		tb.Fatal(err)
	}
	f.dbPath = dbPath
	f.copilotUserDataDir = copilotUserDataDir
	stamp := time.Unix(ordinarySecond, 0).UTC().Format(time.RFC3339Nano)

	if !large {
		writeCommitPathOpenCodeDB(tb, dbPath, repoRoot, 1, commitPathSmallOpenCodeEntries, ordinarySecond)
		sessionID := "cp-copilot-small"
		requests := make([]any, 0, commitPathSmallCopilotEntries)
		ids := make([]string, 0, commitPathSmallCopilotEntries)
		for j := 0; j < commitPathSmallCopilotEntries; j++ {
			id := fmt.Sprintf("cp-small-copilot-%d", j+1)
			requests = append(requests, commitPathCopilotRequest(id, commitPathTimestampMS(ordinarySecond, int64(j*1000)), commitPathFixturePrompt("Synthetic small Copilot prompt %d", j+1)))
			ids = append(ids, id)
		}
		content := commitPathCopilotSnapshotLine(tb, sessionID, commitPathTimestampMS(ordinarySecond, 0)) + "\n" +
			commitPathCopilotAppendLine(tb, requests) + "\n"
		if err := os.WriteFile(filepath.Join(copilotChat, sessionID+".jsonl"), []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
		f.sessionUnits = 2
		f.entries = len(requests) + commitPathSmallOpenCodeEntries
		f.expectedCaptureIDs = append([]string{
			"cp-small-oc-1", "cp-small-oc-2",
		}, ids...)
		return f
	}

	// Large fixture: write long-lived history (150 OpenCode sessions + 150
	// Copilot files, 20 entries each), snapshot its capture watermark, then
	// append one new prompt per provider so warmup captures only new data.
	const openCodeSessions = commitPathLargeOpenCodeSessions
	const copilotFiles = commitPathLargeCopilotFiles
	const perSession = commitPathLargeEntriesPerSession
	writeCommitPathOpenCodeDB(tb, dbPath, repoRoot, openCodeSessions, perSession, ordinarySecond)

	type copilotInfo struct {
		sessionID string
		path      string
		size      int64
		modUnix   int64
	}
	copilotInfos := make([]copilotInfo, 0, copilotFiles)
	for i := 0; i < copilotFiles; i++ {
		sessionID := fmt.Sprintf("cp-copilot-%04d", i)
		requests := make([]any, 0, perSession)
		for j := 0; j < perSession; j++ {
			requests = append(requests, commitPathCopilotRequest(
				fmt.Sprintf("hist-copilot-%04d-%02d", i, j),
				commitPathTimestampMS(ordinarySecond, int64(int64(i*perSession+j)*10)),
				commitPathFixturePrompt("Synthetic Copilot history prompt file=%d entry=%d", i, j),
			))
		}
		path := filepath.Join(copilotChat, sessionID+".jsonl")
		content := commitPathCopilotSnapshotLine(tb, sessionID, commitPathTimestampMS(ordinarySecond, 0)) + "\n" +
			commitPathCopilotAppendLine(tb, requests) + "\n"
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			tb.Fatal(err)
		}
		copilotInfos = append(copilotInfos, copilotInfo{sessionID: sessionID, path: path, size: info.Size(), modUnix: info.ModTime().UnixNano()})
	}

	// Build the pre-existing per-clone watermark matching all history state.
	wm := capture.Watermark{
		SchemaVersion: capture.WatermarkSchemaVersion,
		UpdatedAt:     stamp,
		LastSyncAt:    stamp,
		Conversations: map[string]capture.ConversationState{},
		Providers:     map[string]json.RawMessage{},
	}
	for i := 0; i < openCodeSessions; i++ {
		sessionID := fmt.Sprintf("cp-oc-%04d", i)
		lastSeq := int64(perSession * 2)
		lastMS := commitPathTimestampMS(ordinarySecond, int64((perSession-1)*1000)+10)
		cursor, _ := json.Marshal(map[string]any{
			"lastRowSeq": lastSeq, "messageCount": lastSeq, "lastMessageUpdate": lastMS,
			"lastMessageSeq": lastSeq, "partCount": 0, "lastPartUpdate": 0,
		})
		wm.Conversations[capture.SourceOpenCode+"/"+sessionID] = capture.ConversationState{
			Source: capture.SourceOpenCode, ConversationID: sessionID,
			LastEntryID:   fmt.Sprintf("hist-oc-%04d-%02d", i, perSession-1),
			LastSequence:  perSession,
			LastTimestamp: commitPathPromptTimestamp(ordinarySecond, int64((perSession-1)*1000)),
			Cursor:        cursor, UpdatedAt: stamp,
		}
	}
	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		tb.Fatal(err)
	}
	dbIdentity, _ := json.Marshal(commitPathWatermarkFileIdentity{
		Path: filepath.Clean(dbPath), Size: dbInfo.Size(), ModTimeUnixNano: dbInfo.ModTime().UnixNano(),
	})
	wm.Providers[capture.SourceOpenCode] = dbIdentity
	for _, info := range copilotInfos {
		cursor, _ := json.Marshal(map[string]any{
			"filePath": info.path, "fileSize": info.size, "fileModTimeUnixNano": info.modUnix,
			"lastRequestId": fmt.Sprintf("hist-copilot-%s-%02d", strings.TrimPrefix(info.sessionID, "cp-copilot-"), perSession-1),
			"lastSequence":  perSession,
		})
		// Conversation key uses the copilot session id parsed from the file.
		wm.Conversations[capture.SourceCopilot+"/"+info.sessionID] = capture.ConversationState{
			Source: capture.SourceCopilot, ConversationID: info.sessionID,
			LastEntryID:   fmt.Sprintf("hist-copilot-%s-%02d", strings.TrimPrefix(info.sessionID, "cp-copilot-"), perSession-1),
			LastSequence:  perSession,
			LastTimestamp: commitPathPromptTimestamp(ordinarySecond, int64(int64((copilotFiles-1)*perSession+perSession-1)*10)),
			Cursor:        cursor, UpdatedAt: stamp,
		}
	}
	writeCommitPathWatermark(tb, commonGitDir, wm)

	// Append one new OpenCode prompt (seq 41/42) to the first session and one
	// new Copilot request to the first Copilot session file.
	newOpenCodeID := "cp-new-oc-0000"
	appendCommitPathOpenCodePrompt(tb, dbPath, "cp-oc-0000", newOpenCodeID, int64(perSession*2+1),
		commitPathTimestampMS(ordinarySecond, 60_000), commitPathFixturePrompt("Synthetic new OpenCode prompt after watermark"))
	newCopilotID := "cp-new-copilot-0000"
	requestLine := commitPathCopilotAppendLine(tb, []any{
		commitPathCopilotRequest(newCopilotID, commitPathTimestampMS(ordinarySecond, 60_000), commitPathFixturePrompt("Synthetic new Copilot prompt after watermark")),
	}) + "\n"
	fh, err := os.OpenFile(copilotInfos[0].path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		tb.Fatal(err)
	}
	if _, err := fh.WriteString(requestLine); err != nil {
		_ = fh.Close()
		tb.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		tb.Fatal(err)
	}
	f.sessionUnits = openCodeSessions + copilotFiles
	f.entries = openCodeSessions*perSession + copilotFiles*perSession + 2
	f.expectedCaptureIDs = []string{newOpenCodeID, newCopilotID}
	return f
}
