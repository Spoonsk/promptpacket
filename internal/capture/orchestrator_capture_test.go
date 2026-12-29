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
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
)

const (
	orchParentID     = "ses_parent_top"
	orchChildID      = "ses_child_build"
	orchOtherChildID = "ses_child_plan"
	orchGrandchildID = "ses_grandchild"
	orchChildTitle   = "nightly-orchestrator-1"
	orchOtherTitle   = "daytime-plan-session"
	orchGrandTitle   = "nightly-orchestrator-grandchild"
	orchTopPrompt    = "Synthetic top-level human prompt"
	orchChildPrompt  = "Synthetic orchestrator child prompt with key " + syntheticKeySecret
	orchOtherPrompt  = "Synthetic other orchestrator child prompt"
	orchGrandPrompt  = "Synthetic grandchild orchestrator prompt should never be captured"
	orchChildAgent   = "build-1"
	orchOtherAgent   = "plan"
)

func buildOrchestratorFixture(t *testing.T) (gitutil.Repo, string) {
	t.Helper()
	repo, _, _ := newCaptureRepo(t)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	sessDir := filepath.ToSlash(repo.Root)
	if runtime.GOOS == "windows" {
		sessDir = strings.ToLower(sessDir)
	}
	model := `{"id":"claude-sonnet-4-5-20250929","providerID":"synthetic"}`
	insertFixtureSession(t, db, fixtureSession{id: orchParentID, dir: sessDir, title: "Top-level human session", model: model, created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, orchParentID, "msg_parent_u", "user", 1, 1798410001000, fixtureUserData(orchTopPrompt, false))
	insertFixtureMessage(t, db, orchParentID, "msg_parent_a", "assistant", 2, 1798410001500,
		fixtureAssistantDataWithAgent("claude-sonnet-4-5-20250929", "build", nil, "stop", 1798410001500))
	insertFixtureMessage(t, db, orchParentID, "msg_parent_idle", "idle", 3, 1798410001600, map[string]any{"outcome": "succeeded"})

	insertFixtureSession(t, db, fixtureSession{id: orchChildID, parent: orchParentID, dir: sessDir, title: orchChildTitle, model: model, created: 1798410002000, updated: 1798410003000})
	insertFixtureMessage(t, db, orchChildID, "msg_child_u", "user", 1, 1798410002100, fixtureUserData(orchChildPrompt, false))
	insertFixtureMessage(t, db, orchChildID, "msg_child_a", "assistant", 2, 1798410002500,
		fixtureAssistantDataWithAgent("claude-sonnet-4-5-20250929", orchChildAgent, nil, "stop", 1798410002500))
	insertFixtureMessage(t, db, orchChildID, "msg_child_idle", "idle", 3, 1798410002600, map[string]any{"outcome": "succeeded"})

	insertFixtureSession(t, db, fixtureSession{id: orchOtherChildID, parent: orchParentID, dir: sessDir, title: orchOtherTitle, model: model, created: 1798410004000, updated: 1798410005000})
	insertFixtureMessage(t, db, orchOtherChildID, "msg_other_u", "user", 1, 1798410004100, fixtureUserData(orchOtherPrompt, false))
	insertFixtureMessage(t, db, orchOtherChildID, "msg_other_a", "assistant", 2, 1798410004500,
		fixtureAssistantDataWithAgent("claude-sonnet-4-5-20250929", orchOtherAgent, nil, "stop", 1798410004500))
	insertFixtureMessage(t, db, orchOtherChildID, "msg_other_idle", "idle", 3, 1798410004600, map[string]any{"outcome": "succeeded"})

	// Grandchild (child of a child): structurally deeper than direct children and
	// must never be read or captured even by a match-all/title/agent rule.
	insertFixtureSession(t, db, fixtureSession{id: orchGrandchildID, parent: orchChildID, dir: sessDir, title: orchGrandTitle, model: model, created: 1798410006000, updated: 1798410007000})
	insertFixtureMessage(t, db, orchGrandchildID, "msg_grand_u", "user", 1, 1798410006100, fixtureUserData(orchGrandPrompt, false))
	insertFixtureMessage(t, db, orchGrandchildID, "msg_grand_a", "assistant", 2, 1798410006500,
		fixtureAssistantDataWithAgent("claude-sonnet-4-5-20250929", orchChildAgent, nil, "stop", 1798410006500))
	insertFixtureMessage(t, db, orchGrandchildID, "msg_grand_idle", "idle", 3, 1798410006600, map[string]any{"outcome": "succeeded"})

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return repo, dbPath
}

func orchestratorMatcherFromJSON(t *testing.T, enabled bool, rulesJSON string) orchestrator.Matcher {
	t.Helper()
	rules, err := orchestrator.ParseRulesArray([]byte(rulesJSON))
	if err != nil {
		t.Fatalf("ParseRulesArray(%s): %v", rulesJSON, err)
	}
	return orchestrator.NewMatcher(enabled, rules)
}

func TestOpenCodeOrchestratorOptInMatcherKindsAndDirectChildrenOnly(t *testing.T) {
	cases := []struct {
		name      string
		enabled   bool
		rulesJSON string
		wantChild []string // conversation ids of captured orchestrator entries
	}{
		{"disabled default ignores child sessions", false, `[{"matchAll":true}]`, nil},
		{"no rules configured captures nothing", true, `[]`, nil},
		{"exact session id rule", true, `[{"source":"opencode","sessionId":"` + orchChildID + `"}]`, []string{orchChildID}},
		{"title glob rule", true, `[{"source":"opencode","title":"nightly-orchestrator-*"}]`, []string{orchChildID}},
		{"agent glob rule", true, `[{"source":"opencode","agent":"build-*"}]`, []string{orchChildID}},
		{"source harness rule", true, `[{"source":"opencode"}]`, []string{orchChildID, orchOtherChildID}},
		{"match-all rule", true, `[{"matchAll":true}]`, []string{orchChildID, orchOtherChildID}},
		{"non-matching session rule", true, `[{"source":"opencode","sessionId":"ses_does_not_exist"}]`, nil},
		{"wrong source harness does not match", true, `[{"source":"copilot","sessionId":"` + orchChildID + `"}]`, nil},
		{"title glob non-match", true, `[{"source":"opencode","title":"nightly-orchestrator-9*"}]`, nil},
		{"same-source agent glob selects other child", true, `[{"source":"opencode","agent":"plan*"}]`, []string{orchOtherChildID}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo, dbPath := buildOrchestratorFixture(t)
			opts := testOptions(t, repo, repo.GitDir, filepath.Join(repo.GitDir, "promptpacket", "pending.json"))
			setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})
			opts.OrchestratorMatcher = orchestratorMatcherFromJSON(t, tc.enabled, tc.rulesJSON)

			scan, err := FullScan(context.Background(), opts)
			if err != nil {
				t.Fatalf("FullScan: %v (warnings %v)", err, scan.Result.Warnings)
			}
			gotByConv := map[string]logschema.Entry{}
			humanParent := false
			for _, e := range scan.Entries {
				if e.Conversation.Source != SourceOpenCode {
					continue
				}
				switch e.Conversation.ID {
				case orchParentID:
					if e.PromptOrigin != PromptOriginHuman {
						t.Errorf("parent human entry origin = %q", e.PromptOrigin)
					}
					humanParent = true
				case orchChildID, orchOtherChildID, orchGrandchildID:
					gotByConv[e.Conversation.ID] = e
				default:
					t.Errorf("unexpected conversation captured: %+v", e.Conversation)
				}
			}
			if !humanParent {
				t.Errorf("top-level human prompt not captured in %s", tc.name)
			}
			if len(gotByConv) != len(tc.wantChild) {
				t.Fatalf("orchestrator entries = %d (%v), want %v", len(gotByConv), keysOf(gotByConv), tc.wantChild)
			}
			for _, wantID := range tc.wantChild {
				e, ok := gotByConv[wantID]
				if !ok {
					t.Fatalf("missing expected orchestrator entry for %s; got %v", wantID, keysOf(gotByConv))
				}
				if e.PromptOrigin != PromptOriginOrchestrator {
					t.Errorf("%s promptOrigin = %q, want orchestrator", wantID, e.PromptOrigin)
				}
				if e.Conversation.ParentID != orchParentID {
					t.Errorf("%s parentId = %q, want %q", wantID, e.Conversation.ParentID, orchParentID)
				}
			}
			if _, ok := gotByConv[orchGrandchildID]; ok {
				t.Errorf("grandchild direct-child-only guard breached: grandchild was captured")
			}
			for _, e := range scan.Entries {
				if strings.Contains(e.Prompt, "should never be captured") || strings.Contains(e.Prompt, syntheticKeySecret) {
					t.Errorf("entry leaked forbidden raw value: %q", e.Prompt)
				}
			}
		})
	}
}

