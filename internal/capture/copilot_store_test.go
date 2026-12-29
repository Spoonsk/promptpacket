package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func openCopilotStoreFixture(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open fixture store: %v", err)
	}
	db.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE sessions (
			id TEXT PRIMARY KEY, cwd TEXT, repository TEXT, host_type TEXT,
			branch TEXT, summary TEXT, created_at TEXT, updated_at TEXT)`,
		`CREATE TABLE turns (
			id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, turn_index INTEGER,
			user_message TEXT, assistant_response TEXT, timestamp TEXT)`,
		`CREATE TABLE session_files (
			id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, file_path TEXT,
			tool_name TEXT, turn_index INTEGER, first_seen_at TEXT)`,
		`CREATE TABLE assistant_usage_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, turn_index INTEGER,
			model TEXT, reasoning_effort TEXT, created_at TEXT, event_id TEXT)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatalf("create fixture table: %v", err)
		}
	}
	return db
}

func insertCopilotStoreSession(t *testing.T, db *sql.DB, id, cwd, updated string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sessions (id, cwd, repository, host_type, branch, summary, created_at, updated_at)
		VALUES (?, ?, '', 'ado', 'main', '', ?, ?)`, id, cwd, updated, updated); err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func insertCopilotStoreTurn(t *testing.T, db *sql.DB, sessionID string, idx int, text, ts, model, effort string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO turns (session_id, turn_index, user_message, assistant_response, timestamp)
		VALUES (?, ?, ?, '', ?)`, sessionID, idx, text, ts); err != nil {
		t.Fatalf("insert turn: %v", err)
	}
	if model != "" || effort != "" {
		if _, err := db.Exec(`INSERT INTO assistant_usage_events (session_id, turn_index, model, reasoning_effort, created_at, event_id)
			VALUES (?, ?, ?, ?, ?, ?)`, sessionID, idx, model, effort, ts, "evt-"+intToString(idx)); err != nil {
			t.Fatalf("insert usage: %v", err)
		}
	}
}

