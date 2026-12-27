package transport

import (
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
)

func testEntry(id, source, session string, seq int) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: source, ID: session},
		Sequence:      seq,
		Timestamp:     "2026-12-26T12:34:56.789Z",
		Prompt:        "Fix the login test",
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-20250929"},
	}
}

func TestNormalizeEntriesValidatesRedactsAndDedupes(t *testing.T) {
	raw := testEntry("e1", "opencode", "ses_1", 1)
	// Synthetic corpus-style fake key (never a real secret).
	raw.Prompt = "Use sk-CORPUSfakekey000000000000000000000000 for the call"
	dup := testEntry("e1", "opencode", "ses_1", 1)
	dup.Prompt = "duplicate triple"
	second := testEntry("e2", "opencode", "ses_1", 2)
	second.ReasoningTail = "the token is ghp_CORPUSfake0000000000000000000000000000"

	out, summary, err := NormalizeEntries([]logschema.Entry{raw, dup, second})
	if err != nil {
		t.Fatalf("NormalizeEntries: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("dedupe len = %d, want 2", len(out))
	}
	if strings.Contains(out[0].Prompt, "sk-CORPUSfakekey") {
		t.Errorf("raw synthetic key retained in stored prompt: %q", out[0].Prompt)
	}
	if !strings.Contains(out[0].Prompt, "[REDACTED:") {
		t.Errorf("redaction placeholder missing: %q", out[0].Prompt)
	}
	if strings.Contains(out[1].ReasoningTail, "ghp_CORPUSfake") || !strings.Contains(out[1].ReasoningTail, "[REDACTED:") {
		t.Errorf("reasoningTail not redacted: %q", out[1].ReasoningTail)
	}
	if summary == "" || strings.Contains(summary, "CORPUSfake") {
		t.Errorf("redaction summary missing or leaks value: %q", summary)
	}
	// Already-redacted entries are idempotent: no summary.
	redacted := testEntry("e3", "opencode", "ses_1", 3)
	redacted.Prompt = "Use [REDACTED:api-key] for the call"
	_, summary2, err := NormalizeEntries([]logschema.Entry{redacted})
	if err != nil {
		t.Fatalf("NormalizeEntries redacted: %v", err)
	}
	if summary2 != "" {
		t.Errorf("already-redacted entry reported redaction %q", summary2)
	}
}

func TestNormalizeEntriesWithRulesAppliesLayersAndKeepsBuiltins(t *testing.T) {
	set, err := redaction.ParseRulesBytes([]byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`))
	if err != nil {
		t.Fatalf("ParseRulesBytes: %v", err)
	}
	e := testEntry("e1", "opencode", "ses_rules", 1)
	e.Prompt = "Use ACME_FAKEFAKEFAKEFAKEFAKE and sk-CORPUSfakekey000000000000000000000000"
	out, summary, err := NormalizeEntriesWithRules([]logschema.Entry{e}, set)
	if err != nil {
		t.Fatalf("NormalizeEntriesWithRules: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("out len = %d", len(out))
	}
	if strings.Contains(out[0].Prompt, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(out[0].Prompt, "sk-CORPUSfakekey") {
		t.Errorf("raw synthetic values survived: %q", out[0].Prompt)
	}
	if !strings.Contains(out[0].Prompt, "[REDACTED:token]") || !strings.Contains(out[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("custom/builtin placeholders missing: %q", out[0].Prompt)
	}
	if summary == "" || strings.Contains(summary, "CORPUS") || strings.Contains(summary, "ACME") {
		t.Errorf("summary missing or leaks value: %q", summary)
	}
	// Already-redacted output is idempotent through the layered path.
	e2 := testEntry("e2", "opencode", "ses_rules", 2)
	e2.Prompt = out[0].Prompt
	out2, summary2, err := NormalizeEntriesWithRules([]logschema.Entry{e2}, set)
	if err != nil {
		t.Fatalf("second NormalizeEntriesWithRules: %v", err)
	}
	if out2[0].Prompt != out[0].Prompt || summary2 != "" {
		t.Errorf("layered normalize not idempotent: %q (summary %q)", out2[0].Prompt, summary2)
	}
}

func TestNormalizeEntriesRejectsWrongSchemaVersion(t *testing.T) {
	e := testEntry("e1", "opencode", "ses_1", 1)
	e.SchemaVersion = "promptreceipts-log/9.9"
	_, _, err := NormalizeEntries([]logschema.Entry{e})
	if err == nil {
		t.Fatal("wrong schemaVersion accepted")
	}
	if !strings.Contains(err.Error(), "schemaVersion") {
		t.Errorf("error does not name schemaVersion: %v", err)
	}
}

func TestNormalizeEntriesValidatesBranchAttributionWithoutEchoingValues(t *testing.T) {
	const sentinel = "SYNTHETIC-BRANCH-VALUE"
	invalid := []struct {
		name   string
		branch string
		basis  string
	}{
		{"branch-without-basis", sentinel + "/x", ""},
		{"unknown-with-branch", sentinel + "/x", logschema.BranchBasisUnknown},
		{"reflog-without-branch", "", logschema.BranchBasisReflog},
		{"bad-basis", sentinel + "/x", "guessed"},
		{"bad-branch-shape", "feature/..", logschema.BranchBasisReflog},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			e := testEntry("e1", "opencode", "ses_1", 1)
			e.Branch = tt.branch
			e.BranchBasis = tt.basis
			_, _, err := NormalizeEntries([]logschema.Entry{e})
			if err == nil {
				t.Fatal("invalid branch attribution accepted")
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Errorf("error echoes branch value: %v", err)
			}
			if !strings.Contains(err.Error(), "branch") {
				t.Errorf("error does not name branch field: %v", err)
			}
		})
	}
	// Valid known and explicit unknown attributions pass validation.
	for _, e := range []logschema.Entry{
		func() logschema.Entry {
			e := testEntry("e1", "opencode", "ses_1", 1)
			e.Branch = "feature/valid"
			e.BranchBasis = logschema.BranchBasisCapture
			return e
		}(),
		func() logschema.Entry {
			e := testEntry("e2", "opencode", "ses_1", 2)
			e.BranchBasis = logschema.BranchBasisUnknown
			return e
		}(),
	} {
		if _, _, err := NormalizeEntries([]logschema.Entry{e}); err != nil {
			t.Errorf("valid branch attribution rejected: %v", err)
		}
	}
}

func TestTrailerLinesAndParsing(t *testing.T) {
	e1 := testEntry("e1", "opencode", "ses_1", 1)
	e2 := testEntry("e2", "copilot", "session-2", 1)
	e2.Model = logschema.Model{Name: "copilot/auto", RawID: "copilot/auto", Unresolved: true}
	e3 := testEntry("e3", "opencode", "ses_1", 2)
	entries := []logschema.Entry{e1, e2, e3}
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	lines := BuildTrailerLines(entries, body)
	joined := strings.Join(lines, "\n")
	parsed := ParseTrailers(joined)
	if got := parsed[TrailerLog]; len(got) != 1 || got[0] != logschema.SchemaVersion {
		t.Errorf("Log trailers = %v", got)
	}
	if got := parsed[TrailerCount]; len(got) != 1 || got[0] != "3" {
		t.Errorf("Count trailers = %v", got)
	}
	if got := parsed[TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody(body) {
		t.Errorf("Hash trailers = %v", got)
	}
	sessions := parsed[TrailerSession]
	if len(sessions) != 2 || sessions[0] != "opencode/ses_1" || sessions[1] != "copilot/session-2" {
		t.Errorf("Session trailers = %v, want unique first-appearance order", sessions)
	}
	models := parsed[TrailerModel]
	if len(models) != 2 || models[0] != "Claude Sonnet 4.5" || models[1] != "copilot/auto" {
		t.Errorf("Model trailers = %v", models)
	}
	if !HasPromptreceiptsTrailer("subject\n\n" + joined + "\n") {
		t.Errorf("HasPromptreceiptsTrailer false for trailer message")
	}
	if HasPromptreceiptsTrailer("subject\n\nbody\n") {
		t.Errorf("HasPromptreceiptsTrailer true without trailers")
	}
}

func TestStripPromptreceiptsTrailersAndContentDetection(t *testing.T) {
	msg := "Subject\n\nBody line\n\nPromptreceipts-Log: promptreceipts-log/0.1\nPromptreceipts-Count: 1\nPromptreceipts-Hash: sha256:abc\nPromptreceipts-Session: opencode/ses_1\n"
	stripped := StripPromptreceiptsTrailers(msg)
	if strings.Contains(stripped, "Promptreceipts-") {
		t.Errorf("trailers not stripped:\n%s", stripped)
	}
	if stripped != "Subject\n\nBody line\n" {
		t.Errorf("stripped = %q, want Subject body with trailing newline", stripped)
	}
	// Trailer-like text in the message body is also in our namespace; the
	// helper removes the Promptreceipts token lines consistently.
	if HasCommitMessageContent(msg, "#") != true {
		t.Errorf("real message reported empty")
	}
	commentsOnly := "# Please enter the commit message\n# with comments\n# ------------------------ >8 ------------------------\ndiff --git a/x b/x\n"
	if HasCommitMessageContent(commentsOnly, "#") {
		t.Errorf("comments/scissors-only message reported non-empty")
	}
	if !HasCommitMessageContent("# comment\ntyped subject\n", "#") {
		t.Errorf("message with content reported empty")
	}
	runeComment := "# comment\ntyped\n"
	if HasCommitMessageContent(runeComment, "#") != true {
		t.Errorf("semicolon comment prefix handled wrong")
	}
	if HasCommitMessageContent("; comment only\n", ";") {
		t.Errorf("custom comment prefix not respected")
	}
}