func keysOf(m map[string]logschema.Entry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestOpenCodeOrchestratorOptInSyncPersistsParentLinkRedactsAndRescansOnRuleChange
// covers the hook-time Sync path: opt-in orchestrator entries carry the
// existing parentId link, are redacted before storage with no raw prompt in
// pending/watermark, unmatched children are not watermarked, grandchild is
// excluded, and changing the matcher rule selects an existing child session even
// when the OpenCode database file is unchanged.
func TestOpenCodeOrchestratorOptInSyncPersistsParentLinkRedactsAndRescansOnRuleChange(t *testing.T) {
	repo, dbPath := buildOrchestratorFixture(t)
	common := repo.GitDir
	pending := filepath.Join(common, "promptpacket", "pending.json")
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})
	// First opt-in selects only the title-matched direct child.
	opts.OrchestratorMatcher = orchestratorMatcherFromJSON(t, true, `[{"source":"opencode","title":"nightly-orchestrator-1"}]`)

	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if res.CapturedEntries != 2 || !res.PendingWritten || !res.WatermarkUpdated {
		t.Fatalf("result = %+v warnings=%v", res, res.Warnings)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 {
		t.Fatalf("pending entries = %d, want parent human + direct child orchestrator", len(entries))
	}
	var childEntry *logschema.Entry
	for i := range entries {
		e := &entries[i]
		if e.Conversation.ID == orchParentID && e.PromptOrigin == PromptOriginHuman && e.Prompt == orchTopPrompt {
			continue
		}
		if e.Conversation.ID == orchChildID {
			if e.PromptOrigin != PromptOriginOrchestrator || e.Conversation.ParentID != orchParentID {
				t.Errorf("child entry origin/parent = %q/%q, want orchestrator/%s", e.PromptOrigin, e.Conversation.ParentID, orchParentID)
			}
			if strings.Contains(e.Prompt, syntheticKeySecret) || !strings.Contains(e.Prompt, "[REDACTED:api-key]") {
				t.Errorf("child prompt not redacted at capture: %q", e.Prompt)
			}
			childEntry = e
			continue
		}
		t.Errorf("unexpected pending entry: %+v", *e)
	}
	if childEntry == nil {
		t.Fatalf("direct child orchestrator entry missing from pending: %+v", entries)
	}
	if childEntry.Conversation.ParentID != orchParentID {
		t.Errorf("parentId linkage = %q, want %q", childEntry.Conversation.ParentID, orchParentID)
	}
	for _, cid := range []string{orchOtherChildID, orchGrandchildID} {
		for _, e := range entries {
			if e.Conversation.ID == cid {
				t.Errorf("non-selected child/grandchild %s was captured", cid)
			}
		}
	}
	// No raw prompt/secret in pending spool or watermark.
	for _, forbidden := range []string{syntheticKeySecret, orchGrandPrompt, "should never be captured"} {
		assertFileLacks(t, pending, forbidden)
	}
	wmPath := WatermarkPath(common)
	for _, forbidden := range []string{syntheticKeySecret, orchGrandPrompt, orchChildPrompt, orchOtherPrompt} {
		assertFileLacks(t, wmPath, forbidden)
	}
	var wm Watermark
	wmBytes, err := os.ReadFile(wmPath)
	if err != nil {
		t.Fatalf("read watermark: %v", err)
	}
	if err := json.Unmarshal(wmBytes, &wm); err != nil {
		t.Fatalf("watermark JSON: %v", err)
	}
	if _, ok := wm.Conversations[conversationKey(SourceOpenCode, orchChildID)]; !ok {
		t.Errorf("selected child session missing from watermark")
	}
	for _, cid := range []string{orchParentID, orchOtherChildID, orchGrandchildID} {
		if cid == orchParentID {
			if _, ok := wm.Conversations[conversationKey(SourceOpenCode, orchParentID)]; !ok {
				t.Errorf("top-level parent session missing from watermark")
			}
			continue
		}
		if _, ok := wm.Conversations[conversationKey(SourceOpenCode, cid)]; ok {
			t.Errorf("unselected child/grandchild %s should not be watermarked", cid)
		}
	}

	// Unchanged database with the same active matcher: no new entries, pending
	// spool untouched, watermark byte-identical (metadata rescanned, signatures
	// skip already-consumed sessions).
	if err := os.Remove(pending); err != nil {
		t.Fatal(err)
	}
	res2, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if res2.CapturedEntries != 0 || res2.PendingWritten || res2.WatermarkUpdated {
		t.Errorf("unchanged second sync result = %+v", res2)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Errorf("unchanged second sync touched pending spool: err=%v", err)
	}
	wmAfter, _ := os.ReadFile(wmPath)
	if string(wmAfter) != string(wmBytes) {
		t.Errorf("unchanged second sync rewrote watermark")
	}

	// Change the opt-in rule to select the other existing direct child while the
	// OpenCode database file is unchanged: active matcher rescans session
	// metadata and captures the newly selected session (surgical one-run rule).
	opts.OrchestratorMatcher = orchestratorMatcherFromJSON(t, true, `[{"source":"opencode","agent":"plan*"}]`)
	res3, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("third Sync: %v", err)
	}
	if res3.CapturedEntries != 1 || !res3.PendingWritten {
		t.Fatalf("rule-change sync = %+v, want 1 newly selected child entry", res3)
	}
	entries3 := readPendingEntries(t, pending)
	if len(entries3) != 1 || entries3[0].Conversation.ID != orchOtherChildID || entries3[0].PromptOrigin != PromptOriginOrchestrator || entries3[0].Conversation.ParentID != orchParentID {
		t.Errorf("rule-change pending entries = %+v, want other direct child orchestrator only", entries3)
	}
	if strings.Contains(entries3[0].Prompt, "SENTINEL") || entries3[0].Prompt != orchOtherPrompt {
		t.Errorf("rule-change prompt = %q", entries3[0].Prompt)
	}

	// Disabled matcher on the same database captures no orchestrator entries.
	opts.OrchestratorMatcher = orchestratorMatcherFromJSON(t, false, `[{"matchAll":true}]`)
	res4, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("disabled Sync: %v", err)
	}
	if res4.CapturedEntries != 0 {
		t.Errorf("disabled matcher captured %d entries, want 0", res4.CapturedEntries)
	}
}

