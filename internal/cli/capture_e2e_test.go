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

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

const e2eCaptureSecret = "sk-CORPUSfakeCORPUSfake"

func writeOpenCodeE2EDB(t *testing.T, path, repoRoot string) {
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
	nowMs := time.Now().UTC().Add(-time.Hour).UnixMilli()
	dir := filepath.ToSlash(repoRoot)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	if _, err := db.Exec(`INSERT INTO session_v2(id,parent_id,directory,title,version,model,time_created,time_updated) VALUES (?,?,?,?,?,?,?,?)`,
		"ses_e2e_hook", nil, dir, "", "2.4.3", `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`, nowMs, nowMs); err != nil {
		t.Fatal(err)
	}
	insertMsg := func(id, typ string, seq, ms int64, data any) {
		raw, _ := json.Marshal(data)
		if _, err := db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
			id, "ses_e2e_hook", typ, seq, ms, ms, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	insertMsg("msg_e2e_u1", "user", 1, nowMs, map[string]any{
		"time": map[string]any{"created": nowMs},
		"text": "E2E hook prompt: use API_KEY=" + e2eCaptureSecret + " to fix the login bug",
	})
	insertMsg("msg_e2e_a1", "assistant", 2, nowMs+10, map[string]any{
		"time":    map[string]any{"created": nowMs + 10, "completed": nowMs + 20},
		"agent":   "build",
		"model":   map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
		"finish":  "stop",
		"tokens":  map[string]any{"input": 10, "output": 5},
		"content": []any{},
	})
	insertMsg("msg_e2e_idle", "idle", 3, nowMs+30, map[string]any{"outcome": "succeeded"})
}

func appendOpenCodeE2EPrompt(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	nowMs := time.Now().UTC().Add(-30 * time.Minute).UnixMilli()
	insert := func(id, typ string, seq, ms int64, data any) {
		raw, _ := json.Marshal(data)
		if _, err := db.Exec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
			id, "ses_e2e_hook", typ, seq, ms, ms, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	insert("msg_e2e_u2", "user", 4, nowMs, map[string]any{
		"time": map[string]any{"created": nowMs},
		"text": "Second E2E prompt with token=ghp_CORPUSfakeCORPUSfakeCORPUSfake",
	})
	insert("msg_e2e_a2", "assistant", 5, nowMs+10, map[string]any{
		"time":    map[string]any{"created": nowMs + 10, "completed": nowMs + 20},
		"agent":   "build",
		"model":   map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
		"finish":  "stop",
		"content": []any{},
	})
	insert("msg_e2e_idle2", "idle", 6, nowMs+30, map[string]any{"outcome": "succeeded"})
}

// addOpenCodeOrchestratorE2EChildren appends a direct child session matching
// nightly-orch-* under the top-level ses_e2e_hook fixture session plus a
// grandchild (child of the child) that must never be selected.
func addOpenCodeOrchestratorE2EChildren(t *testing.T, dbPath, repoRoot string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	dir := filepath.ToSlash(repoRoot)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	nowMs := time.Now().UTC().Add(-time.Hour).UnixMilli()
	mustExec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			db.Close()
			t.Fatalf("exec %s: %v", q, err)
		}
	}
	insertSession := func(id, parent, title string) {
		var parentVal any
		if parent != "" {
			parentVal = parent
		}
		mustExec(`INSERT INTO session_v2(id,parent_id,directory,title,version,model,time_created,time_updated) VALUES (?,?,?,?,?,?,?,?)`,
			id, parentVal, dir, title, "2.4.3", `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`, nowMs, nowMs)
	}
	insertMsg := func(sessionID, id, typ string, seq int, data map[string]any) {
		raw, _ := json.Marshal(data)
		mustExec(`INSERT INTO session_message(id,session_id,type,seq,time_created,time_updated,data) VALUES (?,?,?,?,?,?,?)`,
			id, sessionID, typ, seq, nowMs, nowMs, string(raw))
	}
	assistant := func(agent string) map[string]any {
		return map[string]any{
			"time":    map[string]any{"created": nowMs + 10, "completed": nowMs + 20},
			"agent":   agent,
			"model":   map[string]any{"id": "claude-sonnet-4-5-20250929", "providerID": "synthetic"},
			"finish":  "stop",
			"tokens":  map[string]any{"input": 5, "output": 2},
			"content": []any{},
		}
	}
	insertSession("ses_e2e_child", "ses_e2e_hook", "nightly-orch-child")
	insertMsg("ses_e2e_child", "msg_e2e_child_u", "user", 1, map[string]any{
		"time": map[string]any{"created": nowMs},
		"text": "Child orchestrator prompt with key=" + e2eCaptureSecret + " dispatch task",
	})
	insertMsg("ses_e2e_child", "msg_e2e_child_a", "assistant", 2, assistant("build"))
	insertMsg("ses_e2e_child", "msg_e2e_child_idle", "idle", 3, map[string]any{"outcome": "succeeded"})
	// Grandchild (child of child) must never be selected even though its title
	// matches the glob and its agent would match an agent rule.
	insertSession("ses_e2e_grand", "ses_e2e_child", "nightly-orch-grandchild")
	insertMsg("ses_e2e_grand", "msg_e2e_grand_u", "user", 1, map[string]any{
		"time": map[string]any{"created": nowMs},
		"text": "GRANDCHILD-ORCHESTRATOR-SENTINEL should never be captured",
	})
	insertMsg("ses_e2e_grand", "msg_e2e_grand_a", "assistant", 2, assistant("build"))
	insertMsg("ses_e2e_grand", "msg_e2e_grand_idle", "idle", 3, map[string]any{"outcome": "succeeded"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestE2ECaptureOpenCodeHookAttachesRedactedNoteExtractReviewDoctor(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	writeOpenCodeE2EDB(t, dbPath, r.dir)
	extra := []string{"OPENCODE_DB=" + dbPath}

	sha, res := r.commitWithEnv(extra, "Capture from real hook-time OpenCode fixture", map[string]string{"src/login.go": "package login\n"})
	if res.code != 0 {
		t.Fatalf("commit failed (%d): %s", res.code, res.stderr)
	}
	if strings.Contains(res.stderr, e2eCaptureSecret) || strings.Contains(res.stderr, "E2E hook prompt") {
		t.Errorf("commit stderr leaked prompt/secret:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "warning: capture") {
		// Any capture warning in this fixture is unexpected (all paths readable).
		t.Errorf("unexpected capture warning:\n%s", res.stderr)
	}
	entries := storedNoteEntries(t, r, sha)
	if len(entries) != 1 {
		t.Fatalf("note entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Conversation.Source != "opencode" || e.Conversation.ID != "ses_e2e_hook" || e.EntryID != "msg_e2e_u1" {
		t.Errorf("entry identity = %+v", e)
	}
	if strings.Contains(e.Prompt, e2eCaptureSecret) || !strings.Contains(e.Prompt, "[REDACTED:api-key]") {
		t.Errorf("prompt not capture-time redacted: %q", e.Prompt)
	}
	if e.Model.RawID != "claude-sonnet-4-5-20250929" || e.Model.Name != "Claude Sonnet 4.5" {
		t.Errorf("model = %+v", e.Model)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after hook attach")
	}
	// No raw prompt/secret may exist in notes, trailers, hook files or the
	// per-clone watermark/pending directory.
	for _, dir := range []string{r.gitDir(), filepath.Join(r.dir, ".git")} {
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			name := filepath.Base(path)
			if name == "opencode.db" || strings.HasSuffix(path, ".db") {
				return nil
			}
			if data, rerr := os.ReadFile(path); rerr == nil {
				if strings.Contains(string(data), e2eCaptureSecret) || strings.Contains(string(data), "E2E hook prompt") {
					t.Errorf("file %s leaked raw prompt/secret", path)
				}
			}
			return nil
		})
	}

	extractRes := r.cli("extract", "HEAD")
	if extractRes.code != 0 {
		t.Fatalf("extract HEAD failed: %s", extractRes.stderr)
	}
	var ex struct {
		State   string `json:"state"`
		Entries []struct {
			Prompt string `json:"prompt"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(extractRes.stdout), &ex); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, extractRes.stdout)
	}
	if ex.State != "present" || len(ex.Entries) != 1 || !strings.Contains(ex.Entries[0].Prompt, "[REDACTED:api-key]") || strings.Contains(ex.Entries[0].Prompt, e2eCaptureSecret) {
		t.Errorf("extract = %s", extractRes.stdout)
	}
	reviewRes := r.cli("review-table", "HEAD", "--criteria", "Synthetic acceptance criterion")
	if reviewRes.code != 0 {
		t.Fatalf("review-table failed: %s", reviewRes.stderr)
	}
	if !strings.Contains(reviewRes.stdout, "REDACTED:api-key") || strings.Contains(reviewRes.stdout, e2eCaptureSecret) {
		t.Errorf("review-table output missing placeholder or leaked secret:\n%s", reviewRes.stdout)
	}
	if !strings.Contains(reviewRes.stdout, "Claude Sonnet 4.5") {
		t.Errorf("review-table missing model label:\n%s", reviewRes.stdout)
	}

	doc := r.cliEnv(extra, "doctor")
	if doc.code != 0 {
		t.Fatalf("doctor healthy capture path = code %d\nstdout:\n%s\nstderr:%s", doc.code, doc.stdout, doc.stderr)
	}
	for _, want := range []string{"Prompt capture:", "opencode session database:", "capture watermark:", "Prompt capture is healthy", "watermark"} {
		if !strings.Contains(doc.stdout, want) {
			t.Errorf("doctor output missing %q:\n%s", want, doc.stdout)
		}
	}
	docJSON := r.cliEnv(extra, "doctor", "--json")
	if docJSON.code != 0 {
		t.Fatalf("doctor --json = %d", docJSON.code)
	}
	var rep struct {
		Status string `json:"status"`
		Checks []struct {
			ID      string   `json:"id"`
			Status  string   `json:"status"`
			Details []string `json:"details"`
		} `json:"checks"`
		Deferred []string `json:"deferred"`
	}
	if err := json.Unmarshal([]byte(docJSON.stdout), &rep); err != nil {
		t.Fatalf("doctor JSON: %v", err)
	}
	if rep.Status != "healthy" || len(rep.Deferred) != 0 {
		t.Errorf("doctor status/deferred = %q/%v", rep.Status, rep.Deferred)
	}
	foundCapture := false
	for _, c := range rep.Checks {
		if c.ID == "capture" {
			foundCapture = true
			if c.Status != "ok" {
				t.Errorf("capture check status = %q details=%v", c.Status, c.Details)
			}
		}
	}
	if !foundCapture {
		t.Errorf("doctor JSON missing capture check")
	}

	// Manual capture command dry-run reports value-free JSON without writing or
	// leaking raw prompt/secret values.
	capDry := r.cliEnv(extra, "capture", "--dry-run", "--json")
	if capDry.code != 0 || capDry.stderr != "" {
		t.Fatalf("capture --dry-run --json = code %d stderr %q", capDry.code, capDry.stderr)
	}
	if strings.Contains(capDry.stdout, e2eCaptureSecret) || strings.Contains(capDry.stdout, "E2E hook prompt") {
		t.Errorf("capture dry-run JSON leaked raw prompt/secret:\n%s", capDry.stdout)
	}
	var capRep struct {
		SchemaVersion string `json:"schemaVersion"`
		DryRun        bool   `json:"dryRun"`
	}
	if err := json.Unmarshal([]byte(capDry.stdout), &capRep); err != nil {
		t.Fatalf("capture --json not JSON: %v\n%s", err, capDry.stdout)
	}
	if capRep.SchemaVersion != "promptpacket-capture/0.1" || !capRep.DryRun {
		t.Errorf("capture JSON report = %+v", capRep)
	}

	// A no-new-prompts commit leaves the pending spool untouched and does not
	// re-emit the previously attached prompt; it still succeeds with a missing-log
	// warning whose stderr carries no prompt/secret values.
	wmPath := filepath.Join(r.gitDir(), "promptpacket", "capture-watermark.json")
	wmBefore, err := os.ReadFile(wmPath)
	if err != nil {
		t.Fatalf("watermark missing: %v", err)
	}
	_, res2 := r.commitWithEnv(extra, "No new prompts commit", map[string]string{"src/other.go": "package other\n"})
	if res2.code != 0 {
		t.Fatalf("no-new-prompts commit failed: %s", res2.stderr)
	}
	if r.pendingExists() {
		t.Errorf("no-new-prompts commit should leave pending spool empty/untouched")
	}
	wmAfter, _ := os.ReadFile(wmPath)
	if string(wmAfter) != string(wmBefore) {
		t.Errorf("no-new-prompts commit changed capture watermark")
	}
	if strings.Contains(res2.stderr, e2eCaptureSecret) || strings.Contains(res2.stderr, "E2E hook prompt") {
		t.Errorf("no-new-prompts stderr leaked raw value:\n%s", res2.stderr)
	}

	// Append a new prompt to the same session: only it is captured on the next commit.
	appendOpenCodeE2EPrompt(t, dbPath)
	sha3, res3 := r.commitWithEnv(extra, "Incremental prompt commit", map[string]string{"src/third.go": "package third\n"})
	if res3.code != 0 {
		t.Fatalf("incremental commit failed: %s", res3.stderr)
	}
	entries3 := storedNoteEntries(t, r, sha3)
	if len(entries3) != 1 || entries3[0].EntryID != "msg_e2e_u2" || entries3[0].Sequence != 2 {
		t.Errorf("incremental note entries = %+v", entries3)
	}
	if strings.Contains(entries3[0].Prompt, "ghp_CORPUSfakeCORPUSfake") || !strings.Contains(entries3[0].Prompt, "[REDACTED:") {
		t.Errorf("incremental prompt not redacted: %q", entries3[0].Prompt)
	}
	if strings.Contains(res3.stderr, e2eCaptureSecret) || strings.Contains(res3.stderr, "Second E2E prompt") {
		t.Errorf("incremental stderr leaked raw prompt:\n%s", res3.stderr)
	}
}

// Opt-in direct-child orchestrator capture end to end (issue #51, ADR 0016):
// a committed setting + matcher rule captures a matching OpenCode direct child
// session through the real capture hook, attaches it with promptOrigin
// orchestrator + parentId, redacts at capture time, never reads the grandchild,
// and the review table labels orchestrator vs human rows with the Origin column.
func TestE2ECaptureOpenCodeOptInOrchestratorDirectChildHookReviewLabel(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"source":"opencode","title":"nightly-orch-*"}]}`)

	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	writeOpenCodeE2EDB(t, dbPath, r.dir)
	addOpenCodeOrchestratorE2EChildren(t, dbPath, r.dir)

	extra := []string{"OPENCODE_DB=" + dbPath}
	sha, res := r.commitWithEnv(extra, "Opt-in orchestrator capture commit", map[string]string{"src/orch.go": "package orch\n"})
	if res.code != 0 {
		t.Fatalf("commit failed (%d): %s", res.code, res.stderr)
	}
	if strings.Contains(res.stderr, e2eCaptureSecret) || strings.Contains(res.stderr, "GRANDCHILD-ORCHESTRATOR-SENTINEL") || strings.Contains(res.stderr, "Child orchestrator prompt") {
		t.Errorf("commit stderr leaked raw prompt/secret:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "promptOrigin orchestrator") {
		t.Errorf("opted-in orchestrator attach emitted default exclusion warning:\n%s", res.stderr)
	}
	entries := storedNoteEntries(t, r, sha)
	if len(entries) != 2 {
		t.Fatalf("note entries = %d (%+v), want parent human + direct child orchestrator", len(entries), entries)
	}
	foundChild, foundGrand := false, false
	for _, e := range entries {
		switch e.Conversation.ID {
		case "ses_e2e_hook":
			if e.PromptOrigin != "human" {
				t.Errorf("parent origin = %q, want human", e.PromptOrigin)
			}
		case "ses_e2e_child":
			foundChild = true
			if e.PromptOrigin != "orchestrator" || e.Conversation.ParentID != "ses_e2e_hook" {
				t.Errorf("child origin/parent = %q/%q", e.PromptOrigin, e.Conversation.ParentID)
			}
			if strings.Contains(e.Prompt, e2eCaptureSecret) || !strings.Contains(e.Prompt, "[REDACTED:api-key]") {
				t.Errorf("child prompt not redacted at capture: %q", e.Prompt)
			}
		case "ses_e2e_grand":
			foundGrand = true
		}
	}
	if !foundChild {
		t.Errorf("direct child orchestrator entry missing from note: %+v", entries)
	}
	if foundGrand {
		t.Errorf("grandchild entry was captured (direct-children-only guard breached)")
	}
	for _, dirPath := range []string{r.gitDir(), filepath.Join(r.dir, ".git")} {
		_ = filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() || path == dbPath || strings.HasSuffix(path, ".db") {
				return nil
			}
			if data, rerr := os.ReadFile(path); rerr == nil {
				if strings.Contains(string(data), e2eCaptureSecret) || strings.Contains(string(data), "GRANDCHILD-ORCHESTRATOR-SENTINEL") || strings.Contains(string(data), "Child orchestrator prompt") {
					t.Errorf("file %s leaked raw orchestrator prompt/secret", path)
				}
			}
			return nil
		})
	}

	reviewRes := r.cli("review-table", "HEAD", "--table-only")
	if reviewRes.code != 0 {
		t.Fatalf("review-table failed: %s", reviewRes.stderr)
	}
	md := reviewRes.stdout
	for _, want := range []string{
		"| Origin |",
		"| opencode/ses_e2e_hook |",
		"opencode/ses_e2e_chil…",
		"| human |",
		"| orchestrator |",
		"REDACTED:api-key",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("review-table missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "ses_e2e_grand") || strings.Contains(md, e2eCaptureSecret) || strings.Contains(md, "GRANDCHILD-ORCHESTRATOR-SENTINEL") {
		t.Errorf("review-table leaked grandchild/raw values:\n%s", md)
	}
}

// Local per-clone exact-session rule is sufficient on its own when
// orchestratorPromptCapture is true (no committed orchestratorCaptureRules):
// the real CLI capture path selects the matching OpenCode direct child, a
// malformed local value fails open with a value-free warning naming only the
// key, and when the setting is false the local key is not read at all (default
// inactive path emits no malformed-key warning and captures no orchestrator).
func TestE2ECaptureLocalRuleOnlyActivationAndMalformedWarning(t *testing.T) {
	env := newE2EEnv(t)

	t.Run("setting true local rule only activates and malformed warns value-free", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.initWired()
		r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true}}`)
		r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "opencode/ses_e2e_child")
		r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "malformed-local-value")
		dbPath := filepath.Join(t.TempDir(), "opencode.db")
		writeOpenCodeE2EDB(t, dbPath, r.dir)
		addOpenCodeOrchestratorE2EChildren(t, dbPath, r.dir)

		res := r.cliEnv([]string{"OPENCODE_DB=" + dbPath}, "capture", "--json")
		if res.code != 0 {
			t.Fatalf("capture --json failed (%d): %s", res.code, res.stderr)
		}
		for _, want := range []string{"promptpacket.captureOrchestratorSession", "1 malformed or empty value(s)", "ignored"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("malformed local key warning missing %q:\n%s", want, res.stderr)
			}
		}
		if strings.Contains(res.stderr, "malformed-local-value") {
			t.Errorf("malformed local key value echoed in warning:\n%s", res.stderr)
		}
		var rep struct {
			DryRun          bool `json:"dryRun"`
			CapturedEntries int  `json:"capturedEntries"`
			ExcludedCount   int  `json:"excludedCount"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
			t.Fatalf("capture JSON: %v\n%s", err, res.stdout)
		}
		if rep.DryRun || rep.CapturedEntries != 2 {
			t.Errorf("local-only capture report = %+v, want non-dry-run with 2 entries (parent human + local-selected child)", rep)
		}
		pendingData, err := os.ReadFile(r.pendingPath())
		if err != nil {
			t.Fatalf("read pending spool after local-only capture: %v", err)
		}
		if strings.Contains(string(pendingData), e2eCaptureSecret) || strings.Contains(string(pendingData), "GRANDCHILD-ORCHESTRATOR-SENTINEL") {
			t.Errorf("pending spool leaked raw child secret or grandchild prompt:\n%s", pendingData)
		}
		pendingEntries, err := logschema.ParseStream(pendingData)
		if err != nil {
			t.Fatalf("parse pending spool: %v", err)
		}
		if len(pendingEntries) != 2 {
			t.Fatalf("pending entries = %d (%+v), want parent human + local-selected child", len(pendingEntries), pendingEntries)
		}
		foundChild := false
		for _, e := range pendingEntries {
			switch e.Conversation.ID {
			case "ses_e2e_hook":
			case "ses_e2e_child":
				foundChild = true
				if e.PromptOrigin != "orchestrator" || e.Conversation.ParentID != "ses_e2e_hook" {
					t.Errorf("pending child origin/parent = %q/%q", e.PromptOrigin, e.Conversation.ParentID)
				}
				if strings.Contains(e.Prompt, e2eCaptureSecret) || !strings.Contains(e.Prompt, "[REDACTED:api-key]") {
					t.Errorf("pending child prompt not redacted at capture: %q", e.Prompt)
				}
			default:
				t.Errorf("unexpected pending conversation captured with local-only rule: %s", e.Conversation.ID)
			}
		}
		if !foundChild {
			t.Errorf("local-only selected child missing from pending spool: %+v", pendingEntries)
		}
	})

	t.Run("setting false skips local key read and captures only human prompts", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.initWired()
		r.writeFile(".promptpacket.json", `{}`)
		r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "malformed-local-value")
		dbPath := filepath.Join(t.TempDir(), "opencode.db")
		writeOpenCodeE2EDB(t, dbPath, r.dir)
		addOpenCodeOrchestratorE2EChildren(t, dbPath, r.dir)

		res := r.cliEnv([]string{"OPENCODE_DB=" + dbPath}, "capture", "--dry-run", "--json")
		if res.code != 0 {
			t.Fatalf("capture --dry-run --json failed (%d): %s", res.code, res.stderr)
		}
		if strings.Contains(res.stderr, "promptpacket.captureOrchestratorSession") || strings.Contains(res.stderr, "malformed-local-value") {
			t.Errorf("inactive setting read/warned on local orchestrator key:\n%s", res.stderr)
		}
		var rep struct {
			CapturedEntries int `json:"capturedEntries"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
			t.Fatalf("capture JSON: %v\n%s", err, res.stdout)
		}
		if rep.CapturedEntries != 1 {
			t.Errorf("inactive capture captured %d entries, want only top-level human prompt", rep.CapturedEntries)
		}
	})
}

// cliFileURI encodes a local path as a VS Code workspace.json file:// URI.
func cliFileURI(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) >= 2 && p[1] == ':' {
		p = "/" + strings.ToLower(p[:1]) + "%3A" + p[2:]
	}
	return "file://" + p
}

func copilotJSONL(t *testing.T, kind int, key []any, v any) string {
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

func copilotE2ERequest(id string, tsMs int64, text string, editPaths []string) map[string]any {
	responses := []any{}
	for _, p := range editPaths {
		responses = append(responses, map[string]any{
			"kind": "textEditGroup",
			"uri":  map[string]any{"scheme": "file", "fsPath": filepath.ToSlash(p)},
		})
	}
	return map[string]any{
		"requestId": id,
		"timestamp": tsMs,
		"modelId":   "copilot/gpt-5-mini",
		"message":   map[string]any{"text": text},
		"response":  responses,
		"result":    map[string]any{"metadata": map[string]any{}},
	}
}

func TestE2EMultiRepoWorkspaceTargetingTwoSiblingRepos(t *testing.T) {
	env := newE2EEnv(t)
	parent := t.TempDir()
	dirA := filepath.Join(parent, "repoA")
	dirB := filepath.Join(parent, "repoB")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	repoA := newSiblingRepo(t, env, dirA)
	repoB := newSiblingRepo(t, env, dirB)
	repoA.addBareRemote("origin")
	repoB.addBareRemote("origin")
	repoA.initWired()
	repoB.initWired()

	// Multi-root .code-workspace file listing both sibling repos.
	wsFile := filepath.Join(parent, "multi.code-workspace")
	wsBody := `{"folders":[{"path":"repoA"},{"path":"repoB"}]}`
	if err := os.WriteFile(wsFile, []byte(wsBody), 0o644); err != nil {
		t.Fatal(err)
	}
	userDataDir := t.TempDir()
	wsDir := filepath.Join(userDataDir, "User", "workspaceStorage", "multiws")
	chatDir := filepath.Join(wsDir, "chatSessions")
	if err := os.MkdirAll(chatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "workspace.json"), []byte(`{"workspace":"`+cliFileURI(wsFile)+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	nowMs := time.Now().UTC().Add(-time.Hour).UnixMilli()
	reqA := copilotE2ERequest("multi-a", nowMs, "PROMPT-A only touches repo A", []string{filepath.Join(dirA, "src", "a.ts")})
	reqB := copilotE2ERequest("multi-b", nowMs+10, "PROMPT-B only touches repo B", []string{filepath.Join(dirB, "src", "b.ts")})
	reqBoth := copilotE2ERequest("multi-ab", nowMs+20, "PROMPT-AB touches both repos", []string{filepath.Join(dirA, "src", "both.ts"), filepath.Join(dirB, "src", "both.ts")})
	reqNone := copilotE2ERequest("multi-none", nowMs+30, "PROMPT-NONE has no file evidence", nil)
	snapshot := copilotJSONL(t, 0, nil, map[string]any{
		"version": 3, "sessionId": "multi-session", "creationDate": nowMs, "lastMessageDate": nowMs,
		"initialLocation": "panel", "requests": []any{},
	})
	lines := []string{
		snapshot,
		copilotJSONL(t, 2, []any{"requests"}, []any{reqA, reqB, reqBoth, reqNone}),
	}
	if err := os.WriteFile(filepath.Join(chatDir, "multi-session.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*testRepo{repoA, repoB} {
		r.git("config", "--local", "--add", "promptpacket.copilotideUserDataDir", userDataDir)
	}
	missingOpenCode := "OPENCODE_DB=" + filepath.Join(t.TempDir(), "absent-opencode.db")

	shaA, resA := repoA.commitWithEnv([]string{missingOpenCode}, "Repo A commit", map[string]string{"src/a.ts": "export const a = 1;\n"})
	if resA.code != 0 {
		t.Fatalf("repo A commit failed: %s", resA.stderr)
	}
	entriesA := storedNoteEntries(t, repoA, shaA)
	promptsA := map[string]bool{}
	for _, e := range entriesA {
		promptsA[e.EntryID] = true
		if strings.Contains(e.Prompt, "PROMPT-B only") || strings.Contains(e.Prompt, "PROMPT-NONE") {
			t.Errorf("repo A note leaked unrelated prompt: %+v", e)
		}
	}
	if len(promptsA) != 2 || !promptsA["multi-a"] || !promptsA["multi-ab"] {
		t.Errorf("repo A entries = %v, want multi-a + multi-ab", promptsA)
	}
	for _, e := range entriesA {
		if e.EntryID == "multi-ab" {
			if len(e.FilesChanged) != 1 || e.FilesChanged[0] != "src/both.ts" {
				t.Errorf("repo A both-repo filesChanged = %v, want only repo A relative path", e.FilesChanged)
			}
		}
	}

	shaB, resB := repoB.commitWithEnv([]string{missingOpenCode}, "Repo B commit", map[string]string{"src/b.ts": "export const b = 1;\n"})
	if resB.code != 0 {
		t.Fatalf("repo B commit failed: %s", resB.stderr)
	}
	entriesB := storedNoteEntries(t, repoB, shaB)
	promptsB := map[string]bool{}
	for _, e := range entriesB {
		promptsB[e.EntryID] = true
		if strings.Contains(e.Prompt, "PROMPT-A only") || strings.Contains(e.Prompt, "PROMPT-NONE") {
			t.Errorf("repo B note leaked unrelated prompt: %+v", e)
		}
	}
	if len(promptsB) != 2 || !promptsB["multi-b"] || !promptsB["multi-ab"] {
		t.Errorf("repo B entries = %v, want multi-b + multi-ab", promptsB)
	}
	for _, e := range entriesB {
		if e.EntryID == "multi-ab" {
			if len(e.FilesChanged) != 1 || e.FilesChanged[0] != "src/both.ts" {
				t.Errorf("repo B both-repo filesChanged = %v", e.FilesChanged)
			}
		}
	}
	// Neither note may contain the no-evidence prompt.
	if promptsA["multi-none"] || promptsB["multi-none"] {
		t.Errorf("no-evidence prompt leaked into a repository note")
	}
}