func insertCopilotStoreFile(t *testing.T, db *sql.DB, sessionID string, idx int, path, tool string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO session_files (session_id, file_path, tool_name, turn_index, first_seen_at)
		VALUES (?, ?, ?, ?, ?)`, sessionID, path, tool, idx, "2026-12-29T01:00:00Z"); err != nil {
		t.Fatalf("insert file: %v", err)
	}
}

func writeCopilotStoreEvents(t *testing.T, storeDir, sessionID string, events []map[string]any) {
	t.Helper()
	dir := filepath.Join(storeDir, copilotSessionStateDirName, sessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, copilotEventsFilename)
	var b strings.Builder
	for _, ev := range events {
		line, err := json.Marshal(ev)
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

func copilotReasoningEvent(eventType, reasoning string) map[string]any {
	return map[string]any{
		"type": eventType,
		"data": map[string]any{
			"turnId":        "0",
			"reasoningText": reasoning,
		},
	}
}

func TestCopilotStoreCapturesRedactsAndIsIncremental(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	outside := t.TempDir()
	secret := "sk-CORPUSfakeSTOREsynthetic"
	ts0 := "2026-12-29T01:34:19.046Z"
	ts1 := "2026-12-29T01:36:42.616Z"
	ts2 := "2026-12-29T01:41:03.433Z"
	ts3 := "2026-12-29T01:42:00.000Z"

	// s1: cwd is this repo, but turn 1 touches a file outside the repo, so the
	// session is treated as multi-root/ancestor; only prompts with in-repo
	// file evidence are attributed here.
	insertCopilotStoreSession(t, db, "store-s1", repo.Root, "2026-12-29T01:41:00Z")
	insertCopilotStoreTurn(t, db, "store-s1", 0, "Fix store fixture with "+secret, ts0, "gpt-6-luna", "medium")
	insertCopilotStoreTurn(t, db, "store-s1", 1, "Only edit the sibling repository", ts1, "gpt-6-luna", "high")
	insertCopilotStoreTurn(t, db, "store-s1", 2, "Question with no file evidence", ts2, "gpt-6-luna", "medium")
	insertCopilotStoreFile(t, db, "store-s1", 0, filepath.Join(repo.Root, "src", "a.go"), "apply_patch")
	insertCopilotStoreFile(t, db, "store-s1", 1, filepath.Join(outside, "other.md"), "apply_patch")

	// s2: cwd is another directory but turn 0 has evidence in this repo.
	insertCopilotStoreSession(t, db, "store-s2", outside, "2026-12-29T01:40:00Z")
	insertCopilotStoreTurn(t, db, "store-s2", 0, "Second store prompt", ts1, "mai-code-2-flash", "")
	insertCopilotStoreFile(t, db, "store-s2", 0, filepath.Join(repo.Root, "src", "b.go"), "apply_patch")

	// s3: unrelated repository; must stay invisible here.
	insertCopilotStoreSession(t, db, "store-s3", outside, "2026-12-29T01:39:00Z")
	insertCopilotStoreTurn(t, db, "store-s3", 0, "Unrelated repository prompt", ts0, "gpt-6-luna", "")
	insertCopilotStoreFile(t, db, "store-s3", 0, filepath.Join(outside, "x.go"), "apply_patch")

	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync store: %v (warnings %v)", err, res.Warnings)
	}
	if res.CapturedEntries != 2 || res.PendingEntries != 2 {
		t.Fatalf("result = %+v warnings=%v", res, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 {
		t.Fatalf("pending entries = %d", len(entries))
	}
	byID := map[string]int{}
	for i, e := range entries {
		byID[e.Conversation.ID+"/"+e.EntryID] = i
	}
	s1, ok1 := byID["store-s1/turn-0"]
	s2, ok2 := byID["store-s2/turn-0"]
	if !ok1 || !ok2 {
		t.Fatalf("entry keys = %v", byID)
	}
	if entries[s1].Conversation.Source != SourceCopilot || entries[s1].Sequence != 1 {
		t.Errorf("s1 conversation/seq = %+v/%d", entries[s1].Conversation, entries[s1].Sequence)
	}
	if strings.Contains(entries[s1].Prompt, secret) || !strings.Contains(entries[s1].Prompt, "[REDACTED:") {
		t.Errorf("s1 prompt was not redacted: %q", entries[s1].Prompt)
	}
	if entries[s1].Model.RawID != "gpt-6-luna" || entries[s1].ReasoningEffort != "medium" {
		t.Errorf("s1 model/effort = %+v/%q", entries[s1].Model, entries[s1].ReasoningEffort)
	}
	if got := entries[s1].FilesChanged; len(got) != 1 || got[0] != "src/a.go" {
		t.Errorf("s1 filesChanged = %v", got)
	}
	if entries[s2].Model.RawID != "mai-code-2-flash" || len(entries[s2].FilesChanged) != 1 || entries[s2].FilesChanged[0] != "src/b.go" {
		t.Errorf("s2 = %+v files=%v", entries[s2].Model, entries[s2].FilesChanged)
	}
	assertFileLacks(t, pending, secret)

	// A new turn appended to s1 is the only one emitted on the next sync.
	insertCopilotStoreTurn(t, db, "store-s1", 3, "New appended store prompt", ts3, "gpt-6-luna", "low")
	insertCopilotStoreFile(t, db, "store-s1", 3, filepath.Join(repo.Root, "src", "c.go"), "apply_patch")
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync store 2: %v (warnings %v)", err, res2.Warnings)
	}
	if res2.CapturedEntries != 1 {
		t.Fatalf("second sync captured = %d, want 1; warnings=%v", res2.CapturedEntries, res2.Warnings)
	}
	entries2 := readPendingEntries(t, pending)
	if len(entries2) != 3 {
		t.Fatalf("pending entries after second sync = %d", len(entries2))
	}
	foundNew := false
	for _, e := range entries2 {
		if e.Conversation.ID == "store-s1" && e.EntryID == "turn-3" && e.Sequence == 4 {
			foundNew = true
		}
	}
	if !foundNew {
		t.Errorf("second sync did not append turn-3: %+v", entries2)
	}

	// Doctor inspection reports the store and sees the matching sessions
	// without reading prompt text.
	wm, _, wmErr := LoadWatermark(common)
	if wmErr != nil {
		t.Fatalf("load watermark: %v", wmErr)
	}
	insp := InspectForDoctor(context.Background(), DoctorInspectOptions{
		Repo:              repo,
		CommonGitDir:      common,
		Now:               opts.Now,
		ProviderLocations: opts.ProviderLocations,
	})
	if wm != nil && wm.Conversations["copilot/store-s1"].LastEntryID != "turn-3" {
		t.Errorf("watermark s1 lastEntry = %+v", wm.Conversations["copilot/store-s1"])
	}
	joined := ""
	for _, p := range insp.Providers {
		joined += strings.Join(p.Details, "\n") + "\n"
	}
	if !strings.Contains(joined, "Copilot CLI session store:") {
		t.Errorf("doctor details missing store line: %s", joined)
	}
}

func TestCopilotStoreCapturesReasoningFromSessionStateEvents(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	secret := "sk-CORPUSfakeSTOREsynthetic"
	insertCopilotStoreSession(t, db, "store-reason", repo.Root, "2026-12-29T01:40:00Z")
	insertCopilotStoreTurn(t, db, "store-reason", 0, "First prompt", "2026-12-29T01:34:19Z", "gpt-6-luna", "medium")
	insertCopilotStoreTurn(t, db, "store-reason", 1, "Second prompt", "2026-12-29T01:36:42Z", "gpt-6-luna", "medium")
	if _, err := db.Exec(`UPDATE turns SET assistant_response = ? WHERE session_id = ? AND turn_index = 0`,
		"Final assistant answer is not reasoning", "store-reason"); err != nil {
		t.Fatal(err)
	}
	writeCopilotStoreEvents(t, storeDir, "store-reason", []map[string]any{
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "first step reasoning"),
		copilotReasoningEvent("assistant.message", "second step reasoning with "+secret+" and final tail marker"),
		{"type": "assistant.turn_end", "data": map[string]any{"turnId": "0"}},
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "second user turn reasoning tail"),
	})

	opts := testOptions(t, repo, common, pending)
	opts.ReasoningTailLength = 80
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync store reasoning: %v (warnings %v)", err, res.Warnings)
	}
	if res.CapturedEntries != 2 {
		t.Fatalf("captured = %d, want 2; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	byEntry := map[string]int{}
	for i, e := range entries {
		byEntry[e.EntryID] = i
	}
	turn0, ok0 := byEntry["turn-0"]
	turn1, ok1 := byEntry["turn-1"]
	if !ok0 || !ok1 {
		t.Fatalf("entry ids = %v", byEntry)
	}
	tail0 := entries[turn0].ReasoningTail
	if tail0 == "" || len([]rune(tail0)) > 80 {
		t.Errorf("turn-0 reasoningTail len = %d, want non-empty <= 80: %q", len([]rune(tail0)), tail0)
	}
	if strings.Contains(tail0, secret) || !strings.Contains(tail0, "[REDACTED:") || !strings.Contains(tail0, "final tail marker") {
		t.Errorf("turn-0 reasoningTail not redacted/tail-preserving: %q", tail0)
	}
	if strings.Contains(tail0, "second user turn reasoning") {
		t.Errorf("turn-0 reasoning leaked from the next user turn: %q", tail0)
	}
	if strings.Contains(tail0, "Final assistant answer") {
		t.Errorf("assistant_response was substituted for reasoning: %q", tail0)
	}
	if got := entries[turn1].ReasoningTail; got != "second user turn reasoning tail" {
		t.Errorf("turn-1 reasoningTail = %q", got)
	}
	assertFileLacks(t, pending, secret)

	// Incremental: a new turn reads only its own reasoning from the appended
	// events; earlier turns are skipped by the cursor.
	insertCopilotStoreTurn(t, db, "store-reason", 2, "Third prompt", "2026-12-29T01:38:00Z", "gpt-6-luna", "low")
	eventsPath := filepath.Join(storeDir, copilotSessionStateDirName, "store-reason", copilotEventsFilename)
	f, ferr := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr != nil {
		t.Fatal(ferr)
	}
	appendLines := []map[string]any{
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "third user turn reasoning tail"),
	}
	for _, ev := range appendLines {
		line, merr := json.Marshal(ev)
		if merr != nil {
			t.Fatal(merr)
		}
		if _, werr := f.Write(append(line, '\n')); werr != nil {
			t.Fatal(werr)
		}
	}
	if cerr := f.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-incremental.json")
	if res2, err := Sync(context.Background(), opts); err != nil || res2.CapturedEntries != 1 {
		t.Fatalf("incremental sync captured=%d err=%v warnings=%v", res2.CapturedEntries, err, res2.Warnings)
	}
	incEntries := readPendingEntries(t, opts.PendingPath)
	if len(incEntries) != 1 || incEntries[0].EntryID != "turn-2" || incEntries[0].ReasoningTail != "third user turn reasoning tail" {
		t.Errorf("incremental entries = %+v", incEntries)
	}
}

func TestCopilotSessionEventsPathRejectsUnsafeSessionIDs(t *testing.T) {
	store := filepath.Join(t.TempDir(), copilotStoreFilename)
	for _, id := range []string{"", ".", "..", "../escape", "a/b", `a\b`, "c:stream", "session-ok"} {
		got, ok := copilotSessionEventsPath(store, id)
		if id == "session-ok" {
			if !ok || !strings.HasSuffix(filepath.ToSlash(got), "session-state/session-ok/events.jsonl") {
				t.Errorf("safe session id path = %q ok=%v", got, ok)
			}
			continue
		}
		if ok || got != "" {
			t.Errorf("unsafe session id %q accepted: %q", id, got)
		}
	}
}

func TestCopilotStoreTruncatedStoreResetsCursorAndCachesUnchanged(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	insertCopilotStoreSession(t, db, "store-trunc", repo.Root, "2026-12-29T01:40:00Z")
	for i, ts := range []string{"2026-12-29T01:34:19Z", "2026-12-29T01:36:42Z", "2026-12-29T01:40:26Z"} {
		insertCopilotStoreTurn(t, db, "store-trunc", i, "Direct prompt "+intToString(i), ts, "gpt-6-luna", "medium")
	}
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil || res.CapturedEntries != 3 {
		t.Fatalf("first sync captured=%d err=%v warnings=%v", res.CapturedEntries, err, res.Warnings)
	}
	// Simulate a replaced/truncated store: only the first turn remains while
	// the watermark cursor still points at turn index 2.
	if _, err := db.Exec(`DELETE FROM turns WHERE session_id = ? AND turn_index > 0`, "store-trunc"); err != nil {
		t.Fatal(err)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-after-reset.json")
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if res2.CapturedEntries != 1 {
		t.Fatalf("second sync captured=%d, want 1 after cursor reset; warnings=%v", res2.CapturedEntries, res2.Warnings)
	}
	if joined := strings.Join(res2.Warnings, "\n"); !strings.Contains(joined, "fewer turns than the watermark cursor") {
		t.Errorf("truncation warning missing: %q", joined)
	}
	entries2 := readPendingEntries(t, opts.PendingPath)
	if len(entries2) != 1 || entries2[0].EntryID != "turn-0" {
		t.Errorf("entries after reset = %+v", entries2)
	}
	// With no further store change, the provider state identity skips SQLite
	// on the next sync.
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-cached.json")
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("third sync: %v", err)
	}
	if res3.CapturedEntries != 0 {
		t.Errorf("third sync captured=%d, want 0", res3.CapturedEntries)
	}
	if len(res3.Providers) < 2 || !res3.Providers[1].CachedSkip {
		t.Errorf("third sync provider info = %+v, want copilot CachedSkip", res3.Providers)
	}
}

func TestCopilotStoreMissingOverrideWarns(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	missing := filepath.Join(t.TempDir(), "absent-store")
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + missing})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync missing store: %v", err)
	}
	if res.CapturedEntries != 0 {
		t.Fatalf("captured = %d, want 0", res.CapturedEntries)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, CopilotCLIUserDataDirConfigKey) || !strings.Contains(joined, "missing or unreadable") {
		t.Errorf("missing store warning = %q", joined)
	}
	if _, statErr := os.Stat(pending); statErr == nil {
		t.Errorf("pending spool written when no prompts captured")
	}
}

func TestCopilotStoreSparseOneBasedIndicesIncrementalAndNoFalseReset(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	insertCopilotStoreSession(t, db, "store-sparse", repo.Root, "2026-12-29T01:40:00Z")
	for _, idx := range []int{1, 3, 5} {
		insertCopilotStoreTurn(t, db, "store-sparse", idx, "Sparse prompt "+intToString(idx), "2026-12-29T01:3"+intToString(idx)+":00Z", "gpt-6-luna", "medium")
	}
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("first sparse sync: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 3 {
		t.Fatalf("first sparse sync captured=%d, want 3; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 3 {
		t.Fatalf("pending entries = %d", len(entries))
	}
	for _, e := range entries {
		if e.Sequence < 2 || e.Sequence > 6 {
			t.Errorf("sparse sequence = %d, want source turn_index+1 in 2..6", e.Sequence)
		}
	}
	wm, _, wmErr := LoadWatermark(common)
	if wmErr != nil {
		t.Fatal(wmErr)
	}
	if st := wm.Conversations["copilot/store-sparse"]; st.LastEntryID != "turn-5" {
		t.Errorf("watermark after sparse sync = %+v", st)
	}

	// Unchanged sparse store: no false cursor reset (last index 5 >= row count 3
	// must not be treated as ahead) and no re-emission.
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-sparse-unchanged.json")
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("unchanged sparse sync: %v", err)
	}
	if res2.CapturedEntries != 0 {
		t.Fatalf("unchanged sparse sync captured=%d, want 0; warnings=%v", res2.CapturedEntries, res2.Warnings)
	}
	if joined := strings.Join(res2.Warnings, "\n"); strings.Contains(joined, "fewer turns than the watermark cursor") {
		t.Errorf("false cursor reset on sparse indices: %q", joined)
	}

	// New gapped turn 7 emits only turn-7 and advances the cursor.
	insertCopilotStoreTurn(t, db, "store-sparse", 7, "New sparse prompt", "2026-12-29T01:47:00Z", "gpt-6-luna", "low")
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-sparse-new.json")
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("incremental sparse sync: %v", err)
	}
	if res3.CapturedEntries != 1 {
		t.Fatalf("incremental sparse sync captured=%d, want 1; warnings=%v", res3.CapturedEntries, res3.Warnings)
	}
	inc := readPendingEntries(t, opts.PendingPath)
	if len(inc) != 1 || inc[0].EntryID != "turn-7" || inc[0].Sequence != 8 {
		t.Errorf("incremental sparse entries = %+v", inc)
	}
}

func TestCopilotStoreEventsAlignToSparseTurnIndices(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	insertCopilotStoreSession(t, db, "store-sparse-events", repo.Root, "2026-12-29T01:45:00Z")
	for _, idx := range []int{1, 3, 5} {
		insertCopilotStoreTurn(t, db, "store-sparse-events", idx, "Prompt "+intToString(idx), "2026-12-29T01:3"+intToString(idx)+":00Z", "gpt-6-luna", "medium")
	}
	writeCopilotStoreEvents(t, storeDir, "store-sparse-events", []map[string]any{
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "reasoning turn one"),
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "reasoning turn three"),
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "reasoning turn five"),
	})
	opts := testOptions(t, repo, common, pending)
	opts.ReasoningTailLength = 180
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync sparse events: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 3 {
		t.Fatalf("captured = %d, want 3; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	byID := map[string]string{}
	for _, e := range entries {
		byID[e.EntryID] = e.ReasoningTail
	}
	if byID["turn-1"] != "reasoning turn one" || byID["turn-3"] != "reasoning turn three" || byID["turn-5"] != "reasoning turn five" {
		t.Errorf("sparse reasoning mapping = %#v", byID)
	}
	// Incremental: a new turn 7 with an appended fourth user turn maps to the
	// right store index (events contain all four user messages).
	insertCopilotStoreTurn(t, db, "store-sparse-events", 7, "Prompt 7", "2026-12-29T01:37:00Z", "gpt-6-luna", "low")
	eventsPath := filepath.Join(storeDir, copilotSessionStateDirName, "store-sparse-events", copilotEventsFilename)
	f, ferr := os.OpenFile(eventsPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr != nil {
		t.Fatal(ferr)
	}
	appendEv := []map[string]any{
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "reasoning turn seven"),
	}
	for _, ev := range appendEv {
		line, merr := json.Marshal(ev)
		if merr != nil {
			t.Fatal(merr)
		}
		if _, werr := f.Write(append(line, '\n')); werr != nil {
			t.Fatal(werr)
		}
	}
	if cerr := f.Close(); cerr != nil {
		t.Fatal(cerr)
	}
	opts.PendingPath = filepath.Join(t.TempDir(), "pending-sparse-events-new.json")
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("incremental sparse events sync: %v", err)
	}
	if res2.CapturedEntries != 1 {
		t.Fatalf("incremental sparse events captured=%d, want 1; warnings=%v", res2.CapturedEntries, res2.Warnings)
	}
	inc := readPendingEntries(t, opts.PendingPath)
	if len(inc) != 1 || inc[0].EntryID != "turn-7" || inc[0].ReasoningTail != "reasoning turn seven" {
		t.Errorf("incremental sparse events entries = %+v", inc)
	}
}

func TestCopilotEventsMismatchAndOversizedOmitReasoningWithWarning(t *testing.T) {
	dir := t.TempDir()
	eventsPath := filepath.Join(dir, copilotEventsFilename)
	writeCopilotStoreEvents(t, dir, ".", []map[string]any{
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "one"),
		{"type": "user.message", "data": map[string]any{"turnId": "0"}},
		copilotReasoningEvent("assistant.message", "two"),
	})
	// Move events.jsonl from session-state/./events.jsonl to dir/events.jsonl.
	srcPath := filepath.Join(dir, copilotSessionStateDirName, ".", copilotEventsFilename)
	if err := os.Rename(srcPath, eventsPath); err != nil {
		t.Fatal(err)
	}
	got, warn, err := loadCopilotTurnReasoning(context.Background(), eventsPath, []int{1, 3, 5})
	if err != nil {
		t.Fatalf("mismatch load error: %v", err)
	}
	if got != nil {
		t.Errorf("mismatch should omit reasoning, got %#v", got)
	}
	if !strings.Contains(warn, "does not match") {
		t.Errorf("mismatch warning = %q", warn)
	}

	bigPath := filepath.Join(dir, "oversized-events.jsonl")
	big, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(maxCopilotEventsFileBytes + 1); err != nil {
		_ = big.Close()
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	gotBig, warnBig, err := loadCopilotTurnReasoning(context.Background(), bigPath, []int{1})
	if err != nil {
		t.Fatalf("oversized load error: %v", err)
	}
	if gotBig != nil {
		t.Errorf("oversized events should omit reasoning, got %#v", gotBig)
	}
	if !strings.Contains(warnBig, "exceeds bounded read size") {
		t.Errorf("oversized warning = %q", warnBig)
	}
}

func TestCopilotStoreMalformedTurnTimestampWarnsCountOnly(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	insertCopilotStoreSession(t, db, "store-malformed-ts", repo.Root, "2026-12-29T01:40:00Z")
	malformedPrompt := "Malformed prompt text must not leak in warning"
	insertCopilotStoreTurn(t, db, "store-malformed-ts", 0, malformedPrompt, "not-a-timestamp", "gpt-6-luna", "medium")
	insertCopilotStoreTurn(t, db, "store-malformed-ts", 1, "Valid prompt", "2026-12-29T01:36:42Z", "gpt-6-luna", "medium")
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t), copilotCLIExplicitPrefix + storeDir})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync malformed timestamp: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 1 {
		t.Fatalf("captured = %d, want 1 valid turn; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "1 turn(s) with a malformed timestamp") {
		t.Errorf("malformed timestamp warning missing count: %q", joined)
	}
	if strings.Contains(joined, malformedPrompt) {
		t.Errorf("malformed timestamp warning leaked prompt text: %q", joined)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].EntryID != "turn-1" {
		t.Errorf("entries = %+v", entries)
	}
}

func TestCopilotStoreLocalConfigDiscoveryWithoutExplicitPrefix(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	storeDir := t.TempDir()
	dbPath := filepath.Join(storeDir, copilotStoreFilename)
	db := openCopilotStoreFixture(t, dbPath)
	defer db.Close()
	insertCopilotStoreSession(t, db, "store-local-config", repo.Root, "2026-12-29T01:40:00Z")
	insertCopilotStoreTurn(t, db, "store-local-config", 0, "Local config prompt", "2026-12-29T01:34:19Z", "gpt-6-luna", "medium")
	setConfig := exec.Command("git", "config", "--local", CopilotCLIUserDataDirConfigKey, storeDir)
	setConfig.Dir = repo.Root
	if out, err := setConfig.CombinedOutput(); err != nil {
		t.Fatalf("git config local: %v\n%s", err, out)
	}
	opts := testOptions(t, repo, common, pending)
	// Only the legacy VS Code location is explicit; the Copilot CLI store comes
	// solely from the local git config key without any explicit copilotcli: prefix.
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), []string{emptyCopilotUserDataDir(t)})
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync local config discovery: %v warnings=%v", err, res.Warnings)
	}
	if res.CapturedEntries != 1 {
		t.Fatalf("captured = %d, want 1 via local config; warnings=%v", res.CapturedEntries, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].Conversation.ID != "store-local-config" || entries[0].EntryID != "turn-0" {
		t.Errorf("entries = %+v", entries)
	}
}

func TestCopilotStoreRemoteContainerMissingDefaultWarns(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("REMOTE_CONTAINERS", "1")
	opts := testOptions(t, repo, common, pending)
	// No explicit Copilot CLI location; default ~/.copilot store is absent.
	setTestProviderLocations(&opts, filepath.Join(t.TempDir(), "no-opencode.db"), nil)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("sync remote missing store: %v", err)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "copilotcli: Copilot CLI session store is not visible in this Remote-SSH/dev-container environment") ||
		!strings.Contains(joined, CopilotCLIUserDataDirConfigKey) ||
		!strings.Contains(joined, "missing log for this source") {
		t.Errorf("missing Remote-SSH/dev-container store warning: %q", joined)
	}
}