type foldedOrchestratorTestProvider struct{}

func (foldedOrchestratorTestProvider) Name() string { return "folded-test" }
func (foldedOrchestratorTestProvider) Capture(_ context.Context, opts ProviderOptions) (ProviderResult, error) {
	return ProviderResult{
		Info: ProviderInfo{Source: "folded-test", Present: true},
		Sessions: []CapturedSession{{
			Source:         "folded-test",
			ConversationID: "ses_folded_top",
			ParentID:       "", // top-level session: folded subagent messages, no structural child linkage
			Title:          "nightly-orchestrator-folded",
			Direct:         true,
			Cursor:         json.RawMessage(`{"position":1}`),
			Prompts: []PromptRecord{{
				EntryID:              "folded-orch-1",
				Sequence:             1,
				Timestamp:            opts.Now,
				Prompt:               "Synthetic folded subagent prompt should never be captured",
				Model:                "gpt-5",
				PromptOrigin:         PromptOriginOrchestrator,
				ParentConversationID: "",
			}},
		}},
	}, nil
}
func (foldedOrchestratorTestProvider) Inspect(context.Context, ProviderOptions) (ProviderInspection, error) {
	return ProviderInspection{Source: "folded-test"}, nil
}

// TestFoldedTopLevelOrchestratorRecordIsNotOptedInByMatchAll proves the shared
// structural guard: an orchestrator-labelled record folded into a top-level
// session (no session ParentID and no explicit record parent id) is rejected
// even when match-all/source rules are active, so a future provider cannot
// opt folded subagent messages in accidentally.
func TestFoldedTopLevelOrchestratorRecordIsNotOptedInByMatchAll(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	opts.Providers = []Provider{foldedOrchestratorTestProvider{}}
	opts.ProviderLocations = nil
	opts.OrchestratorMatcher = orchestratorMatcherFromJSON(t, true, `[{"matchAll":true}]`)
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if res.CapturedEntries != 0 || res.PendingWritten || res.ExcludedCount != 1 {
		t.Errorf("folded record result = %+v, want 0 captured, no pending write, 1 excluded", res)
	}
	if _, statErr := os.Stat(pending); !os.IsNotExist(statErr) {
		t.Errorf("folded orchestrator record wrote pending spool: err=%v", statErr)
	}
	if strings.Contains(strings.Join(res.Warnings, "\n"), "folded subagent") {
		t.Errorf("warnings leaked folded prompt text: %v", res.Warnings)
	}
}

