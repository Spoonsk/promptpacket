package capture

import (
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/config"
)

func TestMapPromptEntryOmitReasoningTailSkipsReasoningRedaction(t *testing.T) {
	fixedNow := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	const syntheticSecret = "sk-REASONINGsyntheticSecret123456"
	rec := PromptRecord{
		Source:         SourceClaudeCode,
		ConversationID: "ses_reason_toggle",
		EntryID:        "entry-1",
		Sequence:       1,
		Timestamp:      fixedNow,
		Prompt:         "Synthetic prompt with reasoning toggle",
		Model:          "claude-sonnet-4-5-20250929",
		Reasoning:      "lead reasoning " + syntheticSecret + " final reasoning tail marker",
		PromptOrigin:   PromptOriginHuman,
	}

	// Default zero Options.OmitReasoningTail keeps existing behavior: the
	// reasoning tail is redacted and retained.
	kept, ok, keptCounts, err := mapPromptEntry(rec, nil, Options{ReasoningTailLength: 180, Now: fixedNow})
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry default = ok %v err %v", ok, err)
	}
	if kept.ReasoningTail == "" || !strings.Contains(kept.ReasoningTail, "[REDACTED:api-key]") || !strings.Contains(kept.ReasoningTail, "final reasoning tail marker") {
		t.Errorf("default reasoningTail = %q", kept.ReasoningTail)
	}
	if strings.Contains(kept.ReasoningTail, syntheticSecret) {
		t.Errorf("default reasoningTail leaked secret: %q", kept.ReasoningTail)
	}
	if keptCounts["api-key"] == 0 {
		t.Errorf("default reasoning redaction counts = %v, want api-key count", keptCounts)
	}

	// reasoningTailCapture false: reasoning redaction/truncation is skipped
	// entirely and reasoningTail is omitted.
	omitted, ok, omittedCounts, err := mapPromptEntry(rec, nil, Options{ReasoningTailLength: 180, OmitReasoningTail: true, Now: fixedNow})
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry omitted = ok %v err %v", ok, err)
	}
	if omitted.ReasoningTail != "" {
		t.Errorf("omitted reasoningTail = %q, want empty", omitted.ReasoningTail)
	}
	if omittedCounts["api-key"] != 0 {
		t.Errorf("omitted reasoning redaction counts = %v, want no reasoning redaction", omittedCounts)
	}
	if !strings.Contains(omitted.Prompt, "Synthetic prompt with reasoning toggle") {
		t.Errorf("omitted entry prompt = %q", omitted.Prompt)
	}
}

func TestMapPromptEntryDefaultCaptureLength2000WordBoundary(t *testing.T) {
	fixedNow := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	rec := PromptRecord{
		Source:         SourceClaudeCode,
		ConversationID: "ses_reason_default",
		EntryID:        "entry-1",
		Sequence:       1,
		Timestamp:      fixedNow,
		Prompt:         "Synthetic prompt for default capture length",
		Model:          "claude-sonnet-4-5-20250929",
		// 400 six-rune words = 2400 runes.
		Reasoning:    strings.Repeat("alpha ", 400),
		PromptOrigin: PromptOriginHuman,
	}
	// The built-in capture default is 2000 characters. The last-2000-rune
	// window starts inside an "alpha" word, so the cut advances to the next
	// word start (1998 runes: 333 complete words).
	defaultLength := config.DefaultInt(config.SettingReasoningTailLength)
	if defaultLength != 2000 {
		t.Fatalf("default reasoningTailLength = %d, want 2000", defaultLength)
	}
	kept, ok, _, err := mapPromptEntry(rec, nil, Options{ReasoningTailLength: defaultLength, Now: fixedNow})
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry default = ok %v err %v", ok, err)
	}
	want := strings.Repeat("alpha ", 333)
	if kept.ReasoningTail != want {
		t.Errorf("default 2000 reasoningTail = %d runes (%q...), want 1998 runes at word boundary", len([]rune(kept.ReasoningTail)), kept.ReasoningTail)
	}
	if len([]rune(kept.ReasoningTail)) > 2000 {
		t.Errorf("default 2000 reasoningTail runes = %d, exceeds budget", len([]rune(kept.ReasoningTail)))
	}

	// Explicit fixed 180 remains available; 180 aligns with the "alpha "
	// word boundary here (30 complete words).
	fixed, ok, _, err := mapPromptEntry(rec, nil, Options{ReasoningTailLength: 180, Now: fixedNow})
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry fixed 180 = ok %v err %v", ok, err)
	}
	if fixed.ReasoningTail != strings.Repeat("alpha ", 30) {
		t.Errorf("fixed 180 reasoningTail = %q, want 180 runes", fixed.ReasoningTail)
	}
}

func TestMapPromptEntryLongUnbrokenTokenTrailingNewlineKeepsUsefulTail(t *testing.T) {
	fixedNow := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	rec := PromptRecord{
		Source:         SourceClaudeCode,
		ConversationID: "ses_reason_unbroken",
		EntryID:        "entry-1",
		Sequence:       1,
		Timestamp:      fixedNow,
		Prompt:         "Synthetic prompt with unbroken reasoning token",
		Model:          "claude-sonnet-4-5-20250929",
		Reasoning:      strings.Repeat("z", 2500) + "\n",
		PromptOrigin:   PromptOriginHuman,
	}
	kept, ok, _, err := mapPromptEntry(rec, nil, Options{ReasoningTailLength: 2000, Now: fixedNow})
	if err != nil || !ok {
		t.Fatalf("mapPromptEntry unbroken token = ok %v err %v", ok, err)
	}
	if strings.TrimSpace(kept.ReasoningTail) == "" || len([]rune(kept.ReasoningTail)) != 2000 {
		t.Errorf("unbroken token with trailing newline reasoningTail len=%d, want useful 2000-rune tail", len([]rune(kept.ReasoningTail)))
	}
	if strings.TrimSpace(kept.ReasoningTail) != strings.Repeat("z", 1999) {
		t.Errorf("unbroken token reasoningTail trimmed = %d runes, want 1999 z runes", len([]rune(strings.TrimSpace(kept.ReasoningTail))))
	}
}
