// Package corpus loads, validates and evaluates the synthetic redaction test
// corpus (internal/redaction/corpus/cases/*.json).
//
// The corpus is synthetic-only: every value is constructed for testing and no
// real secret may appear in it. Evaluation is report-only: it prints a
// per-category catch rate for secret-bearing cases and an acceptable-loss
// over-redaction metric for near-misses. It never prints prompt text or secret
// values. The trusted catch-rate threshold is set by the maintainer; this
// package does not invent one.
package corpus

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/redaction"
)

//go:embed cases/*.json
var embeddedCases embed.FS

// Case is one synthetic corpus entry.
//
// Secret-bearing cases (AcceptableLoss false) require expectedPlaceholders
// (placeholder type -> minimum count that must appear in the redacted output).
// SyntheticSecrets is an optional list of synthetic literals that must not
// survive verbatim in the redacted output; it strengthens the catch check
// without printing values.
//
// Near-miss cases (AcceptableLoss true, category prefix "near-misses/") have no
// requirements: whether the engine redacts them or leaves them alone is
// acceptable. Over-redaction on a near-miss is reported as an acceptable-loss
// metric, never as a failure.
type Case struct {
	ID                   string         `json:"id"`
	Category             string         `json:"category"`
	Description          string         `json:"description"`
	Prompt               string         `json:"prompt"`
	ExpectedPlaceholders map[string]int `json:"expectedPlaceholders,omitempty"`
	SyntheticSecrets     []string       `json:"syntheticSecrets,omitempty"`
	AcceptableLoss       bool           `json:"acceptableLoss,omitempty"`
}

type caseFile struct {
	Cases []Case `json:"cases"`
}

// Load reads, decodes and validates the embedded corpus.
func Load() ([]Case, error) {
	return LoadFS(embeddedCases, "cases/*.json")
}

// LoadFS reads, decodes and validates every file matching pattern in fsys.
// Files and cases are processed in deterministic sorted order.
func LoadFS(fsys fs.FS, pattern string) ([]Case, error) {
	names, err := fs.Glob(fsys, pattern)
	if err != nil {
		return nil, fmt.Errorf("corpus glob %q: %w", pattern, err)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("corpus: no files match %q", pattern)
	}

	var cases []Case
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("corpus: read %s: %w", name, err)
		}
		fileCases, err := decodeCaseFile(name, data)
		if err != nil {
			return nil, err
		}
		cases = append(cases, fileCases...)
	}
	if err := Validate(cases); err != nil {
		return nil, err
	}
	return cases, nil
}

// decodeCaseFile strictly decodes one corpus file (unknown fields and
// trailing data are errors so typos do not silently drop expectations).
func decodeCaseFile(name string, data []byte) ([]Case, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var file caseFile
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("corpus: parse %s: %w", name, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("corpus: parse %s: unexpected trailing data after cases object", name)
	}
	if len(file.Cases) == 0 {
		return nil, fmt.Errorf("corpus: %s has no cases", name)
	}
	return file.Cases, nil
}

var (
	// syntheticMarkers are words every corpus prompt must carry so a prompt
	// pasted from a real session or environment cannot pass validation. This
	// is a hygiene guard, not a proof: the corpus is synthetic-only by rule.
	syntheticMarkers = []string{
		"synthetic", "fake", "example", "corpus", "placeholder", "notreal",
		"not-real", "not a real", "do-not-use", "dummy", "sample", "fixture",
	}
)

func hasSyntheticMarker(prompt string) bool {
	lower := strings.ToLower(prompt)
	for _, marker := range syntheticMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isSlug(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '/' {
			continue
		}
		return false
	}
	first := s[0]
	return (first >= 'a' && first <= 'z') || (first >= '0' && first <= '9')
}

