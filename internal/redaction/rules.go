package redaction

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/strictjson"
)

// Custom redaction rules (issue #14) are a declarative, additive layer on top
// of the built-in engine. Built-in rules always run and always win overlaps;
// custom rules can only ever redact more text. Rule ids are diagnostic only:
// they are never rendered into placeholders and never stored in log entries.
//
// A rules file is strict JSON with the shape:
//
//	{
//	  "schemaVersion": "promptreceipts-rules/0.1",
//	  "rules": [
//	    { "id": "acme-internal-token", "pattern": "ACME_[A-Za-z0-9]{16,}", "type": "token" }
//	  ]
//	}
//
// The same format is used by the committed repository rules file, the org
// rules cache and the local debugging override.

// RulesSchemaVersion is the rules-file schema identifier.
const RulesSchemaVersion = "promptreceipts-rules/0.1"

const (
	// MaxRulesFileBytes bounds a rules file at 1 MiB.
	MaxRulesFileBytes = 1 << 20
	// MaxCustomRules bounds the number of rules in one rules file.
	MaxCustomRules = 512
	// MaxRuleIDLength bounds a rule id.
	MaxRuleIDLength = 128
	// MaxRulePatternLength bounds a rule regexp pattern string length.
	MaxRulePatternLength = 4096

	// tierCustom places custom rules after every built-in tier so built-in
	// spans are always selected first and win any overlap.
	tierCustom = 4
	// customPriorityBase keeps custom rule order deterministic: earlier rules
	// (across layers) carry a higher priority inside the custom tier.
	customPriorityBase = 1 << 20
)

// validationProbes are fixed, deterministic, synthetic benign strings used to
// flag patterns that match everything (rejected) or nothing (advisory). No
// real secret values appear here.
var validationProbes = []string{
	"synthetic probe text with no secret value",
	"ACME_PROBE0000000000000000",
	"token-probe-4f7a9c2e1b8d",
	"example-internal-host.invalid",
	"synthetic-1234567890abcdef",
}

// reRuleID is the allowed rule id shape.
var reRuleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// customRule is the JSON shape of one rule.
type customRule struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"`
	Type    string `json:"type"`
}

// rulesDocument is the strict JSON root shape of a rules file.
type rulesDocument struct {
	SchemaVersion string        `json:"schemaVersion"`
	Rules         *[]customRule `json:"rules"`
}

// compiledRule is one validated rule ready for additive application.
type compiledRule struct {
	id           string
	typ          Type
	pattern      *regexp.Regexp
	matchNothing bool
}

// RuleSet is a validated set of custom rules (one rules file). Warnings holds
// value-free advisories such as match-nothing rules; rule patterns are never
// exposed in warnings or errors.
type RuleSet struct {
	SchemaVersion string
	rules         []compiledRule
	Warnings      []string
}

// RuleCount returns the number of validated rules in the set.
func (s *RuleSet) RuleCount() int {
	if s == nil {
		return 0
	}
	return len(s.rules)
}

// RuleIDs returns the rule ids in file order. Callers must not mutate the
// returned slice.
func (s *RuleSet) RuleIDs() []string {
	if s == nil {
		return nil
	}
	out := make([]string, 0, len(s.rules))
	for _, r := range s.rules {
		out = append(out, r.id)
	}
	return out
}

