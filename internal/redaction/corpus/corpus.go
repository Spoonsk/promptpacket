// Package corpus loads, validates and evaluates the synthetic redaction test
// corpus (internal/redaction/corpus/cases/*.json).
//
// The embedded corpus is synthetic-only: every value is constructed for testing
// and no real secret may appear in it. Evaluation is report-only for
// cmd/redaction-corpus: it prints a per-category catch rate for secret-bearing
// cases and an acceptable-loss over-redaction metric for near-misses, and its
// trusted catch-rate threshold is set by the maintainer (this package does not
// invent one).
//
// Org/repo-supplied synthetic cases in the same format load through LoadPath
// (single file or directory of *.json, each file bounded by MaxCaseFileBytes)
// and are gated per case by `promptpacket rules test --corpus`: any
// secret-bearing expectedPlaceholders/syntheticSecrets miss fails the command,
// while near-miss acceptable-loss over-redaction is still reported as
// acceptable loss rather than a failure. Reports, errors and warnings never
// print prompt text, secret values, untrusted field values or rule patterns;
// validation errors attribute problems to the source file and case.
package corpus

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/strictjson"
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
	var sources []string
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("corpus: read %s: %w", name, err)
		}
		fileCases, err := decodeCaseFile(name, data)
		if err != nil {
			return nil, err
		}
		for range fileCases {
			sources = append(sources, name)
		}
		cases = append(cases, fileCases...)
	}
	if err := validateCases(cases, sources); err != nil {
		return nil, err
	}
	return cases, nil
}

// MaxCaseFileBytes bounds one case file read from disk (the embedded cases are
// well under this). The bound keeps malformed/adversarial org-supplied input
// from exhausting memory during strict decoding.
const MaxCaseFileBytes = 4 << 20

// LoadPath loads, strictly decodes and validates synthetic corpus cases from
// an org/repo-supplied path: a single case file, or every direct *.json entry
// in a directory (non-recursive; subdirectories and non-.json entries are
// ignored; a .json entry resolving to a directory, including a symlink to a
// directory, is an error, while a .json symlink to a regular file is read).
// Each file is bounded by MaxCaseFileBytes and files/cases are processed in
// deterministic sorted order. Errors are value-free: they name only the file
// base name, source file plus case id/number or a fixed reason category —
// never prompt text, secret values, untrusted field values or raw OS path
// error lines.
func LoadPath(path string) ([]Case, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("corpus path does not exist")
		}
		return nil, errors.New("corpus path could not be read (inaccessible)")
	}
	if info.IsDir() {
		return loadPathDir(path)
	}
	return loadPathFile(path, filepath.Base(path))
}

func loadPathDir(dir string) ([]Case, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.New("corpus directory could not be read (inaccessible)")
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, errors.New("corpus: no *.json case files found in directory")
	}
	var cases []Case
	var sources []string
	for _, name := range names {
		fileCases, err := readCaseFile(filepath.Join(dir, name), name)
		if err != nil {
			return nil, err
		}
		for range fileCases {
			sources = append(sources, name)
		}
		cases = append(cases, fileCases...)
	}
	if err := validateCases(cases, sources); err != nil {
		return nil, err
	}
	return cases, nil
}

func loadPathFile(path, name string) ([]Case, error) {
	fileCases, err := readCaseFile(path, name)
	if err != nil {
		return nil, err
	}
	sources := make([]string, len(fileCases))
	for i := range sources {
		sources[i] = name
	}
	if err := validateCases(fileCases, sources); err != nil {
		return nil, err
	}
	return fileCases, nil
}

func readCaseFile(path, displayName string) ([]Case, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("corpus: read %s: file could not be read (missing or inaccessible)", displayName)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("corpus: %s is a directory, expected a case file", displayName)
	}
	if info.Size() > MaxCaseFileBytes {
		return nil, fmt.Errorf("corpus: %s exceeds the maximum size of %d bytes", displayName, MaxCaseFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("corpus: read %s: file could not be read (missing or inaccessible)", displayName)
	}
	return decodeCaseFile(displayName, data)
}

// decodeCaseFile strictly decodes one corpus file (duplicate keys, unknown
// fields, trailing data, non-object roots and over-limit files are errors so
// typos do not silently drop expectations). Decoder errors stay value-free.
func decodeCaseFile(name string, data []byte) ([]Case, error) {
	if len(data) > MaxCaseFileBytes {
		return nil, fmt.Errorf("corpus: %s exceeds the maximum size of %d bytes", name, MaxCaseFileBytes)
	}
	var file caseFile
	if err := strictjson.Decode(data, &file); err != nil {
		return nil, fmt.Errorf("corpus: parse %s: %v", name, err)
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
	return validateCases(cases, nil)
}

// validateCases validates cases and, when sources carries one safe file
// display name per case (base/relative file name, never a raw absolute path),
// attributes every problem to both the source file and the case id/number.
// Errors stay value-free: no prompt text, synthetic values, untrusted field
// values or raw OS/path lines.
func validateCases(cases []Case, sources []string) error {
	if len(cases) == 0 {
		return fmt.Errorf("corpus validation failed: no cases")
	}
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	seen := make(map[string]struct{}, len(cases))
	for i, c := range cases {
		source := ""
		if i < len(sources) {
			source = sources[i]
		}
		ref := fmt.Sprintf("case #%d", i+1)
		if source != "" {
			ref = source + ": " + ref
		}
		if c.ID == "" {
			add("%s: missing id", ref)
		} else if !isSlug(c.ID) {
			// Never echo an invalid/untrusted id value.
			add("%s: id must be a lowercase slug using letters, digits, '.', '_', '-', '/'", ref)
		} else {
			if source != "" {
				ref = source + ": " + c.ID
			} else {
				ref = c.ID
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
					// Never echo an untrusted placeholder type value.
					add("%s: expected placeholder type is not in the redaction vocabulary", ref)
				}
				if count <= 0 {
					add("%s: expected placeholder count for a declared type must be positive", ref)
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

	fmt.Fprintln(&b, "promptpacket redaction corpus report")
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
