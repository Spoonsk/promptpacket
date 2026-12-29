package capture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type scanTestProvider struct {
	sessions []CapturedSession
	warnings []string
	state    json.RawMessage
	got      ProviderOptions
	calls    int
}

func (p *scanTestProvider) Name() string { return SourceCopilot }
func (p *scanTestProvider) Capture(_ context.Context, opts ProviderOptions) (ProviderResult, error) {
	p.calls++
	p.got = opts
	return ProviderResult{
		Sessions: p.sessions,
		Warnings: p.warnings,
		State:    p.state,
		Info:     ProviderInfo{Source: SourceCopilot, Present: true},
	}, nil
}
func (p *scanTestProvider) Inspect(context.Context, ProviderOptions) (ProviderInspection, error) {
	return ProviderInspection{Source: SourceCopilot, Present: true}, nil
}

func TestFullScanIgnoresWatermarkRedactsAndDoesNotWrite(t *testing.T) {
	repo, common, pending := newCaptureRepo(t)
	base := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	seed := &Watermark{
		SchemaVersion: WatermarkSchemaVersion,
		Conversations: map[string]ConversationState{
			"copilot/session-scan": {
				Source: SourceCopilot, ConversationID: "session-scan",
				Cursor: json.RawMessage(`{"store":"copilotcli","lastTurnIndex":5}`),
			},
		},
		Providers: map[string]json.RawMessage{SourceCopilot: json.RawMessage(`{"old":true}`)},
	}
	if err := SaveWatermark(common, seed); err != nil {
		t.Fatalf("seed watermark: %v", err)
	}
	wmPath := WatermarkPath(common)
	before, err := os.ReadFile(wmPath)
	if err != nil {
		t.Fatal(err)
	}
	provider := &scanTestProvider{
		sessions: []CapturedSession{{
			Source: SourceCopilot, ConversationID: "session-scan", Direct: true,
			Cursor: json.RawMessage(`{"store":"copilotcli","lastTurnIndex":9}`),
			Prompts: []PromptRecord{
				{Source: SourceCopilot, ConversationID: "session-scan", EntryID: "e2", Sequence: 2, Timestamp: base.Add(20 * time.Minute), Prompt: "Second prompt with sk-SCANsyntheticSecret123456", Model: "gpt-6-luna", PromptOrigin: PromptOriginHuman},
				{Source: SourceCopilot, ConversationID: "session-scan", EntryID: "e1", Sequence: 1, Timestamp: base.Add(10 * time.Minute), Prompt: "First prompt", Model: "gpt-6-luna", PromptOrigin: PromptOriginHuman},
			},
		}},
		warnings: []string{"synthetic scan warning"},
		state:    json.RawMessage(`{"db":"new"}`),
	}
	opts := testOptions(t, repo, common, pending)
	opts.Providers = []Provider{provider}
	scan, err := FullScan(context.Background(), opts)
	if err != nil {
		t.Fatalf("FullScan: %v", err)
	}
	if provider.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls)
	}
	if provider.got.Conversations != nil || len(provider.got.ProviderState) != 0 {
		t.Errorf("FullScan passed watermark state to provider: conversations=%v state=%s", provider.got.Conversations, provider.got.ProviderState)
	}
	if len(scan.Entries) != 2 || scan.Result.CapturedEntries != 2 {
		t.Fatalf("entries = %d result captured = %d", len(scan.Entries), scan.Result.CapturedEntries)
	}
	for _, e := range scan.Entries {
		if strings.Contains(e.Prompt, "sk-SCANsyntheticSecret123456") {
			t.Errorf("FullScan entry not redacted: %q", e.Prompt)
		}
	}
	if len(scan.Result.Warnings) == 0 || scan.Result.Warnings[0] != "synthetic scan warning" {
		t.Errorf("warnings = %v", scan.Result.Warnings)
	}
	wantMax := base.Add(20 * time.Minute)
	if got := scan.MaxEntryTimestamp(); !got.Equal(wantMax) {
		t.Errorf("MaxEntryTimestamp = %v, want %v", got, wantMax)
	}
	if _, statErr := os.Stat(pending); statErr == nil {
		t.Errorf("FullScan wrote pending spool")
	}
	after, err := os.ReadFile(wmPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("FullScan modified the capture watermark")
	}

	// CommitWatermark merges the scan cursors/provider state into the existing
	// watermark (advancing the seeded conversation rather than replacing unrelated keys).
	now := base.Add(2 * time.Hour)
	if err := scan.CommitWatermark(common, now); err != nil {
		t.Fatalf("CommitWatermark: %v", err)
	}
	loaded, exists, err := LoadWatermark(common)
	if err != nil || !exists {
		t.Fatalf("LoadWatermark exists=%v err=%v", exists, err)
	}
	st := loaded.Conversations["copilot/session-scan"]
	if st.LastEntryID != "e2" || st.LastSequence != 2 || string(st.Cursor) != `{"store":"copilotcli","lastTurnIndex":9}` {
		t.Errorf("committed conversation state = %+v cursor=%s", st, st.Cursor)
	}
	if string(loaded.Providers[SourceCopilot]) != `{"db":"new"}` {
		t.Errorf("committed provider state = %s", loaded.Providers[SourceCopilot])
	}
}

