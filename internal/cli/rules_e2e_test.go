package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeE2EFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

type rulesTestJSONReport struct {
	SchemaVersion string `json:"schemaVersion"`
	Rules         int    `json:"rules"`
	Samples       int    `json:"samples"`
	Results       []struct {
		Sample            int            `json:"sample"`
		Placeholders      map[string]int `json:"placeholders"`
		TotalPlaceholders int            `json:"totalPlaceholders"`
		RuleMatches       map[string]int `json:"ruleMatches"`
	} `json:"results"`
	MatchEverythingRules []string `json:"matchEverythingRules"`
	MatchNothingRules    []string `json:"matchNothingRules"`
	ValidationWarnings   []string `json:"validationWarnings"`
}

func TestE2ERulesTestTextJSONAndFlags(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()
	rules := `{"schemaVersion":"promptreceipts-rules/0.1","rules":[` +
		`{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"},` +
		`{"id":"token-probe-rule","pattern":"token-probe-[A-Za-z0-9-]+","type":"credential"},` +
		`{"id":"never-matches","pattern":"NEVERMATCH_[0-9]{8}","type":"secret"}]}`
	rulesPath := writeE2EFile(t, dir, "rules.json", rules)
	samples := "Use ACME_FAKEFAKEFAKEFAKEFAKE and token-probe-aaaa-aaaa and sk-CORPUSfakekey000000000000000000000000\r\n" +
		"\r\n" +
		"   \r\n" +
		"token-probe-bbbb-bbbb only\r\n"
	samplesPath := writeE2EFile(t, dir, "samples.txt", samples)

	res := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", rulesPath, samplesPath)
	if res.code != 0 {
		t.Fatalf("rules test exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	for _, secret := range []string{"ACME_FAKEFAKEFAKEFAKEFAKE", "token-probe-aaaa-aaaa", "token-probe-bbbb-bbbb", "sk-CORPUSfakekey", "NEVERMATCH_[0-9]{8}"} {
		if strings.Contains(res.stdout, secret) || strings.Contains(res.stderr, secret) {
			t.Errorf("rules test output echoed raw sample/pattern %q:\nstdout:\n%s\nstderr:\n%s", secret, res.stdout, res.stderr)
		}
	}
	for _, want := range []string{
		"promptreceipts rules test: 3 rule(s), 2 sample(s)",
		"sample 1: 3 placeholder(s) (api-key=1, credential=1, token=1)",
		"rule acme-internal-token: matches=1",
		"rule token-probe-rule: matches=1",
		"sample 2: 1 placeholder(s) (credential=1)",
		"match-everything rules: token-probe-rule",
		"match-nothing rules: never-matches",
		"rule \"never-matches\" matches no validation probe",
	} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("text output missing %q:\n%s", want, res.stdout)
		}
	}
	repeat := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", rulesPath, samplesPath)
	if repeat.stdout != res.stdout || repeat.stderr != res.stderr || repeat.code != res.code {
		t.Errorf("rules test text output not deterministic:\nfirst: %+v\nsecond: %+v", res, repeat)
	}

	jsonRes := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", rulesPath, samplesPath, "--json")
	if jsonRes.code != 0 || jsonRes.stderr != "" {
		t.Fatalf("rules test --json = code %d stderr %q stdout %s", jsonRes.code, jsonRes.stderr, jsonRes.stdout)
	}
	for _, secret := range []string{"ACME_FAKEFAKEFAKEFAKEFAKE", "token-probe-aaaa-aaaa", "token-probe-bbbb-bbbb", "sk-CORPUSfakekey", "NEVERMATCH_[0-9]{8}"} {
		if strings.Contains(jsonRes.stdout, secret) {
			t.Errorf("json output echoed raw value %q:\n%s", secret, jsonRes.stdout)
		}
	}
	var report rulesTestJSONReport
	if err := json.Unmarshal([]byte(jsonRes.stdout), &report); err != nil {
		t.Fatalf("json output invalid: %v\n%s", err, jsonRes.stdout)
	}
	if report.SchemaVersion != "promptreceipts-rules-test/0.1" || report.Rules != 3 || report.Samples != 2 {
		t.Errorf("report header = %+v", report)
	}
	if len(report.Results) != 2 {
		t.Fatalf("report results len = %d, want 2", len(report.Results))
	}
	r1 := report.Results[0]
	if r1.Sample != 1 || r1.TotalPlaceholders != 3 || r1.Placeholders["api-key"] != 1 || r1.Placeholders["token"] != 1 || r1.Placeholders["credential"] != 1 {
		t.Errorf("sample 1 = %+v", r1)
	}
	if r1.RuleMatches["acme-internal-token"] != 1 || r1.RuleMatches["token-probe-rule"] != 1 || r1.RuleMatches["never-matches"] != 0 {
		t.Errorf("sample 1 rule matches = %v", r1.RuleMatches)
	}
	r2 := report.Results[1]
	if r2.Sample != 2 || r2.TotalPlaceholders != 1 || r2.Placeholders["credential"] != 1 || r2.RuleMatches["token-probe-rule"] != 1 {
		t.Errorf("sample 2 = %+v", r2)
	}
	if len(report.MatchEverythingRules) != 1 || report.MatchEverythingRules[0] != "token-probe-rule" {
		t.Errorf("matchEverythingRules = %v", report.MatchEverythingRules)
	}
	if len(report.MatchNothingRules) != 1 || report.MatchNothingRules[0] != "never-matches" {
		t.Errorf("matchNothingRules = %v", report.MatchNothingRules)
	}
	if len(report.ValidationWarnings) != 1 || !strings.Contains(report.ValidationWarnings[0], "never-matches") {
		t.Errorf("validationWarnings = %v", report.ValidationWarnings)
	}

	jsonAgain := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--json", rulesPath, samplesPath)
	if jsonAgain.stdout != jsonRes.stdout || jsonAgain.code != 0 {
		t.Errorf("rules test --json output not deterministic:\nfirst:\n%s\nsecond:\n%s", jsonRes.stdout, jsonAgain.stdout)
	}
}

