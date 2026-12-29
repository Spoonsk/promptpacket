// Package orchestrator implements the opt-in matcher for direct-child
// orchestrator/subagent prompt capture (ADR 0016) plus the local per-clone
// exact-session rule loader. Identification is structural (a child session has
// a parent); rules only select which direct-child sessions are captured and
// never weaken built-in redaction or visibility locks.
//
// All parsing is strict and every error/diagnostic is value-free: messages name
// the rule index and field only, never echoed session ids, titles, agent names
// or glob patterns.
package orchestrator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/strictjson"
)

// LocalSessionRuleConfigKey is the local per-clone git config key (multivalue)
// mirroring promptpacket.excludeConversation's `<source>/<id>` value shape
// (with stricter safe source/session-id validation): each value adds an exact
// session-id matcher rule for that clone only. It is never committed;
// malformed/empty values are ignored with a loud value-free warning naming the
// key. The key is read only while the effective orchestratorPromptCapture
// setting is true.
const LocalSessionRuleConfigKey = "promptpacket.captureOrchestratorSession"

// Structural bounds on committed matcher rules (fixed constants, not behavior
// settings).
const (
	MaxRules        = 64
	MaxPatternLen   = 256
	MaxSourceLen    = 64
	MaxSessionIDLen = 256
)

// Rule is one parsed opt-in matcher rule. A rule matches a direct-child
// orchestrator prompt when every field it sets matches (logical AND); at least
// one selector field (source, sessionId, title, agent or matchAll) must be set.
// matchAll may only be combined with source.
type Rule struct {
	Source    string // optional exact source harness id
	SessionID string // optional exact child session id
	Title     string // optional session title glob (*, ?)
	Agent     string // optional responding agent name glob (*, ?)
	MatchAll  bool
}

// Matcher is an immutable compiled opt-in matcher. The zero value is inactive
// (default human-only behaviour): no orchestrator prompt is captured or
// attached.
type Matcher struct {
	active bool
	rules  []Rule
}

// NewMatcher builds a matcher. enabled is the effective
// orchestratorPromptCapture setting; rules are the committed repo rules plus
// local per-clone exact-session rules. A matcher is active only when enabled is
// true AND at least one rule is configured (the matcher list is the opt-in).
func NewMatcher(enabled bool, rules []Rule) Matcher {
	cp := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if r.Source == "" && r.SessionID == "" && r.Title == "" && r.Agent == "" && !r.MatchAll {
			continue
		}
		cp = append(cp, r)
	}
	return Matcher{active: enabled && len(cp) > 0, rules: cp}
}

// CombineRules returns committed repo rules followed by local rules.
func CombineRules(repoRules, localRules []Rule) []Rule {
	out := make([]Rule, 0, len(repoRules)+len(localRules))
	out = append(out, repoRules...)
	out = append(out, localRules...)
	return out
}

// Active reports whether orchestrator capture is opted in: the effective
// setting is enabled and at least one matcher rule exists.
func (m Matcher) Active() bool { return m.active }

// Matches reports whether the direct-child prompt identified by source, child
// session id, session title and responding agent name is selected. Empty
// title/agent metadata never satisfies a title/agent rule.
func (m Matcher) Matches(source, sessionID, title, agent string) bool {
	if !m.active {
		return false
	}
	for _, r := range m.rules {
		if !ruleMetadataMayMatch(r, source, sessionID, title) {
			continue
		}
		if r.Agent != "" && (agent == "" || !matchGlob(r.Agent, agent)) {
			continue
		}
		return true
	}
	return false
}

// MayMatchSession is the pre-read filter for a direct-child session whose
// message history (and therefore responding agent) has not been read yet. It
// returns false only when no configured rule can possibly match the known
// metadata, so providers can skip reading obviously unmatched child sessions.
func (m Matcher) MayMatchSession(source, sessionID, title string) bool {
	if !m.active {
		return false
	}
	for _, r := range m.rules {
		if ruleMetadataMayMatch(r, source, sessionID, title) {
			return true
		}
	}
	return false
}

