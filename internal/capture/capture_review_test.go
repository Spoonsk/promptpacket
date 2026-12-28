package capture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
)

type blockingTestProvider struct{}

func (blockingTestProvider) Name() string { return "blocking-test" }
func (blockingTestProvider) Capture(ctx context.Context, _ ProviderOptions) (ProviderResult, error) {
	<-ctx.Done()
	return ProviderResult{}, ctx.Err()
}
func (blockingTestProvider) Inspect(context.Context, ProviderOptions) (ProviderInspection, error) {
	return ProviderInspection{Source: "blocking-test"}, nil
}

func TestSyncCancellationReturnsPromptlyWithoutWrites(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	opts.Providers = []Provider{blockingTestProvider{}}
	opts.ProviderLocations = nil

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := Sync(ctx, opts)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Sync error = %v, want context deadline exceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("cancelled capture took %s; should stop promptly at provider checkpoint", elapsed)
	}
	if _, statErr := os.Stat(pending); !os.IsNotExist(statErr) {
		t.Errorf("cancelled capture wrote pending spool: err=%v", statErr)
	}
	if _, statErr := os.Stat(WatermarkPath(common)); !os.IsNotExist(statErr) {
		t.Errorf("cancelled capture wrote watermark: err=%v", statErr)
	}

	// A context already canceled before Sync returns immediately with no writes.
	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	_, err = Sync(canceled, opts)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("pre-canceled Sync error = %v, want context.Canceled", err)
	}
}

type seamTestProvider struct {
	capturedOptions *ProviderOptions
	returnPrompt    bool
}

func (p *seamTestProvider) Name() string { return "seam-test" }
func (p *seamTestProvider) Capture(ctx context.Context, opts ProviderOptions) (ProviderResult, error) {
	if p.capturedOptions != nil {
		*p.capturedOptions = opts
	}
	res := ProviderResult{
		Info:  ProviderInfo{Source: p.Name(), Present: true, Locations: []string{"synthetic-location"}},
		State: json.RawMessage(`{"identity":"seam-state-1"}`),
	}
	if p.returnPrompt {
		ts := opts.Now
		res.Sessions = []CapturedSession{{
			ConversationID: "seam-conversation",
			Direct:         true,
			Cursor:         json.RawMessage(`{"position":1}`),
			Prompts: []PromptRecord{{
				EntryID:      "seam-entry-1",
				Sequence:     1,
				Timestamp:    ts,
				Prompt:       "Seam test prompt with key sk-CORPUSfakeCORPUSfake",
				Model:        "gpt-5",
				PromptOrigin: PromptOriginHuman,
			}},
		}}
	}
	return res, nil
}
func (p *seamTestProvider) Inspect(context.Context, ProviderOptions) (ProviderInspection, error) {
	return ProviderInspection{
		Source:       p.Name(),
		Name:         "Seam Test Provider",
		Present:      true,
		Details:      []string{"seam provider detail"},
		Warnings:     []string{"seam provider warning"},
		Fixes:        []string{"seam provider fix"},
		AheadReasons: []string{"seam ahead reason"},
	}, nil
}