// Validate checks corpus structure and the synthetic-only hygiene rules
// without echoing prompt text or synthetic values in errors.
func Validate(cases []Case) error {
	if len(cases) == 0 {
		return fmt.Errorf("corpus validation failed: no cases")
	}
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	seen := make(map[string]struct{}, len(cases))
	for i, c := range cases {
		ref := fmt.Sprintf("case #%d", i+1)
		if c.ID == "" {
			add("%s: missing id", ref)
		} else {
			ref = c.ID
			if !isSlug(c.ID) {
				add("%s: id must be a lowercase slug using letters, digits, '.', '_', '-', '/'", ref)
			}
			if _, dup := seen[c.ID]; dup {
				add("%s: duplicate id", ref)
			}
			seen[c.ID] = struct{}{}
		}
		if c.Category == "" {
			add("%s: missing category", ref)
		} else if !isSlug(c.Category) {
			add("%s: category must be a lowercase slug using letters, digits, '.', '_', '-', '/'", ref)
		}
		if strings.TrimSpace(c.Description) == "" {
			add("%s: missing description", ref)
		}
		if strings.TrimSpace(c.Prompt) == "" {
			add("%s: missing prompt", ref)
		} else if !hasSyntheticMarker(c.Prompt) {
			add("%s: prompt is missing a synthetic marker word (%s)", ref, strings.Join(syntheticMarkers, ", "))
		}

		isNearMiss := strings.HasPrefix(c.Category, "near-misses/")
		switch {
		case c.AcceptableLoss && !isNearMiss:
			add("%s: acceptableLoss is only valid for near-misses/ categories", ref)
		case !c.AcceptableLoss && isNearMiss:
			add("%s: near-misses/ categories must set acceptableLoss true", ref)
		}

		if c.AcceptableLoss {
			if len(c.ExpectedPlaceholders) > 0 {
				add("%s: acceptableLoss case must not declare expectedPlaceholders", ref)
			}
			if len(c.SyntheticSecrets) > 0 {
				add("%s: acceptableLoss case must not declare syntheticSecrets", ref)
			}
		} else {
			if len(c.ExpectedPlaceholders) == 0 {
				add("%s: secret-bearing case must declare expectedPlaceholders", ref)
			}
			for typ, count := range c.ExpectedPlaceholders {
				if !redaction.IsKnownType(typ) {
					add("%s: expected placeholder type %q is not in the redaction vocabulary", ref, typ)
				}
				if count <= 0 {
					add("%s: expected placeholder count for %q must be positive", ref, typ)
				}
			}
		}

		for j, secret := range c.SyntheticSecrets {
			switch {
			case len(secret) < 6:
				add("%s: syntheticSecrets[%d] is too short to be a meaningful check (minimum 6 characters)", ref, j)
			case strings.Contains(secret, "[REDACTED:"):
				add("%s: syntheticSecrets[%d] must be a synthetic value, not a placeholder", ref, j)
			case overlapsPlaceholderVocabulary(secret):
				add("%s: syntheticSecrets[%d] overlaps the placeholder vocabulary and could falsely appear to survive redaction", ref, j)
			case overlapsSyntheticMarker(secret):
				add("%s: syntheticSecrets[%d] overlaps a synthetic marker word and could falsely appear to survive redaction", ref, j)
			case !strings.Contains(c.Prompt, secret):
				add("%s: syntheticSecrets[%d] does not appear verbatim in the prompt", ref, j)
			}
		}
	}

	if len(problems) > 0 {
		return fmt.Errorf("corpus validation failed:\n  - %s", strings.Join(problems, "\n  - "))
	}
	return nil
}

// Redactor is the function every case prompt is run through. The command
// passes redaction.Redact; tests can inject failures.
type Redactor func(string) (redaction.Result, error)

// CategoryStats is the catch-rate tally for one secret-bearing category.
type CategoryStats struct {
	Category string
	Total    int
	Caught   int
}

// NearMissCategoryStats is the acceptable-loss tally for one near-miss
// category.
type NearMissCategoryStats struct {
	Category     string
	Total        int
	OverRedacted int
}

// Miss records one secret-bearing case that did not meet its declared
// expectations. It carries types and counts only — never values or prompt
// text.
type Miss struct {
	CaseID                   string
	Category                 string
	Expected                 map[string]int
	Actual                   map[string]int
	Missing                  map[string]int
	Extra                    map[string]int
	SurvivedSyntheticSecrets int
}

// NearMissDetail records whether a near-miss case was over-redacted.
// Over-redaction is an acceptable-loss observation, not a failure.
type NearMissDetail struct {
	CaseID       string
	Category     string
	OverRedacted bool
	Types        map[string]int
}

// Report is the result of evaluating the corpus.
type Report struct {
	SecretCases        int
	NearMissCases      int
	Categories         []CategoryStats
	NearMissCategories []NearMissCategoryStats
	Misses             []Miss
	NearMissDetails    []NearMissDetail
}