func ruleMetadataMayMatch(r Rule, source, sessionID, title string) bool {
	if r.Source != "" && r.Source != source {
		return false
	}
	if r.SessionID != "" && r.SessionID != sessionID {
		return false
	}
	if r.Title != "" && (title == "" || !matchGlob(r.Title, title)) {
		return false
	}
	// If the rule also constrains the agent (unknown before reading messages),
	// the known metadata may still match once the agent is read.
	return true
}

// matchGlob matches a simple glob supporting only '*' (any rune sequence,
// including empty) and '?' (any single rune); every other rune is literal.
// Matching is case-sensitive. Titles/agents with absent/empty metadata are
// excluded by the callers before calling matchGlob.
func matchGlob(pattern, s string) bool {
	p := []rune(pattern)
	t := []rune(s)
	pi, ti := 0, 0
	star := -1
	mark := 0
	for ti < len(t) {
		if pi < len(p) && (p[pi] == '?' || p[pi] == t[ti]) {
			pi++
			ti++
			continue
		}
		if pi < len(p) && p[pi] == '*' {
			star = pi
			mark = ti
			pi++
			continue
		}
		if star >= 0 {
			pi = star + 1
			mark++
			ti = mark
			continue
		}
		return false
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// ParseRulesArray strictly parses the committed orchestratorCaptureRules array
// from committed repo config. Duplicate JSON object keys at any nesting level,
// unknown fields, wrong types, empty rules, uncontrolled glob characters and
// oversized values are rejected with value-free errors naming only the rule
// index and field.
func ParseRulesArray(raw json.RawMessage) ([]Rule, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("rules value is empty; expected a JSON array of matcher rules")
	}
	if trimmed[0] != '[' {
		return nil, errors.New("rules must be a JSON array of matcher rules")
	}
	// Reuse strict object validation (duplicate keys at any nesting level,
	// bounded depth, trailing data) by wrapping the array in an object.
	wrapped := make([]byte, 0, len(trimmed)+12)
	wrapped = append(wrapped, '{', '"', 'r', '"', ':')
	wrapped = append(wrapped, trimmed...)
	wrapped = append(wrapped, '}')
	if err := strictjson.ValidateObject(wrapped); err != nil {
		return nil, fmt.Errorf("rules is not valid strict JSON: %v", err)
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawItems); err != nil {
		return nil, errors.New("rules must be a JSON array of matcher rules")
	}
	if len(rawItems) > MaxRules {
		return nil, fmt.Errorf("too many matcher rules (%d; maximum %d)", len(rawItems), MaxRules)
	}
	rules := make([]Rule, 0, len(rawItems))
	for i, item := range rawItems {
		rule, err := parseRuleObject(item)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %v", i+1, err)
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

var ruleFields = map[string]bool{
	"source":    true,
	"sessionId": true,
	"title":     true,
	"agent":     true,
	"matchAll":  true,
}

func parseRuleObject(raw json.RawMessage) (Rule, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Rule{}, errors.New("matcher rule must be a JSON object")
	}
	if err := strictjson.ValidateObject(trimmed); err != nil {
		return Rule{}, fmt.Errorf("matcher rule is not valid strict JSON: %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return Rule{}, errors.New("matcher rule must be a JSON object")
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !ruleFields[k] {
			return Rule{}, fmt.Errorf("unknown field %q (allowed fields: source, sessionId, title, agent, matchAll)", safeFieldName(k))
		}
	}
	var r Rule
	if rawVal, ok := obj["source"]; ok {
		v, ok := parseStrictString(rawVal)
		if !ok {
			return Rule{}, errors.New("field \"source\" must be a string")
		}
		if !validSourceID(v) {
			return Rule{}, errors.New("field \"source\" must be a non-empty safe source identifier (letters, digits, '_' or '-', at most 64 characters)")
		}
		r.Source = v
	}
	if rawVal, ok := obj["sessionId"]; ok {
		v, ok := parseStrictString(rawVal)
		if !ok {
			return Rule{}, errors.New("field \"sessionId\" must be a string")
		}
		if !validToken(v, MaxSessionIDLen) {
			return Rule{}, errors.New("field \"sessionId\" must be a non-empty session identifier without whitespace or control characters (at most 256 characters)")
		}
		r.SessionID = v
	}
	if rawVal, ok := obj["title"]; ok {
		v, ok := parseStrictString(rawVal)
		if !ok {
			return Rule{}, errors.New("field \"title\" must be a string glob")
		}
		if !validGlob(v) {
			return Rule{}, errors.New("field \"title\" must be a non-empty glob pattern without control characters (at most 256 characters)")
		}
		r.Title = v
	}
	if rawVal, ok := obj["agent"]; ok {
		v, ok := parseStrictString(rawVal)
		if !ok {
			return Rule{}, errors.New("field \"agent\" must be a string glob")
		}
		if !validGlob(v) {
			return Rule{}, errors.New("field \"agent\" must be a non-empty glob pattern without control characters (at most 256 characters)")
		}
		r.Agent = v
	}
	if rawVal, ok := obj["matchAll"]; ok {
		v, ok := parseStrictBool(rawVal)
		if !ok {
			return Rule{}, errors.New("field \"matchAll\" must be true")
		}
		if !v {
			return Rule{}, errors.New("field \"matchAll\" must be true when present (omit the field to disable it)")
		}
		r.MatchAll = true
	}
	if r.Source == "" && r.SessionID == "" && r.Title == "" && r.Agent == "" && !r.MatchAll {
		return Rule{}, errors.New("matcher rule must set at least one of source, sessionId, title, agent or matchAll")
	}
	if r.MatchAll && (r.SessionID != "" || r.Title != "" || r.Agent != "") {
		return Rule{}, errors.New("field \"matchAll\" cannot be combined with sessionId, title or agent (it may only be combined with source)")
	}
	return r, nil
}

// ParseLocalSessionRule parses one local `<source>/<session-id>` value into an
// exact session-id rule. It mirrors the promptpacket.excludeConversation
// `<source>/<id>` shape with stricter safe source/session-id validation.
func ParseLocalSessionRule(raw string) (Rule, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return Rule{}, false
	}
	slash := strings.Index(v, "/")
	if slash <= 0 || slash == len(v)-1 {
		return Rule{}, false
	}
	source := v[:slash]
	id := v[slash+1:]
	if !validSourceID(source) || !validLocalToken(id) {
		return Rule{}, false
	}
	return Rule{Source: source, SessionID: id}, true
}

func parseStrictString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", false
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", false
	}
	return s, true
}