func TestCustomProviderSeamPersistsOpaqueStateAndRestoresIt(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	first := &seamTestProvider{returnPrompt: true}
	opts.Providers = []Provider{first}
	opts.ProviderLocations = nil

	res, err := Sync(context.Background(), opts)
	if err != nil {
		t.Fatalf("Sync seam provider: %v (warnings %v)", err, res.Warnings)
	}
	if res.CapturedEntries != 1 || !res.PendingWritten || !res.WatermarkUpdated {
		t.Fatalf("seam result = %+v", res)
	}
	entries := readPendingEntries(t, pending)
	if len(entries) != 1 || entries[0].Conversation.Source != "seam-test" || entries[0].Conversation.ID != "seam-conversation" {
		t.Fatalf("seam pending entries = %+v", entries)
	}
	wm, exists, err := LoadWatermark(common)
	if err != nil || !exists {
		t.Fatalf("LoadWatermark = exists %v err %v", exists, err)
	}
	if string(wm.Providers["seam-test"]) != `{"identity":"seam-state-1"}` {
		t.Errorf("opaque provider state = %s", wm.Providers["seam-test"])
	}
	st := wm.Conversations["seam-test/seam-conversation"]
	if string(st.Cursor) != `{"position":1}` || st.LastEntryID != "seam-entry-1" {
		t.Errorf("opaque conversation state = %+v cursor=%s", st, st.Cursor)
	}

	var capturedOpts ProviderOptions
	second := &seamTestProvider{capturedOptions: &capturedOpts}
	opts.Providers = []Provider{second}
	if _, err := Sync(context.Background(), opts); err != nil {
		t.Fatalf("second seam Sync: %v", err)
	}
	if string(capturedOpts.ProviderState) != `{"identity":"seam-state-1"}` {
		t.Errorf("provider did not receive restored opaque state: %s", capturedOpts.ProviderState)
	}
	if got := capturedOpts.Conversations["seam-conversation"]; string(got.Cursor) != `{"position":1}` {
		t.Errorf("provider did not receive restored conversation cursor: %+v", got)
	}

	insp := InspectForDoctor(context.Background(), DoctorInspectOptions{
		Repo:         repo,
		CommonGitDir: common,
		Now:          opts.Now,
		Providers:    []Provider{first},
	})
	if len(insp.Providers) != 1 || insp.Providers[0].Name != "Seam Test Provider" || len(insp.Providers[0].Details) != 1 {
		t.Fatalf("generic doctor provider inspection = %+v", insp.Providers)
	}
	if !containsString(insp.Warnings, "seam provider warning") || !containsString(insp.Fixes, "seam provider fix") {
		t.Errorf("doctor did not propagate provider warnings/fixes: warnings=%v fixes=%v", insp.Warnings, insp.Fixes)
	}
	if !insp.WatermarkAhead || !containsString(insp.AheadReasons, "seam ahead reason") {
		t.Errorf("doctor did not propagate provider ahead reason: %+v", insp.AheadReasons)
	}
}

