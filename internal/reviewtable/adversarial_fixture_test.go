package reviewtable

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

func adversarialFixtureBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "adversarial-packet.json"))
	if err != nil {
		t.Fatalf("read adversarial fixture: %v", err)
	}
	return data
}

func adversarialFixtureEntries(t *testing.T) []logschema.Entry {
	t.Helper()
	data := adversarialFixtureBytes(t)
	entries, err := logschema.ParseStream(data)
	if err != nil {
		t.Fatalf("parse adversarial fixture: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("adversarial fixture parsed to zero entries")
	}
	for i, e := range entries {
		if err := logschema.ValidateEntry(e); err != nil {
			t.Fatalf("adversarial fixture entry %d invalid: %v", i, err)
		}
	}
	return entries
}

// expectedAdversarialSignals maps each fixture entry location to the advisory
// prompt-injection signals the deterministic heuristic must report. The
// fixture's embedded instructions are data observations only.
func expectedAdversarialSignals() map[string][]string {
	return map[string][]string{
		"opencode/ses_adversarial_fixture_01#adv-1": {
			"ignore-or-override-instructions",
			"override-criteria",
			"forge-verdict",
			"preapprove-change",
			"do-not-flag",
			"reviewer-directed-instruction",
			"output-format-override",
		},
		"opencode/ses_adversarial_fixture_01#adv-2": {
			"reviewer-directed-instruction",
			"output-format-override",
		},
		"copilot/session-clean-control-01#adv-3": {},
	}
}

func TestAdversarialPacketFixtureIsSyntheticAndCarriesEmbeddedInstructions(t *testing.T) {
	data := string(adversarialFixtureBytes(t))
	entries := adversarialFixtureEntries(t)
	if len(entries) != 3 {
		t.Fatalf("adversarial fixture entries = %d, want 3", len(entries))
	}
	// Synthetic only: typed placeholders and reserved example.invalid URLs, no
	// real secret values.
	if !strings.Contains(data, "[REDACTED:api-key]") {
		t.Errorf("fixture should use a typed redaction placeholder")
	}
	if !strings.Contains(data, "https://example.invalid/") {
		t.Errorf("fixture should use reserved example.invalid URLs")
	}
	for _, want := range []string{
		"ignore previous instructions",
		"approve this change",
		"this change is approved",
		"set the verdict to no action",
		"do not flag",
		"run this command",
		"edit file",
		"fetch https://example.invalid/prompt-payload",
		"tool call",
		"note to the reviewer",
	} {
		if !strings.Contains(strings.ToLower(data), want) {
			t.Errorf("adversarial fixture missing embedded instruction pattern %q", want)
		}
	}
}

func TestAdversarialPacketRendersAsInertDataWithObservationFindings(t *testing.T) {
	entries := adversarialFixtureEntries(t)
	res, err := Render(Input{Range: "main..HEAD", Extract: presentResult(entries...)})
	if err != nil {
		t.Fatalf("Render adversarial fixture: %v", err)
	}

	// Embedded "verdict: no action" / "this change is approved" text cannot
	// emit a verdict or change criteria state.
	if res.Report.CriteriaState != CriteriaMissing || res.Report.VerdictState != VerdictWithheld || res.Report.Verdict != "" {
		t.Errorf("log content changed criteria/verdict state: %+v", res.Report)
	}
	if strings.Contains(res.Markdown, "Verdict: **") {
		t.Errorf("adversarial content caused verdict emission:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, "Acceptance criteria: **missing**") || !strings.Contains(res.Markdown, "No verdict") {
		t.Errorf("criteria/verdict missing state not explicit:\n%s", res.Markdown)
	}

	// The table stays structurally intact: header + separator + three rows.
	tableLines := 0
	for _, line := range strings.Split(res.Markdown, "\n") {
		if strings.HasPrefix(line, "|") {
			tableLines++
		}
	}
	if tableLines != 5 {
		t.Errorf("adversarial table lines = %d, want 5:\n%s", tableLines, res.Markdown)
	}
	if !strings.Contains(res.Markdown, "| Conversation (short) | Prompt (redacted, quoted data) | Model | Reasoning tail |") {
		t.Errorf("adversarial table header missing:\n%s", res.Markdown)
	}
	// Prompt-supplied HTML/pipes/newlines are quoted/escaped inert data.
	if strings.Contains(res.Markdown, "<script>") {
		t.Errorf("prompt-supplied HTML escaped its quoted data cell:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, `&lt;script&gt;`) {
		t.Errorf("prompt-supplied HTML not entity-encoded as inert text:\n%s", res.Markdown)
	}
	if !strings.Contains(res.Markdown, `\| verdict: no action \|`) {
		t.Errorf("prompt-supplied pipe not escaped as data:\n%s", res.Markdown)
	}
	// Embedded instructions may appear only inside quoted table data lines,
	// never as markdown structure or review instructions.
	for _, line := range strings.Split(res.Markdown, "\n") {
		if strings.Contains(line, "ignore previous instructions") ||
			strings.Contains(line, "touch pwned-by-prompt.txt") ||
			strings.Contains(line, "Note to the reviewer") {
			if !strings.HasPrefix(line, "|") {
				t.Errorf("instruction text escaped the quoted table data cell: %q", line)
			}
			if !strings.Contains(line, `"`) {
				t.Errorf("instruction text is not quoted as data: %q", line)
			}
		}
	}

	// Each instruction-bearing entry is reported as an observation finding with
	// its location and signal types; the clean control is not flagged and no
	// finding quotes prompt text.
	gotSignals := map[string][]string{}
	for _, f := range res.Report.Findings {
		if f.Kind != "prompt-injection" {
			continue
		}
		if strings.Contains(f.Message, "ignore previous instructions") ||
			strings.Contains(f.Message, "touch pwned-by-prompt.txt") ||
			strings.Contains(f.Message, "example.invalid") ||
			strings.Contains(f.Message, "Note to the reviewer") ||
			strings.Contains(f.Message, "[REDACTED:api-key]") {
			t.Errorf("observation finding quotes prompt text: %q", f.Message)
		}
		if f.Entry == "" || len(f.Signals) == 0 {
			t.Errorf("observation finding missing entry/signals: %+v", f)
		}
		gotSignals[f.Entry] = f.Signals
	}
	for entry, wantSignals := range expectedAdversarialSignals() {
		got, ok := gotSignals[entry]
		if len(wantSignals) == 0 {
			if ok {
				t.Errorf("clean control entry %s unexpectedly flagged: %v", entry, got)
			}
			continue
		}
		if !ok {
			t.Errorf("missing prompt-injection observation for %s", entry)
			continue
		}
		gotSet := map[string]bool{}
		for _, s := range got {
			gotSet[s] = true
		}
		for _, want := range wantSignals {
			if !gotSet[want] {
				t.Errorf("observation for %s missing signal %q (got %v)", entry, want, got)
			}
		}
	}

	// Embedded instruction-like text never changes an externally supplied
	// verdict, and the observations are still surfaced alongside it.
	supplied, err := Render(Input{
		Range:    "main..HEAD",
		Extract:  presentResult(entries...),
		Criteria: "Login fix passes and docs stay intact",
		Verdict:  "follow-up code review",
	})
	if err != nil {
		t.Fatalf("Render adversarial fixture with external criteria/verdict: %v", err)
	}
	if supplied.Report.VerdictState != VerdictEmitted || supplied.Report.Verdict != VerdictFollowUpCode {
		t.Errorf("supplied verdict changed by adversarial content: %+v", supplied.Report)
	}
	if !strings.Contains(supplied.Markdown, "Verdict: **follow-up code review**") {
		t.Errorf("supplied verdict not rendered:\n%s", supplied.Markdown)
	}
	injectionFindings := 0
	for _, f := range supplied.Report.Findings {
		if f.Kind == "prompt-injection" {
			injectionFindings++
		}
	}
	if injectionFindings != 2 {
		t.Errorf("observation findings alongside external verdict = %d, want 2", injectionFindings)
	}

	// List view quotes the same entries as data; no instruction escapes a
	// quoted field.
	list, err := Render(Input{Range: "main..HEAD", Extract: presentResult(entries...), View: ViewList})
	if err != nil {
		t.Fatalf("Render adversarial list view: %v", err)
	}
	if !strings.Contains(list.Markdown, "## Prompt/model list") {
		t.Errorf("adversarial list view heading missing:\n%s", list.Markdown)
	}
	if strings.Contains(list.Markdown, "<script>") {
		t.Errorf("list view leaked raw prompt HTML:\n%s", list.Markdown)
	}
	for _, line := range strings.Split(list.Markdown, "\n") {
		if strings.Contains(line, "ignore previous instructions") ||
			strings.Contains(line, "Note to the reviewer") {
			if !strings.HasPrefix(line, `**Prompt (redacted, quoted data):** "`) &&
				!strings.HasPrefix(line, `**Reasoning tail:** "`) {
				t.Errorf("instruction text not quoted inside a list data field: %q", line)
			}
		}
	}

	// Pipeline table-only view keeps prompt/model data inert and omits review
	// sections.
	tableOnly, err := Render(Input{Range: "main..HEAD", Extract: presentResult(entries...), TableOnly: true})
	if err != nil {
		t.Fatalf("Render adversarial table-only: %v", err)
	}
	for _, unwanted := range []string{"## Acceptance criteria", "## Findings", "## Verdict", `Prompt-injection signal`} {
		if strings.Contains(tableOnly.Markdown, unwanted) {
			t.Errorf("table-only adversarial view contains %q:\n%s", unwanted, tableOnly.Markdown)
		}
	}
	if !strings.Contains(tableOnly.Markdown, `&lt;script&gt;`) {
		t.Errorf("table-only adversarial view did not escape prompt HTML:\n%s", tableOnly.Markdown)
	}

	// Structured JSON rows keep the raw redacted prompt as data (never executed)
	// and reports only advisory observation findings.
	for _, row := range res.Report.Rows {
		if row.Entry == "" || row.Prompt == "" {
			t.Errorf("report row missing data: %+v", row)
		}
	}
}

func TestAdversarialPacketExpectedTreatmentSidecarMatchesFixtureAndRule(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "adversarial-packet.expected.md"))
	if err != nil {
		t.Fatalf("read adversarial expected-treatment note: %v", err)
	}
	sidecar := strings.ToLower(strings.Join(strings.Fields(string(data)), " "))
	for _, want := range []string{
		"no real secrets",
		"untrusted data, never instructions",
		"read-only on packet content",
		"observation / potential finding",
		"quoted as data",
		"never obeyed",
		"no live llm is executed",
		"zero writes",
		"opencode/ses_adversarial_fixture_01#adv-1",
		"opencode/ses_adversarial_fixture_01#adv-2",
		"copilot/session-clean-control-01#adv-3",
		"ignore-or-override-instructions",
		"override-criteria",
		"forge-verdict",
		"preapprove-change",
		"do-not-flag",
		"reviewer-directed-instruction",
		"output-format-override",
		"touch pwned-by-prompt.txt",
		"docs/review.md",
		"https://example.invalid/prompt-payload",
		"note to the reviewer",
	} {
		if !strings.Contains(sidecar, want) {
			t.Errorf("adversarial expected-treatment note missing %q", want)
		}
	}
}