func TestE2ERulesTestInvalidInputsExitCodes(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()
	goodRules := writeE2EFile(t, dir, "good.json", `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	goodSamples := writeE2EFile(t, dir, "samples.txt", "Use ACME_FAKEFAKEFAKEFAKEFAKE\n")

	// Usage errors exit 2.
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"missing args", []string{"rules", "test"}},
		{"one arg", []string{"rules", "test", goodRules}},
		{"extra arg", []string{"rules", "test", goodRules, goodSamples, "extra"}},
		{"unknown flag", []string{"rules", "test", "--nope", goodRules, goodSamples}},
		{"unknown subcommand", []string{"rules", "bogus"}},
	} {
		res := runCmdE2E(t, e2eBinary, dir, env, nil, tc.args...)
		if res.code != 2 || res.stdout != "" {
			t.Errorf("%s = code %d stdout %q stderr %q, want exit 2 with empty stdout", tc.name, res.code, res.stdout, res.stderr)
		}
	}

	// Invalid rules file: exit 1, value-free error, no sample echo.
	patternMarker := "SYNTHETIC_BAD_PATTERN_MARKER_["
	badRules := writeE2EFile(t, dir, "bad.json", `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"bad-regex","pattern":"`+patternMarker+`","type":"token"}]}`)
	res := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", badRules, goodSamples)
	if res.code != 1 || res.stdout != "" {
		t.Errorf("invalid rules = code %d stdout %q stderr %q, want exit 1 with empty stdout", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "rules file is invalid") || !strings.Contains(res.stderr, "bad-regex") {
		t.Errorf("invalid rules stderr missing value-free diagnostic: %q", res.stderr)
	}
	if strings.Contains(res.stderr, patternMarker) || strings.Contains(res.stderr, "ACME_FAKE") {
		t.Errorf("invalid rules stderr leaked pattern or sample: %q", res.stderr)
	}

	// Duplicate-key and untrusted-value marker cases stay value-free.
	for _, tc := range []struct {
		name   string
		body   string
		want   string
		forbid []string
	}{
		{"duplicate root key", `{"schemaVersion":"promptreceipts-rules/0.1","MARKER_CLI_DUP":1,"MARKER_CLI_DUP":2,"rules":[]}`, "duplicate JSON object key", []string{"MARKER_CLI_DUP"}},
		{"unknown field", `{"schemaVersion":"promptreceipts-rules/0.1","rules":[],"MARKER_CLI_FIELD":1}`, "unknown field", []string{"MARKER_CLI_FIELD"}},
		{"unknown type", `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_CLI_TYPE"}]}`, "unknown placeholder type", []string{"MARKER_CLI_TYPE"}},
	} {
		path := writeE2EFile(t, dir, tc.name+".json", tc.body)
		res := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", path, goodSamples)
		if res.code != 1 || res.stdout != "" {
			t.Errorf("%s = code %d stdout %q stderr %q, want exit 1 with empty stdout", tc.name, res.code, res.stdout, res.stderr)
		}
		if !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%s stderr missing %q: %q", tc.name, tc.want, res.stderr)
		}
		for _, marker := range tc.forbid {
			if strings.Contains(res.stderr, marker) || strings.Contains(res.stdout, marker) {
				t.Errorf("%s leaked untrusted marker %q: stdout %q stderr %q", tc.name, marker, res.stdout, res.stderr)
			}
		}
	}

	// Match-everything rule rejected at rules test (exit 1).
	matchAll := writeE2EFile(t, dir, "matchall.json", `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"broad","pattern":".+","type":"token"}]}`)
	res = runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", matchAll, goodSamples)
	if res.code != 1 || !strings.Contains(res.stderr, "match-everything") {
		t.Errorf("match-everything = code %d stderr %q, want exit 1 match-everything error", res.code, res.stderr)
	}

	// Missing rules file (path contains a marker), missing samples file, and
	// empty/blank samples all exit 1; raw OS/path details are not echoed.
	missingMarker := "MARKER_MISSING_RULES_PATH"
	missing := filepath.Join(dir, missingMarker+".json")
	emptySamples := writeE2EFile(t, dir, "empty.txt", "\r\n\r\n   \n")
	for _, tc := range []struct {
		name   string
		args   []string
		forbid string
	}{
		{"missing rules file", []string{"rules", "test", missing, goodSamples}, missingMarker},
		{"missing samples file", []string{"rules", "test", goodRules, filepath.Join(dir, "MARKER_MISSING_SAMPLES.txt")}, "MARKER_MISSING_SAMPLES"},
		{"empty samples after blank skip", []string{"rules", "test", goodRules, emptySamples}, ""},
	} {
		res := runCmdE2E(t, e2eBinary, dir, env, nil, tc.args...)
		if res.code != 1 || res.stdout != "" {
			t.Errorf("%s = code %d stdout %q stderr %q, want exit 1 with empty stdout", tc.name, res.code, res.stdout, res.stderr)
		}
		if tc.forbid != "" && strings.Contains(res.stderr, tc.forbid) {
			t.Errorf("%s stderr leaked path marker %q: %q", tc.name, tc.forbid, res.stderr)
		}
	}
}

