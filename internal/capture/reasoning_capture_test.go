package capture

import (
	"strings"
	"testing"
	"time"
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