// TestLocalSessionRuleOnlyActivatesCaptureSelection proves the local
// per-clone exact-session key alone (setting true, no committed
// orchestratorCaptureRules) activates capture through the real loader/matcher/
// Sync path.
func TestLocalSessionRuleOnlyActivatesCaptureSelection(t *testing.T) {
	repo, dbPath := buildOrchestratorFixture(t)
	cmd := exec.Command("git", "config", "--local", "--add", orchestrator.LocalSessionRuleConfigKey, SourceOpenCode+"/"+orchChildID)
	cmd.Dir = repo.Root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git config local: %v\n%s", err, out)
	}
	local := orchestrator.LoadLocalRulesContext(context.Background(), repo)
	if local.ReadErr != nil || local.Malformed != 0 || len(local.Rules) != 1 {
		t.Fatalf("LoadLocalRulesContext = %+v, want 1 valid rule no errors", local)
	}
	if orchestrator.NewMatcher(false, orchestrator.CombineRules(nil, local.Rules)).Active() {
		t.Fatalf("local rule activated while setting false")
	}
	matcher := orchestrator.NewMatcher(true, orchestrator.CombineRules(nil, local.Rules))
	if !matcher.Active() || !matcher.Matches(SourceOpenCode, orchChildID, orchChildTitle, orchChildAgent) {
		t.Fatalf("local-only matcher not active/matching: %+v", local.Rules)
	}
	common := repo.GitDir
	pending := filepath.Join(common, "promptpacket", "pending.json")
	opts := testOptions(t, repo, common, pending)
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})
	opts.OrchestratorMatcher = matcher
	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if res.CapturedEntries != 2 || !res.PendingWritten {
		t.Fatalf("local-only capture result = %+v, want top-level human + selected child", res)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 2 {
		t.Fatalf("pending entries = %d, want 2", len(entries))
	}
	foundChild := false
	for _, e := range entries {
		switch e.Conversation.ID {
		case orchParentID:
		case orchChildID:
			foundChild = true
			if e.PromptOrigin != PromptOriginOrchestrator || e.Conversation.ParentID != orchParentID {
				t.Errorf("local-selected child origin/parent = %q/%q", e.PromptOrigin, e.Conversation.ParentID)
			}
		default:
			t.Errorf("unexpected captured conversation with local-only rule: %s", e.Conversation.ID)
		}
	}
	if !foundChild {
		t.Errorf("child selected by local-only rule was not captured")
	}
}