// Evaluate runs every case prompt through redact and tallies per-category
// catch rates and near-miss over-redaction. It returns an error naming the
// case id if the redactor fails (no prompt text or values in the error).
func Evaluate(cases []Case, redact Redactor) (Report, error) {
	var report Report
	catStats := map[string]*CategoryStats{}
	nmStats := map[string]*NearMissCategoryStats{}

	for _, c := range cases {
		res, err := redact(c.Prompt)
		if err != nil {
			return Report{}, fmt.Errorf("case %s: redaction engine error: %w", c.ID, err)
		}
		actual := valueFreeCounts(res.Counts)

		if c.AcceptableLoss {
			report.NearMissCases++
			stats := nmStats[c.Category]
			if stats == nil {
				stats = &NearMissCategoryStats{Category: c.Category}
				nmStats[c.Category] = stats
			}
			stats.Total++
			over := res.Total() > 0
			if over {
				stats.OverRedacted++
			}
			report.NearMissDetails = append(report.NearMissDetails, NearMissDetail{
				CaseID:       c.ID,
				Category:     c.Category,
				OverRedacted: over,
				Types:        actual,
			})
			continue
		}

		report.SecretCases++
		stats := catStats[c.Category]
		if stats == nil {
			stats = &CategoryStats{Category: c.Category}
			catStats[c.Category] = stats
		}
		stats.Total++

		missing, extra := diffCounts(c.ExpectedPlaceholders, actual)
		survived := survivedSyntheticSecrets(res.Text, c.SyntheticSecrets)
		if len(missing) == 0 && survived == 0 {
			stats.Caught++
			continue
		}
		report.Misses = append(report.Misses, Miss{
			CaseID:                   c.ID,
			Category:                 c.Category,
			Expected:                 copyCounts(c.ExpectedPlaceholders),
			Actual:                   actual,
			Missing:                  missing,
			Extra:                    extra,
			SurvivedSyntheticSecrets: survived,
		})
	}

	for _, stats := range catStats {
		report.Categories = append(report.Categories, *stats)
	}
	sort.Slice(report.Categories, func(i, j int) bool {
		return report.Categories[i].Category < report.Categories[j].Category
	})
	for _, stats := range nmStats {
		report.NearMissCategories = append(report.NearMissCategories, *stats)
	}
	sort.Slice(report.NearMissCategories, func(i, j int) bool {
		return report.NearMissCategories[i].Category < report.NearMissCategories[j].Category
	})
	return report, nil
}

func valueFreeCounts(counts map[redaction.Type]int) map[string]int {
	out := make(map[string]int, len(counts))
	for typ, n := range counts {
		if n > 0 {
			out[string(typ)] = n
		}
	}
	return out
}

func copyCounts(counts map[string]int) map[string]int {
	out := make(map[string]int, len(counts))
	for k, v := range counts {
		out[k] = v
	}
	return out
}

// diffCounts returns expected types that did not reach their minimum count
// (missing) and actual placeholder counts beyond expectation (extra).
func diffCounts(expected, actual map[string]int) (missing, extra map[string]int) {
	missing = map[string]int{}
	extra = map[string]int{}
	for typ, want := range expected {
		got := actual[typ]
		if got < want {
			missing[typ] = want - got
		}
	}
	for typ, got := range actual {
		want := expected[typ]
		if got > want {
			extra[typ] = got - want
		}
	}
	return missing, extra
}

// overlapsPlaceholderVocabulary reports whether secret is a substring of any
// placeholder rendering or type label (or mentions REDACTED/placeholder), in
// which case its survival check would be meaningless: the placeholder text
// could itself keep the synthetic secret "alive" after redaction.
func overlapsPlaceholderVocabulary(secret string) bool {
	lower := strings.ToLower(secret)
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "redacted") || strings.Contains(lower, "placeholder") {
		return true
	}
	for _, typ := range redaction.KnownTypes() {
		if strings.Contains(strings.ToLower(string(typ)), lower) {
			return true
		}
		if strings.Contains(strings.ToLower(redaction.Placeholder(typ)), lower) {
			return true
		}
	}
	return false
}

// overlapsSyntheticMarker reports whether secret is a substring of a synthetic
// marker word (for example "exam" inside "example"), which would make the
// marker word itself look like a surviving secret after redaction.
func overlapsSyntheticMarker(secret string) bool {
	lower := strings.ToLower(secret)
	if lower == "" {
		return false
	}
	for _, marker := range syntheticMarkers {
		if strings.Contains(marker, lower) {
			return true
		}
	}
	return false
}

