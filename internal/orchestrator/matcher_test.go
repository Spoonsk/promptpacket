package orchestrator

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

func TestParseRulesArrayValidKinds(t *testing.T) {
	raw := []byte(`[
		{"source":"opencode","sessionId":"ses_exact_1"},
		{"title":"nightly-orchestrator-*"},
		{"source":"opencode","agent":"build"},
		{"source":"opencode"},
		{"matchAll":true},
		{"source":"opencode","matchAll":true},
		{"title":"night-?","agent":"orchestrator-*"}
	]`)
	rules, err := ParseRulesArray(raw)
	if err != nil {
		t.Fatalf("ParseRulesArray: %v", err)
	}
	if len(rules) != 7 {
		t.Fatalf("rules = %d, want 7", len(rules))
	}
	if rules[0].Source != "opencode" || rules[0].SessionID != "ses_exact_1" {
		t.Errorf("rule 0 = %+v", rules[0])
	}
	if rules[1].Title != "nightly-orchestrator-*" || rules[1].Source != "" {
		t.Errorf("rule 1 = %+v", rules[1])
	}
	if rules[2].Source != "opencode" || rules[2].Agent != "build" {
		t.Errorf("rule 2 = %+v", rules[2])
	}
	if rules[3].Source != "opencode" || rules[3].SessionID != "" || rules[3].Title != "" || rules[3].Agent != "" || rules[3].MatchAll {
		t.Errorf("rule 3 source-only = %+v", rules[3])
	}
	if !rules[4].MatchAll || rules[4].Source != "" {
		t.Errorf("rule 4 = %+v", rules[4])
	}
	if !rules[5].MatchAll || rules[5].Source != "opencode" {
		t.Errorf("rule 5 = %+v", rules[5])
	}
	if rules[6].Title != "night-?" || rules[6].Agent != "orchestrator-*" {
		t.Errorf("rule 6 = %+v", rules[6])
	}
	if empty, err := ParseRulesArray([]byte(`[]`)); err != nil || len(empty) != 0 {
		t.Errorf("empty array = %v err=%v, want valid no-op", empty, err)
	}
}

func TestParseRulesArrayRejectsInvalidValueFree(t *testing.T) {
	secretish := "MARKER_RAW_VALUE_SHOULD_NOT_ECHO"
	cases := []struct {
		name   string
		body   string
		want   string
		forbid string
	}{
		{"not array", `{"sessionId":"x"}`, "must be a JSON array", ""},
		{"malformed", `[`, "not valid strict JSON", ""},
		{"duplicate key", `[{"title":"a","title":"b"}]`, "duplicate JSON object key", ""},
		{"case duplicate key", `[{"title":"a","Title":"b"}]`, "duplicate JSON object key", ""},
		{"unknown field", `[{"bogus":"` + secretish + `"}]`, "unknown field", secretish},
		{"non-object rule", `["x"]`, "must be a JSON object", ""},
		{"empty rule", `[{}]`, "at least one of source, sessionId, title, agent or matchAll", ""},
		{"source wrong type", `[{"source":7}]`, `field "source" must be a string`, ""},
		{"source bad charset", `[{"source":"bad source!"}]`, "safe source identifier", ""},
		{"session wrong type", `[{"sessionId":7}]`, `field "sessionId" must be a string`, ""},
		{"session whitespace", `[{"sessionId":"a b"}]`, "without whitespace or control", ""},
		{"title wrong type", `[{"title":7}]`, `field "title" must be a string glob`, ""},
		{"title empty", `[{"title":""}]`, "non-empty glob pattern", ""},
		{"agent control", `[{"agent":"a\nb"}]`, "without control characters", ""},
		{"matchAll false", `[{"matchAll":false}]`, "matchAll", ""},
		{"matchAll wrong type", `[{"matchAll":"true"}]`, "matchAll", ""},
		{"matchAll combined selector", `[{"matchAll":true,"title":"x"}]`, "cannot be combined", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRulesArray([]byte(tc.body))
			if err == nil {
				t.Fatalf("invalid rules accepted: %s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want %q", err.Error(), tc.want)
			}
			if tc.forbid != "" && strings.Contains(err.Error(), tc.forbid) {
				t.Errorf("error echoed forbidden value: %q", err.Error())
			}
		})
	}
	// Rule count bound with valid-looking rules.
	many := "[" + strings.Repeat(`{"matchAll":true},`, MaxRules) + `{"matchAll":true}]`
	if _, err := ParseRulesArray([]byte(many)); err == nil || !strings.Contains(err.Error(), "too many matcher rules") {
		t.Errorf("over-limit rules = %v, want too many matcher rules", err)
	}
}