func TestMapPromptEntryOrchestratorRequiresOptInFlag(t *testing.T) {
	opts := testOptions(t, gitutil.Repo{}, "", "")
	rec := PromptRecord{
		Source: SourceOpenCode, ConversationID: "ses_child", ParentConversationID: orchParentID,
		EntryID: "msg_c", Sequence: 1,
		Timestamp: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC), Prompt: "Child prompt with key " + syntheticKeySecret,
		Model: "claude-sonnet-4-5-20250929", PromptOrigin: PromptOriginOrchestrator,
	}
	if _, ok, _, err := mapPromptEntry(rec, nil, opts); err != nil || ok {
		t.Errorf("orchestrator entry without OrchestratorOptIn was not dropped: ok=%v err=%v", ok, err)
	}
	rec.OrchestratorOptIn = true
	entry, ok, _, err := mapPromptEntry(rec, nil, opts)
	if err != nil || !ok {
		t.Fatalf("opted-in orchestrator entry not mapped: ok=%v err=%v", ok, err)
	}
	if entry.PromptOrigin != PromptOriginOrchestrator || entry.Conversation.ParentID != orchParentID {
		t.Errorf("mapped orchestrator entry = %+v", entry)
	}
	if strings.Contains(entry.Prompt, syntheticKeySecret) || !strings.Contains(entry.Prompt, "[REDACTED:api-key]") {
		t.Errorf("mapped orchestrator prompt not redacted: %q", entry.Prompt)
	}
}