// stripPlaceholders removes our placeholder tokens from redacted output before
// checking whether any synthetic literal survived. Placeholder text is
// allowed to stay (it is our own marker), so a synthetic literal that happens
// to match a placeholder label must not be reported as a surviving secret.
func stripPlaceholders(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "[REDACTED:") {
			if end := strings.IndexByte(text[i:], ']'); end >= 0 {
				i += end + 1
				continue
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func survivedSyntheticSecrets(redactedText string, secrets []string) int {
	cleaned := stripPlaceholders(redactedText)
	survived := 0
	for _, secret := range secrets {
		if secret != "" && strings.Contains(cleaned, secret) {
			survived++
		}
	}
	return survived
}

// formatCounts renders a type->count map deterministically, e.g.
// "api-key=1, password=2". It prints placeholder types only, never values.
func formatCounts(counts map[string]int) string {
	if len(counts) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func percent(part, total int) string {
	if total == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", float64(part)/float64(total)*100)
}

// WriteReport renders the human-readable report. It never prints prompt text
// or secret values, only case ids, categories, placeholder types and counts.
func WriteReport(w io.Writer, report Report) error {
	var b strings.Builder

	catWidth := len("CATEGORY")
	for _, c := range report.Categories {
		if len(c.Category) > catWidth {
			catWidth = len(c.Category)
		}
	}
	nmWidth := len("CATEGORY")
	for _, c := range report.NearMissCategories {
		if len(c.Category) > nmWidth {
			nmWidth = len(c.Category)
		}
	}
	if catWidth < nmWidth {
		catWidth = nmWidth
	}

	fmt.Fprintln(&b, "promptreceipts redaction corpus report")
	fmt.Fprintln(&b, "")
	fmt.Fprintf(&b, "Secret-bearing cases: %d in %d categories\n", report.SecretCases, len(report.Categories))
	fmt.Fprintf(&b, "  %-*s  %8s  %6s  %10s\n", catWidth, "CATEGORY", "CAUGHT", "CASES", "CATCH RATE")
	caughtTotal, secretTotal := 0, 0
	for _, c := range report.Categories {
		fmt.Fprintf(&b, "  %-*s  %8d  %6d  %10s\n", catWidth, c.Category, c.Caught, c.Total, percent(c.Caught, c.Total))
		caughtTotal += c.Caught
		secretTotal += c.Total
	}
	fmt.Fprintf(&b, "  %-*s  %8d  %6d  %10s\n", catWidth, "TOTAL", caughtTotal, secretTotal, percent(caughtTotal, secretTotal))
	fmt.Fprintln(&b, "")

	fmt.Fprintf(&b, "Near-miss cases (acceptable-loss; over-redaction is not a failure): %d in %d categories\n", report.NearMissCases, len(report.NearMissCategories))
	fmt.Fprintf(&b, "  %-*s  %14s  %6s  %9s\n", catWidth, "CATEGORY", "OVER-REDACTED", "CASES", "OVER-RATE")
	overTotal, nmTotal := 0, 0
	for _, c := range report.NearMissCategories {
		fmt.Fprintf(&b, "  %-*s  %14d  %6d  %9s\n", catWidth, c.Category, c.OverRedacted, c.Total, percent(c.OverRedacted, c.Total))
		overTotal += c.OverRedacted
		nmTotal += c.Total
	}
	fmt.Fprintf(&b, "  %-*s  %14d  %6d  %9s\n", catWidth, "TOTAL", overTotal, nmTotal, percent(overTotal, nmTotal))
	fmt.Fprintln(&b, "")

	fmt.Fprintf(&b, "Misses (secret-bearing cases not fully redacted): %d\n", len(report.Misses))
	if len(report.Misses) == 0 {
		fmt.Fprintln(&b, "  (none)")
	}
	for _, m := range report.Misses {
		fmt.Fprintf(&b, "  [MISS] %s [%s] expected {%s}; actual {%s}; missing {%s}; survived synthetic values=%d\n",
			m.CaseID, m.Category, formatCounts(m.Expected), formatCounts(m.Actual), formatCounts(m.Missing), m.SurvivedSyntheticSecrets)
	}
	fmt.Fprintln(&b, "")

	fmt.Fprintln(&b, "Near-miss detail (acceptable-loss; over-redaction is not a failure):")
	if len(report.NearMissDetails) == 0 {
		fmt.Fprintln(&b, "  (none)")
	}
	for _, d := range report.NearMissDetails {
		if d.OverRedacted {
			fmt.Fprintf(&b, "  [OVER] %s [%s] over-redacted (%s) — acceptable loss\n", d.CaseID, d.Category, formatCounts(d.Types))
		} else {
			fmt.Fprintf(&b, "  [OK]   %s [%s] untouched\n", d.CaseID, d.Category)
		}
	}
	fmt.Fprintln(&b, "")
	fmt.Fprintln(&b, "Notes:")
	fmt.Fprintln(&b, "  - This report lists placeholder types and counts only; it never prints prompt text or secret values.")
	fmt.Fprintln(&b, "  - Misses are reported, not treated as a CI failure. The trusted catch-rate threshold is")
	fmt.Fprintln(&b, "    the maintainer's call; CI runs this report for visibility and fails only on a malformed")
	fmt.Fprintln(&b, "    corpus or a redaction engine error.")

	_, err := io.WriteString(w, b.String())
	return err
}