func TestBackfillScanZeroTimestampAndNoOpCommitWatermark(t *testing.T) {
	if !(BackfillScan{}).MaxEntryTimestamp().IsZero() {
		t.Errorf("zero-value MaxEntryTimestamp is not zero")
	}
	common := filepath.Join(t.TempDir(), ".git")
	if err := (BackfillScan{}).CommitWatermark(common, time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("no-op CommitWatermark: %v", err)
	}
	if _, err := os.Stat(WatermarkPath(common)); !os.IsNotExist(err) {
		t.Errorf("no-op CommitWatermark created watermark (err=%v)", err)
	}

	repo, common2, pending := newCaptureRepo(t)
	provider := &scanTestProvider{}
	opts := testOptions(t, repo, common2, pending)
	opts.Providers = []Provider{provider}
	scan, err := FullScan(context.Background(), opts)
	if err != nil {
		t.Fatalf("empty FullScan: %v", err)
	}
	if !scan.MaxEntryTimestamp().IsZero() || len(scan.Entries) != 0 {
		t.Errorf("empty scan = entries %d max %v", len(scan.Entries), scan.MaxEntryTimestamp())
	}
}

func TestBoundedReasoningSuffixUTF8SafeByteTail(t *testing.T) {
	// Multi-megabyte reasoning with multi-byte runes: slicing must keep the
	// last limit runes without converting the whole input to []rune and without
	// cutting a rune at the byte boundary.
	raw := "PREFIX" + strings.Repeat("😀", 400000) + "TAIL"
	got := boundedReasoningSuffix(raw, 180)
	limit := 1024
	if !utf8.ValidString(got) {
		t.Fatalf("bounded reasoning suffix is invalid UTF-8")
	}
	runes := []rune(raw)
	if len([]rune(got)) != limit {
		t.Errorf("suffix rune count = %d, want %d", len([]rune(got)), limit)
	}
	want := string(runes[len(runes)-limit:])
	if got != want {
		t.Errorf("suffix differs from last %d runes", limit)
	}
	if !strings.HasSuffix(got, "😀TAIL") {
		t.Errorf("suffix tail marker missing: %q", got[max(0, len(got)-20):])
	}

	small := "abc " + strings.Repeat("é", 1000)
	gotSmall := boundedReasoningSuffix(small, 10)
	wantSmallRunes := []rune(small)
	limitSmall := 10*2 + 512
	if limitSmall < 1024 {
		limitSmall = 1024
	}
	if len([]rune(small)) <= limitSmall {
		if gotSmall != small {
			t.Errorf("short input was altered")
		}
	} else if gotSmall != string(wantSmallRunes[len(wantSmallRunes)-limitSmall:]) {
		t.Errorf("small-tail suffix mismatch")
	}
	if !utf8.ValidString(gotSmall) {
		t.Errorf("small suffix invalid UTF-8")
	}
	// A short input below the limit is returned unchanged.
	if boundedReasoningSuffix("short", 180) != "short" {
		t.Errorf("short raw reasoning changed")
	}
}