// ParseRulesBytes strictly parses and validates one rules file. It rejects
// unknown fields, wrong/missing schemaVersion, missing/null rules, duplicate or
// malformed ids, invalid or zero-length-matching regexps, unknown placeholder
// types, over-limit sizes/counts and match-everything patterns. Rules matching
// no validation probe are accepted with a value-free advisory warning.
func ParseRulesBytes(data []byte) (*RuleSet, error) {
	if len(data) > MaxRulesFileBytes {
		return nil, fmt.Errorf("rules file exceeds the maximum size of %d bytes", MaxRulesFileBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, errors.New("rules file is empty; expected a JSON object")
	}
	if trimmed[0] != '{' {
		return nil, errors.New("rules file must be a JSON object")
	}
	var doc rulesDocument
	if err := strictjson.Decode(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("rules file is not valid strict JSON: %v", err)
	}
	if doc.SchemaVersion != RulesSchemaVersion {
		return nil, fmt.Errorf("rules file schemaVersion must be %q", RulesSchemaVersion)
	}
	if doc.Rules == nil {
		return nil, errors.New("rules file rules field is required and must be an array")
	}
	rules := *doc.Rules
	if len(rules) > MaxCustomRules {
		return nil, fmt.Errorf("rules file has %d rules; maximum is %d", len(rules), MaxCustomRules)
	}

	set := &RuleSet{
		SchemaVersion: doc.SchemaVersion,
		rules:         make([]compiledRule, 0, len(rules)),
	}
	seenIDs := make(map[string]struct{}, len(rules))
	for i, r := range rules {
		if r.ID == "" {
			return nil, fmt.Errorf("rules[%d]: id is required and must be non-empty", i)
		}
		if len(r.ID) > MaxRuleIDLength {
			return nil, fmt.Errorf("rules[%d]: id exceeds the maximum length of %d characters", i, MaxRuleIDLength)
		}
		if !reRuleID.MatchString(r.ID) {
			return nil, fmt.Errorf("rules[%d]: id must match [A-Za-z0-9][A-Za-z0-9_.-]*", i)
		}
		label := ruleLabel(i, r.ID)
		if _, dup := seenIDs[r.ID]; dup {
			return nil, fmt.Errorf("%s: duplicate rule id", label)
		}
		seenIDs[r.ID] = struct{}{}

		if r.Pattern == "" {
			return nil, fmt.Errorf("%s: pattern is required and must be non-empty", label)
		}
		if len(r.Pattern) > MaxRulePatternLength {
			return nil, fmt.Errorf("%s: pattern exceeds the maximum length of %d characters", label, MaxRulePatternLength)
		}
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			// Never include the regexp compile error: it echoes the pattern,
			// and a rules file can itself be sensitive.
			return nil, fmt.Errorf("%s: invalid regular expression syntax", label)
		}
		if matchesZeroLength(re) {
			return nil, fmt.Errorf("%s: pattern matches the empty string (zero-length matches cannot redact)", label)
		}

		if r.Type == "" {
			return nil, fmt.Errorf("%s: type is required and must be a known placeholder type", label)
		}
		if !IsKnownType(r.Type) {
			// Do not echo the untrusted type value: it is a free-form JSON
			// field value and errors/warnings are value-free.
			return nil, fmt.Errorf("%s: unknown placeholder type (must be one of %s)", label, knownTypesList())
		}

		probeMatches := 0
		for _, probe := range validationProbes {
			if re.MatchString(probe) {
				probeMatches++
			}
		}
		if probeMatches == len(validationProbes) {
			return nil, fmt.Errorf("%s: pattern matches every validation probe (match-everything rule rejected)", label)
		}
		matchNothing := probeMatches == 0
		cr := compiledRule{
			id:           r.ID,
			typ:          Type(r.Type),
			pattern:      re,
			matchNothing: matchNothing,
		}
		set.rules = append(set.rules, cr)
		if matchNothing {
			set.Warnings = append(set.Warnings, fmt.Sprintf("rule %q matches no validation probe (match-nothing advisory; verify it with promptreceipts rules test against sample prompts)", r.ID))
		}
	}
	return set, nil
}

func ruleLabel(index int, id string) string {
	if id != "" && len(id) <= MaxRuleIDLength && reRuleID.MatchString(id) {
		return fmt.Sprintf("rules[%d] (id %q)", index, id)
	}
	return fmt.Sprintf("rules[%d]", index)
}

func knownTypesList() string {
	types := KnownTypes()
	parts := make([]string, 0, len(types))
	for _, t := range types {
		parts = append(parts, string(t))
	}
	return strings.Join(parts, ", ")
}

// matchesZeroLength rejects patterns that can produce a zero-length match,
// directly on the empty string or via zero-width assertions on probe text.
func matchesZeroLength(re *regexp.Regexp) bool {
	if re.MatchString("") {
		return true
	}
	for _, sample := range []string{"a", "a b", "line1\nline2", "ACME_PROBE0000000000000000"} {
		for _, loc := range re.FindAllStringIndex(sample, -1) {
			if loc[0] == loc[1] {
				return true
			}
		}
	}
	return false
}