func parseStrictBool(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, true
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, true
	}
	return false, false
}

func validSourceID(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > MaxSourceLen {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validToken(s string, maxRunes int) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxRunes {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// validLocalToken mirrors the excludeConversation warning token rules (no
// whitespace/control characters, unbounded length within sane file size).
func validLocalToken(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func validGlob(s string) bool {
	if !utf8.ValidString(s) || strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > MaxPatternLen {
		return false
	}
	for _, r := range s {
		if r == 0 || r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func safeFieldName(k string) string {
	var b strings.Builder
	for _, r := range k {
		switch {
		case r <= 0x20 || r == 0x7f || r > 0x7e:
			b.WriteByte('?')
		default:
			b.WriteRune(r)
		}
		if b.Len() >= 64 {
			break
		}
	}
	if b.Len() == 0 {
		return "(empty)"
	}
	return b.String()
}

// LocalRules is the parsed result of the local per-clone exact-session rule
// key. Malformed/empty values are counted (never echoed) and ignored; ReadErr
// fails open to no local rules with a loud value-free warning.
type LocalRules struct {
	Rules     []Rule
	Malformed int
	ReadErr   error
}

// LocalRuleWarnings renders value-free warnings for a local rule read, naming
// only the config key and malformed count (mirroring excludeConversation).
func LocalRuleWarnings(local LocalRules) []string {
	var out []string
	if local.ReadErr != nil {
		out = append(out, fmt.Sprintf("could not read %s from local git config; no local orchestrator session rules were applied (commit continues)", LocalSessionRuleConfigKey))
	}
	if local.Malformed > 0 {
		out = append(out, fmt.Sprintf("%s has %d malformed or empty value(s); invalid values were ignored (expected <source>/<id>)", LocalSessionRuleConfigKey, local.Malformed))
	}
	return out
}
