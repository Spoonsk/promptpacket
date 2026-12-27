package reviewtable

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// TestReadmeSampleTableMatchesRenderer keeps the README sample table in sync
// with the real renderer output and checks that its markdown rows render as a
// table on GitHub (consistent unescaped pipe counts, synthetic placeholders
// only).
func TestReadmeSampleTableMatchesRenderer(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	readme := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.Contains(readme, "### Sample review table") {
		t.Fatalf("README.md is missing the Sample review table section")
	}

	e1 := testEntry("copilot", "session-sample-a1b2c3d4e5", "request-1", 1,
		"Update the dashboard layout, then read API_KEY=[REDACTED:api-key].",
		logschema.Model{Name: "copilot/auto", RawID: "copilot/auto", Unresolved: true})
	e2 := testEntry("opencode", "ses_sample_3f9a2c7d81b4e6", "prompt-1", 1,
		"Fix the failing login migration test. Connect to the staging database at [REDACTED:connection-string] and check /health.",
		logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-synthetic"})
	e2.ReasoningEffort = "high"

	res, err := Render(Input{Range: "main..HEAD", Extract: presentResult(e1, e2)})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	var tableLines []string
	for _, line := range strings.Split(res.Markdown, "\n") {
		if strings.HasPrefix(line, "|") {
			tableLines = append(tableLines, line)
		}
	}
	if len(tableLines) != 4 {
		t.Fatalf("rendered table has %d lines, want 4:\n%s", len(tableLines), res.Markdown)
	}
	for _, line := range tableLines {
		if !strings.Contains(readme, line+"\n") {
			t.Errorf("README.md sample table is out of sync with reviewtable output; missing line:\n%s", line)
		}
		if got := unescapedPipeCount(line); got != 4 {
			t.Errorf("README sample table line has %d unescaped pipes, want 4: %q", got, line)
		}
	}
	for _, want := range []string{
		"Acceptance criteria: **missing** — no externally supplied criteria were provided. No verdict; prompt review never invents criteria from the prompt log or PR description.",
		"No verdict — acceptance criteria missing. Prompt review never invents criteria.",
		"[REDACTED:api-key]",
		"[REDACTED:connection-string]",
		"| copilot/auto (unresolved) |",
		"| Claude Sonnet 4.5 (high) |",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("README.md sample is missing %q", want)
		}
	}
	if strings.Contains(readme, "SYNTHETIC_fake") || strings.Contains(readme, "postgres://") {
		t.Errorf("README.md sample must contain synthetic placeholders only, not raw fixture values")
	}
}

func unescapedPipeCount(line string) int {
	n := 0
	for i := 0; i < len(line); i++ {
		if line[i] == '|' && (i == 0 || line[i-1] != '\\') {
			n++
		}
	}
	return n
}