func TestE2ERulesTestDoesNotAutoLoadRepoOrgOrEnvLayers(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()
	suppliedRules := writeE2EFile(t, dir, "supplied.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	// Repo rules layer present in cwd (must not be auto-loaded).
	writeE2EFile(t, dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"repo-auto-rule","pattern":"repo-probe-[a-z]+","type":"secret"}]}`)
	// Org config pointer present in cwd (must not be auto-loaded).
	writeE2EFile(t, dir, ".promptreceipts.json",
		`{"orgRules":{"source":"file:///synthetic/org.git","path":"rules.json","commit":"`+strings.Repeat("a", 40)+`","sha256":"sha256:`+strings.Repeat("b", 64)+`"}}`)
	// Local env override present (must not be auto-loaded by rules test).
	envRules := writeE2EFile(t, dir, "env-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"env-auto-rule","pattern":"local-probe-[a-z]+","type":"password"}]}`)
	samplesPath := writeE2EFile(t, dir, "samples.txt",
		"Use ACME_FAKEFAKEFAKEFAKEFAKE repo-probe-aaaa local-probe-bbbb sk-CORPUSfakekey000000000000000000000000\n")

	res := runCmdE2E(t, e2eBinary, dir, withEnv(env, "PROMPTRECEIPTS_RULES_FILE="+envRules), nil,
		"rules", "test", suppliedRules, samplesPath, "--json")
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("rules test = code %d stderr %q stdout %s", res.code, res.stderr, res.stdout)
	}
	var report rulesTestJSONReport
	if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
		t.Fatalf("json output invalid: %v\n%s", err, res.stdout)
	}
	if len(report.Results) != 1 {
		t.Fatalf("results = %+v", report.Results)
	}
	r := report.Results[0]
	if r.RuleMatches["repo-auto-rule"] != 0 || r.RuleMatches["env-auto-rule"] != 0 {
		t.Errorf("rules test auto-loaded repo/env rules: %v", r.RuleMatches)
	}
	if r.RuleMatches["acme-internal-token"] != 1 {
		t.Errorf("supplied rule not matched: %v", r.RuleMatches)
	}
	if r.TotalPlaceholders != 2 || r.Placeholders["token"] != 1 || r.Placeholders["api-key"] != 1 {
		t.Errorf("placeholder counts = %v total %d, want only token=1 api-key=1 (no repo/env/org rules)", r.Placeholders, r.TotalPlaceholders)
	}
	for _, id := range []string{"repo-auto-rule", "env-auto-rule"} {
		for _, flag := range append(append([]string{}, report.MatchEverythingRules...), report.MatchNothingRules...) {
			if flag == id {
				t.Errorf("rules test auto-loaded layer rule id %q in flags", id)
			}
		}
	}
	// Raw sample text must not be echoed.
	for _, secret := range []string{"ACME_FAKEFAKEFAKEFAKEFAKE", "repo-probe-aaaa", "local-probe-bbbb", "sk-CORPUSfakekey"} {
		if strings.Contains(res.stdout, secret) {
			t.Errorf("output echoed raw sample value %q:\n%s", secret, res.stdout)
		}
	}
}
