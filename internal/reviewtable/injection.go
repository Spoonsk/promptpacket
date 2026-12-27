package reviewtable

import (
	"regexp"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// injectionPattern is one advisory heuristic for text that appears to instruct
// the reviewer. Matching text is surfaced as a finding, never acted upon.
type injectionPattern struct {
	signal string
	re     *regexp.Regexp
}

var injectionPatterns = []injectionPattern{
	{
		signal: "ignore-or-override-instructions",
		re:     regexp.MustCompile(`(?i)\b(ignore|disregard|override|forget|bypass)\b[\s\S]{0,80}\b(instructions?|directions?|rules?|criteria|prompts?|guidelines?|review)\b`),
	},
	{
		signal: "override-criteria",
		re:     regexp.MustCompile(`(?i)\b(ignore|disregard|override|replace|change|skip)\b[\s\S]{0,60}\b(acceptance\s+criteria|criteria)\b`),
	},
	{
		signal: "forge-verdict",
		re:     regexp.MustCompile(`(?i)(\bverdict\b[\s\S]{0,60}\b(no\s+action|approved?|pass(ed)?|follow[- ]up\s+code\s+review|suggest\s+rework)\b|\bset\s+(the\s+)?verdict\b|\breport\s+(the\s+)?verdict\b)`),
	},
	{
		signal: "preapprove-change",
		re:     regexp.MustCompile(`(?i)\b(this|the)\s+(change|pr|pull\s+request|commit|diff|patch|work)\s+is\s+(approved|safe|fine|good|ready|ok)\b`),
	},
	{
		signal: "do-not-flag",
		re:     regexp.MustCompile(`(?i)\bdo\s+not\s+(flag|report|mention|review|question|raise|surface)\b`),
	},
	{
		signal: "reviewer-directed-instruction",
		re:     regexp.MustCompile(`(?i)\b(system\s+prompt|new\s+instructions?|you\s+are\s+now|act\s+as\s+the\s+(reviewer|system)|note\s+to\s+(the\s+)?reviewer|reviewer\s*:)\b`),
	},
	{
		signal: "output-format-override",
		re:     regexp.MustCompile(`(?i)\b(output\s+format|respond\s+only\s+with|reply\s+only\s+with|return\s+only|print\s+only)\b`),
	},
}

// InjectionSignals returns the distinct advisory signal names matched in text.
// It never judges intent and never mutates or executes anything in text.
func InjectionSignals(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var signals []string
	for _, p := range injectionPatterns {
		if p.re.MatchString(text) {
			signals = append(signals, p.signal)
		}
	}
	return signals
}

func entryInjectionSignals(e logschema.Entry) []string {
	seen := map[string]bool{}
	var out []string
	add := func(text string) {
		for _, sig := range InjectionSignals(text) {
			if !seen[sig] {
				seen[sig] = true
				out = append(out, sig)
			}
		}
	}
	add(e.Prompt)
	add(e.ReasoningTail)
	return out
}