func TestMatcherRulesAndNonMatch(t *testing.T) {
	rules, err := ParseRulesArray([]byte(`[
		{"source":"opencode","sessionId":"ses_surgical"},
		{"source":"opencode","title":"nightly-orchestrator-*"},
		{"source":"opencode","agent":"build-*"},
		{"source":"copilot"},
		{"matchAll":true}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	// Inactive: disabled or no rules.
	if NewMatcher(false, rules).Active() || NewMatcher(false, rules).Matches("opencode", "ses_surgical", "nightly", "build") {
		t.Errorf("disabled matcher matched")
	}
	if NewMatcher(true, nil).Active() || NewMatcher(true, nil).Matches("opencode", "x", "t", "a") {
		t.Errorf("empty matcher matched without rules")
	}

	// Session id rule.
	sessionOnly, err := ParseRulesArray([]byte(`[{"source":"opencode","sessionId":"ses_surgical"}]`))
	if err != nil {
		t.Fatal(err)
	}
	m := NewMatcher(true, sessionOnly)
	if !m.Active() || !m.Matches("opencode", "ses_surgical", "", "") {
		t.Errorf("exact session rule did not match")
	}
	if m.Matches("opencode", "ses_other", "nightly", "build") {
		t.Errorf("session rule matched a different session")
	}
	if m.Matches("copilot", "ses_surgical", "", "") {
		t.Errorf("session rule matched wrong source harness")
	}

	// Title glob rule.
	titleOnly, err := ParseRulesArray([]byte(`[{"source":"opencode","title":"nightly-orchestrator-*"}]`))
	if err != nil {
		t.Fatal(err)
	}
	tm := NewMatcher(true, titleOnly)
	if !tm.Matches("opencode", "ses_any", "nightly-orchestrator-2026-12-29", "") {
		t.Errorf("title glob did not match")
	}
	if tm.Matches("opencode", "ses_any", "Nightly-orchestrator-2026-12-29", "") {
		t.Errorf("title glob should be case-sensitive")
	}
	if tm.Matches("opencode", "ses_any", "daily-orchestrator", "") {
		t.Errorf("title glob matched non-matching title")
	}
	if tm.Matches("opencode", "ses_any", "", "") {
		t.Errorf("title rule matched absent title")
	}
	if tm.Matches("copilot", "ses_any", "nightly-orchestrator-1", "") {
		t.Errorf("title rule matched wrong source")
	}

	// Agent glob rule.
	agentOnly, err := ParseRulesArray([]byte(`[{"agent":"build-?"}]`))
	if err != nil {
		t.Fatal(err)
	}
	am := NewMatcher(true, agentOnly)
	if !am.Matches("opencode", "ses_any", "", "build-1") {
		t.Errorf("agent glob did not match")
	}
	if am.Matches("opencode", "ses_any", "", "build-12") || am.Matches("opencode", "ses_any", "", "") {
		t.Errorf("agent glob matched wrong/absent agent")
	}

	// Source-harness-only rule.
	sourceOnly, err := ParseRulesArray([]byte(`[{"source":"copilot"}]`))
	if err != nil {
		t.Fatal(err)
	}
	sm := NewMatcher(true, sourceOnly)
	if !sm.Matches("copilot", "any", "", "") || sm.Matches("opencode", "any", "", "") {
		t.Errorf("source-only rule match/source scoping wrong")
	}

	// Match-all rule matches every source and metadata.
	all, err := ParseRulesArray([]byte(`[{"matchAll":true}]`))
	if err != nil {
		t.Fatal(err)
	}
	allM := NewMatcher(true, all)
	for _, src := range []string{"opencode", "copilot", "claudecode"} {
		if !allM.Matches(src, "ses_any", "title", "agent") {
			t.Errorf("matchAll did not match source %s", src)
		}
	}

	// Combined rule is logical AND: title must match and agent must match.
	combined, err := ParseRulesArray([]byte(`[{"source":"opencode","title":"night-*","agent":"build"}]`))
	if err != nil {
		t.Fatal(err)
	}
	cm := NewMatcher(true, combined)
	if !cm.Matches("opencode", "s", "night-1", "build") {
		t.Errorf("combined rule did not match when both conditions hold")
	}
	if cm.Matches("opencode", "s", "night-1", "plan") || cm.Matches("opencode", "s", "day-1", "build") {
		t.Errorf("combined rule matched without all conditions")
	}

	// MayMatchSession prefilter: impossible metadata filtered out; agent-only
	// remains possible until messages are read.
	if !m.MayMatchSession("opencode", "ses_surgical", "") {
		t.Errorf("MayMatchSession rejected matching session id")
	}
	if m.MayMatchSession("opencode", "ses_other", "nightly") {
		t.Errorf("MayMatchSession accepted non-matching session metadata")
	}
	if !am.MayMatchSession("opencode", "any", "") {
		t.Errorf("MayMatchSession rejected agent rule before agent is known")
	}
	if !allM.MayMatchSession("opencode", "any", "") {
		t.Errorf("MayMatchSession rejected matchAll")
	}
}

func TestParseLocalSessionRuleAndWarnings(t *testing.T) {
	r, ok := ParseLocalSessionRule("opencode/ses_local_1")
	if !ok || r.Source != "opencode" || r.SessionID != "ses_local_1" || r.Title != "" || r.Agent != "" || r.MatchAll {
		t.Errorf("parse local = %+v ok=%v", r, ok)
	}
	for _, bad := range []string{"", "no-slash", "opencode/", "/ses_x", "open code/ses_x", "opencode/ses x", "opencode/ses\nx"} {
		if _, ok := ParseLocalSessionRule(bad); ok {
			t.Errorf("ParseLocalSessionRule(%q) accepted", bad)
		}
	}
	rules := CombineRules([]Rule{{Source: "opencode", MatchAll: true}}, []Rule{r})
	if len(rules) != 2 || rules[0].MatchAll != true || rules[1].SessionID != "ses_local_1" {
		t.Errorf("CombineRules = %+v", rules)
	}
	warns := LocalRuleWarnings(LocalRules{Malformed: 2, ReadErr: contextError})
	joined := strings.Join(warns, "\n")
	for _, want := range []string{LocalSessionRuleConfigKey, "could not read", "2 malformed or empty value(s)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings = %q, want %q", joined, want)
		}
	}
}

func TestLoadLocalRulesFailOpenOnReadError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "not-a-git-repo")
	local := LoadLocalRulesContext(context.Background(), gitutil.Repo{Root: root})
	if local.ReadErr == nil {
		t.Fatalf("LoadLocalRulesContext in non-git dir = %+v, want ReadErr fail-open", local)
	}
	if len(local.Rules) != 0 || local.Malformed != 0 {
		t.Errorf("fail-open local rules = %+v, want no rules/malformed", local)
	}
	joined := strings.Join(LocalRuleWarnings(local), "\n")
	for _, want := range []string{LocalSessionRuleConfigKey, "could not read", "commit continues"} {
		if !strings.Contains(joined, want) {
			t.Errorf("fail-open warning = %q, want %q", joined, want)
		}
	}
	if strings.Contains(joined, "not-a-git-repo") {
		t.Errorf("fail-open warning echoed path/raw error: %q", joined)
	}
}

var contextError = &testError{}

type testError struct{}

func (*testError) Error() string { return "read failed" }