// LoadRulesFile reads, size-checks, parses and validates one rules file. File
// errors and validation errors are value-free: they never echo a rule pattern,
// untrusted field values or raw OS/path error lines.
func LoadRulesFile(path string) (*RuleSet, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("rules file could not be read (file not found)")
		}
		return nil, errors.New("rules file could not be read (inaccessible)")
	}
	if info.IsDir() {
		return nil, errors.New("rules file path is a directory")
	}
	if info.Size() > MaxRulesFileBytes {
		return nil, fmt.Errorf("rules file exceeds the maximum size of %d bytes", MaxRulesFileBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("rules file could not be read")
	}
	if len(data) > MaxRulesFileBytes {
		return nil, fmt.Errorf("rules file exceeds the maximum size of %d bytes", MaxRulesFileBytes)
	}
	return ParseRulesBytes(data)
}

// RedactWithRules applies the built-in redaction engine plus the supplied
// custom rule sets additively. Built-in rules always run and win overlaps;
// custom matches that overlap existing placeholders are dropped so placeholders
// stay atomic. It is deterministic and idempotent via the same bounded fixpoint
// as Redact. With no custom sets it is identical to Redact.
func RedactWithRules(input string, sets ...*RuleSet) (Result, error) {
	var custom []compiledRule
	for _, s := range sets {
		if s == nil {
			continue
		}
		custom = append(custom, s.rules...)
	}
	if len(custom) == 0 {
		return Redact(input)
	}
	return safeRedact(func(in string) Result { return redactTextWithRules(in, custom) }, input)
}

// MatchCounts reports how many non-overlapping, non-placeholder-overlapping
// matches each rule has in input (only rules with a positive count appear).
// It is used by the rules-test command for per-rule counts and match-all/none
// flags and never exposes pattern text.
func (s *RuleSet) MatchCounts(input string) map[string]int {
	out := make(map[string]int)
	if s == nil || len(s.rules) == 0 {
		return out
	}
	ranges := existingPlaceholderRanges(input)
	for _, r := range s.rules {
		count := 0
		for _, loc := range r.pattern.FindAllStringIndex(input, -1) {
			if loc[1] <= loc[0] || overlapsRanges(loc[0], loc[1], ranges) {
				continue
			}
			count++
		}
		if count > 0 {
			out[r.id] = count
		}
	}
	return out
}

// collectCustomRules adds custom-rule candidate spans for one pass.
func collectCustomRules(input string, rules []compiledRule, out *[]span) {
	if len(rules) == 0 {
		return
	}
	ranges := existingPlaceholderRanges(input)
	for order, r := range rules {
		priority := customPriorityBase - order
		for _, loc := range r.pattern.FindAllStringIndex(input, -1) {
			start, end := loc[0], loc[1]
			if end <= start || start < 0 || end > len(input) {
				continue
			}
			if overlapsRanges(start, end, ranges) {
				continue
			}
			*out = append(*out, span{start, end, r.typ, tierCustom, priority})
		}
	}
}

// existingPlaceholderRanges returns the byte ranges of existing placeholder
// tokens (closed, or a malformed unclosed "[REDACTED:" masked to its line end)
// so custom matches never span into or mangle them.
func existingPlaceholderRanges(text string) [][2]int {
	if !strings.Contains(text, "[REDACTED:") {
		return nil
	}
	var ranges [][2]int
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "[REDACTED:") {
			lineEnd := lineEndIndex(text, i)
			end := lineEnd
			if rel := strings.IndexByte(text[i:lineEnd], ']'); rel >= 0 {
				end = i + rel + 1
			}
			if end > i {
				ranges = append(ranges, [2]int{i, end})
			}
			if end <= i {
				i++
			} else {
				i = end
			}
			continue
		}
		i++
	}
	return ranges
}

func overlapsRanges(start, end int, ranges [][2]int) bool {
	for _, r := range ranges {
		if start < r[1] && r[0] < end {
			return true
		}
	}
	return false
}