func TestSyncRedactionFailureFailsClosedWithoutPendingOrWatermarkWrite(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbPath := filepath.Join(t.TempDir(), "opencode.db")
	db := openFixtureDB(t, dbPath)
	insertFixtureSession(t, db, fixtureSession{id: "ses_redact_fail", dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	const secretSentinel = "SENTINEL-REDACT-FAIL-PROMPT sk-CORPUSfakeCORPUSfake"
	insertFixtureMessage(t, db, "ses_redact_fail", "msg_u1", "user", 1, 1798410001000, fixtureUserData(secretSentinel, false))
	insertFixtureMessage(t, db, "ses_redact_fail", "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410001500))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})

	existing := logschemaEntryForTest("existing-pending", "already pending [REDACTED:api-key]")
	body, err := encodeEntriesForTest(existing)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, body, 0o644); err != nil {
		t.Fatal(err)
	}

	originalApply := redactionApply
	redactionApply = func(string, []*redaction.RuleSet) (redaction.Result, error) {
		return redaction.Result{}, errors.New("injected redaction failure")
	}
	defer func() { redactionApply = originalApply }()

	res, err := Sync(context.Background(), opts)
	if err == nil {
		t.Fatalf("Sync succeeded despite redaction failure: %+v", res)
	}
	if !strings.Contains(err.Error(), "no entries were written") {
		t.Errorf("redaction failure error = %v", err)
	}
	if strings.Contains(err.Error(), secretSentinel) || strings.Contains(err.Error(), "SENTINEL-REDACT-FAIL-PROMPT") {
		t.Errorf("redaction failure error leaked raw prompt: %v", err)
	}
	if res.CapturedEntries != 0 || res.PendingWritten || res.WatermarkUpdated {
		t.Errorf("redaction failure result = %+v", res)
	}
	after, rerr := os.ReadFile(pending)
	if rerr != nil || string(after) != string(body) {
		t.Errorf("redaction failure modified existing pending spool (err=%v)", rerr)
	}
	if _, statErr := os.Stat(WatermarkPath(common)); !os.IsNotExist(statErr) {
		t.Errorf("redaction failure advanced watermark: err=%v", statErr)
	}
}

func TestOpenCodeReasoningDedupesIdenticalText(t *testing.T) {
	pending := &opencodePendingPrompt{
		reasoningSet: map[string]bool{},
		changedSeen:  map[string]bool{},
		hintsSeen:    map[string]bool{},
	}
	partSame := &opencodeContentPart{Type: "reasoning", Text: "same reasoning text"}
	partOther := &opencodeContentPart{Type: "reasoning", Text: "other reasoning text"}
	processOpenCodePart(partSame, "", pending)
	processOpenCodePart(partSame, "", pending)
	processOpenCodePart(partOther, "", pending)
	if got := pending.reasoning.String(); got != "same reasoning text\n\nother reasoning text" {
		t.Errorf("reasoning dedupe = %q, want identical text once and other text preserved", got)
	}
	processOpenCodePart(partOther, "", pending)
	if got := pending.reasoning.String(); got != "same reasoning text\n\nother reasoning text" {
		t.Errorf("repeated reasoning after different text duplicated: %q", got)
	}
}

func TestOpenCodeSyncLeavesDatabaseUnmodifiedReadOnly(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	opts := testOptions(t, repo, common, pending)
	dbDir := t.TempDir()
	dbPath := filepath.Join(dbDir, "opencode.db")
	db := openFixtureDB(t, dbPath)
	insertFixtureSession(t, db, fixtureSession{id: "ses_readonly", dir: filepath.ToSlash(repo.Root), created: 1798410000000, updated: 1798410001000})
	insertFixtureMessage(t, db, "ses_readonly", "msg_u1", "user", 1, 1798410001000, fixtureUserData("Read-only capture prompt", false))
	insertFixtureMessage(t, db, "ses_readonly", "msg_a1", "assistant", 2, 1798410001500,
		fixtureAssistantData("gpt-5", nil, "stop", 1798410001500))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	beforeHash := sha256.Sum256(beforeBytes)
	beforeEntries, err := os.ReadDir(dbDir)
	if err != nil {
		t.Fatal(err)
	}
	setTestProviderLocations(&opts, dbPath, []string{emptyCopilotUserDataDir(t)})

	res, err := Sync(context.Background(), opts)
	if err != nil || res.CapturedEntries != 1 {
		t.Fatalf("read-only Sync = res %+v err %v warnings %v", res, err, res.Warnings)
	}
	afterInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	afterHash := sha256.Sum256(afterBytes)
	if afterHash != beforeHash {
		t.Errorf("capture modified the OpenCode database bytes (sha256 changed)")
	}
	if afterInfo.Size() != beforeInfo.Size() || !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Errorf("capture changed database metadata: before size=%d mtime=%s after size=%d mtime=%s",
			beforeInfo.Size(), beforeInfo.ModTime(), afterInfo.Size(), afterInfo.ModTime())
	}
	afterEntries, err := os.ReadDir(dbDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEntries) != len(beforeEntries) {
		t.Errorf("capture created sidecar files in OpenCode database dir: before=%d after=%d", len(beforeEntries), len(afterEntries))
	}
}

func TestLoadCopilotSessionFileBoundedRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	content := `{"sessionId":"s","requests":[` + strings.Repeat(`{"message":{"text":"synthetic"}},`, 20) + `{"message":{"text":"synthetic"}}]}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadCopilotSessionFileWithLimit(path, int64(len(content)-1)); err == nil {
		t.Errorf("oversized session file read succeeded; want bounded-read error")
	}
	if _, err := loadCopilotSessionFileWithLimit(path, int64(len(content)+1)); err != nil {
		t.Errorf("within-bound session file failed: %v", err)
	}
}

func logschemaEntryForTest(id, prompt string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: "copilot", ID: "existing-conversation"},
		Sequence:      1,
		Timestamp:     "2026-12-27T10:00:00.000Z",
		Prompt:        prompt,
		Model:         logschema.Model{Name: "GPT-5 mini", RawID: "copilot/gpt-5-mini"},
		PromptOrigin:  "human",
	}
}

func encodeEntriesForTest(entries ...logschema.Entry) ([]byte, error) {
	return logschema.EncodeContainer(entries)
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want || strings.Contains(item, want) {
			return true
		}
	}
	return false
}
