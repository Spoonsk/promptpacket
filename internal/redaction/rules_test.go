package redaction

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustParseRules(t *testing.T, body string) *RuleSet {
	t.Helper()
	set, err := ParseRulesBytes([]byte(body))
	if err != nil {
		t.Fatalf("ParseRulesBytes: %v", err)
	}
	return set
}

func rulesJSON(rules string) string {
	return `{"schemaVersion":"` + RulesSchemaVersion + `","rules":` + rules + `}`
}

func TestParseRulesValidEmptyAndWarnings(t *testing.T) {
	empty := mustParseRules(t, rulesJSON(`[]`))
	if empty.RuleCount() != 0 || len(empty.RuleIDs()) != 0 {
		t.Fatalf("empty rules = count %d ids %v", empty.RuleCount(), empty.RuleIDs())
	}

	set := mustParseRules(t, rulesJSON(`[
		{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"},
		{"id":"never-matches","pattern":"NEVERMATCH_[0-9]{8}","type":"secret"}
	]`))
	if set.RuleCount() != 2 {
		t.Fatalf("rule count = %d, want 2", set.RuleCount())
	}
	ids := set.RuleIDs()
	if len(ids) != 2 || ids[0] != "acme-internal-token" || ids[1] != "never-matches" {
		t.Errorf("RuleIDs = %v", ids)
	}
	if len(set.Warnings) != 1 || !strings.Contains(set.Warnings[0], "never-matches") || !strings.Contains(set.Warnings[0], "match-nothing") {
		t.Errorf("warnings = %v, want one match-nothing advisory naming the rule id", set.Warnings)
	}
	for _, w := range set.Warnings {
		if strings.Contains(w, "NEVERMATCH_[0-9]{8}") {
			t.Errorf("warning echoed rule pattern: %q", w)
		}
	}
}

func TestParseRulesStrictRejections(t *testing.T) {
	validRule := `{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}`
	manyRules := func(n int) string {
		rules := make([]string, 0, n)
		for i := 0; i < n; i++ {
			rules = append(rules, fmt.Sprintf(`{"id":"r%d","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}`, i))
		}
		return rulesJSON("[" + strings.Join(rules, ",") + "]")
	}
	tooLongID := strings.Repeat("a", MaxRuleIDLength+1)
	tooLongPattern := strings.Repeat("A", MaxRulePatternLength+1)
	huge := `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[],"pad":"` + strings.Repeat("x", MaxRulesFileBytes) + `"}`
	badRegexPattern := "SYNTHETIC_SECRET_PATTERN_XYZ_["
	cases := []struct {
		name   string
		body   string
		want   string
		forbid []string
	}{
		{"empty file", "", "empty", nil},
		{"non-object array", "[]", "JSON object", nil},
		{"non-object null", "null", "JSON object", nil},
		{"missing schemaVersion", `{"rules":[]}`, "schemaVersion", nil},
		{"wrong schemaVersion", `{"schemaVersion":"promptreceipts-rules/9.9","rules":[]}`, "schemaVersion", nil},
		{"missing rules", `{"schemaVersion":"` + RulesSchemaVersion + `"}`, "rules field is required", nil},
		{"null rules", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":null}`, "rules field is required", nil},
		{"rules wrong type", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":{}}`, "JSON", nil},
		{"rules wrong type marker", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":"MARKER_WRONG_RULES_TYPE"}`, "JSON", []string{"MARKER_WRONG_RULES_TYPE"}},
		{"unknown root field", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[],"extra":true}`, "unknown field", nil},
		{"unknown root field marker", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[],"MARKER_UNKNOWN_ROOT_FIELD":1}`, "unknown field", []string{"MARKER_UNKNOWN_ROOT_FIELD"}},
		{"unknown rule field", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","extra":1}]`), "unknown field", nil},
		{"unknown rule field marker", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","MARKER_UNKNOWN_RULE_FIELD":1}]`), "unknown field", []string{"MARKER_UNKNOWN_RULE_FIELD"}},
		{"trailing data", rulesJSON(`[`+validRule+`]`) + ` {}`, "trailing data", nil},
		{"duplicate root schemaVersion key", `{"schemaVersion":"` + RulesSchemaVersion + `","schemaVersion":"` + RulesSchemaVersion + `","rules":[]}`, "duplicate JSON object key", nil},
		{"duplicate root rules key", `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[],"rules":[` + validRule + `]}`, "duplicate JSON object key", nil},
		{"duplicate rule id field", rulesJSON(`[{"id":"acme","id":"other","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "duplicate JSON object key", nil},
		{"duplicate rule pattern field", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]`), "duplicate JSON object key", nil},
		{"duplicate rule type field", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","type":"secret"}]`), "duplicate JSON object key", nil},
		{"duplicate case-variant root key", `{"schemaVersion":"` + RulesSchemaVersion + `","Rules":[],"rules":[]}`, "duplicate JSON object key", nil},
		{"duplicate case-variant rule id field", rulesJSON(`[{"id":"acme","ID":"other","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "duplicate JSON object key", nil},
		{"duplicate case-variant rule pattern field", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","Pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]`), "duplicate JSON object key", nil},
		{"duplicate case-variant rule type field", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","Type":"secret"}]`), "duplicate JSON object key", nil},
		{"duplicate marker key", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","MARKER_DUP_KEY":1,"MARKER_DUP_KEY":2}]`), "duplicate JSON object key", []string{"MARKER_DUP_KEY"}},
		{"duplicate id", rulesJSON(`[` + validRule + `,{"id":"acme","pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]`), "duplicate rule id", nil},
		{"missing id", rulesJSON(`[{"pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "id is required", nil},
		{"bad id space", rulesJSON(`[{"id":"bad id","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "id must match", nil},
		{"bad id leading dash", rulesJSON(`[{"id":"-bad","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "id must match", nil},
		{"bad id marker value not echoed", rulesJSON(`[{"id":"MARKER BAD ID","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "id must match", []string{"MARKER BAD ID"}},
		{"id too long", rulesJSON(`[{"id":"` + tooLongID + `","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]`), "maximum length", nil},
		{"missing pattern", rulesJSON(`[{"id":"acme","type":"token"}]`), "pattern is required", nil},
		{"pattern too long", rulesJSON(`[{"id":"acme","pattern":"` + tooLongPattern + `","type":"token"}]`), "maximum length", nil},
		{"invalid regexp", rulesJSON(`[{"id":"acme","pattern":"` + badRegexPattern + `","type":"token"}]`), "invalid regular expression syntax", []string{badRegexPattern}},
		{"matches empty", rulesJSON(`[{"id":"acme","pattern":"a*","type":"token"}]`), "empty string", nil},
		{"matches everything dot", rulesJSON(`[{"id":"acme","pattern":".+","type":"token"}]`), "match-everything", nil},
		{"matches everything class", rulesJSON(`[{"id":"acme","pattern":"[A-Za-z0-9._-]+","type":"token"}]`), "match-everything", nil},
		{"missing type", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}"}]`), "type is required", nil},
		{"unknown type", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"customer-label"}]`), "unknown placeholder type", nil},
		{"unknown type marker", rulesJSON(`[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_UNTRUSTED_TYPE"}]`), "unknown placeholder type", []string{"MARKER_UNTRUSTED_TYPE"}},
		{"too many rules", manyRules(MaxCustomRules + 1), "maximum is", nil},
		{"too large file", huge, "maximum size", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := ParseRulesBytes([]byte(tc.body))
			if err == nil {
				t.Fatalf("accepted invalid rules: set=%+v", set)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), badRegexPattern) {
				t.Errorf("error leaked raw pattern text: %q", err.Error())
			}
			for _, marker := range tc.forbid {
				if strings.Contains(err.Error(), marker) {
					t.Errorf("error echoed untrusted marker %q: %q", marker, err.Error())
				}
			}
		})
	}
	if _, err := ParseRulesBytes([]byte(manyRules(MaxCustomRules))); err != nil {
		t.Errorf("max rules count rejected: %v", err)
	}
}

func TestParseRulesZeroWidthAssertionPatterns(t *testing.T) {
	// Pure zero-width assertion patterns cannot redact (zero-length matches)
	// and are rejected as empty-string matches; a pattern using a boundary plus
	// a real literal (which matches probe #2) remains valid.
	rejected := []string{`\\b`, `\\B`, `^`, `$`, `(?m)^`, `(?m)$`, `foo|`, `a?`, `(?i)`}
	for _, pat := range rejected {
		t.Run(pat, func(t *testing.T) {
			body := `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[{"id":"zero","pattern":"` + pat + `","type":"token"}]}`
			if _, err := ParseRulesBytes([]byte(body)); err == nil {
				t.Fatalf("zero-width/empty-match pattern %q accepted", pat)
			} else if !strings.Contains(err.Error(), "empty string") {
				t.Errorf("pattern %q error = %q, want empty-string rejection", pat, err.Error())
			}
		})
	}
	if _, err := ParseRulesBytes([]byte(`{"schemaVersion":"` + RulesSchemaVersion + `","rules":[{"id":"anchored","pattern":"\\bACME","type":"token"}]}`)); err != nil {
		t.Errorf("pattern with zero-width assertion plus literal rejected: %v", err)
	}
}

func TestLoadRulesFileErrorsAreValueFree(t *testing.T) {
	marker := "MARKER_UNTRUSTED_PATH_123"
	missing := filepath.Join(t.TempDir(), marker+".json")
	if _, err := LoadRulesFile(missing); err == nil {
		t.Fatal("missing rules file accepted")
	} else {
		if !strings.Contains(err.Error(), "could not be read") {
			t.Errorf("missing file error = %q, want fixed reason category", err.Error())
		}
		if strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), filepath.Dir(missing)) {
			t.Errorf("missing file error leaked raw path/OS detail: %q", err.Error())
		}
	}
	dir := filepath.Join(t.TempDir(), marker)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRulesFile(dir); err == nil {
		t.Fatal("directory rules path accepted")
	} else if strings.Contains(err.Error(), marker) {
		t.Errorf("directory error leaked path: %q", err.Error())
	}
	invalidBody := `{"schemaVersion":"` + RulesSchemaVersion + `","rules":[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_FILE_TYPE"}]}`
	invalidPath := filepath.Join(t.TempDir(), marker+"-invalid.json")
	if err := os.WriteFile(invalidPath, []byte(invalidBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRulesFile(invalidPath); err == nil {
		t.Fatal("invalid rules file accepted")
	} else {
		for _, forbid := range []string{marker, "MARKER_FILE_TYPE"} {
			if strings.Contains(err.Error(), forbid) {
				t.Errorf("invalid rules error leaked marker %q: %q", forbid, err.Error())
			}
		}
	}
}

func TestRedactWithRulesAdditiveAndBuiltinsWinOverlaps(t *testing.T) {
	set := mustParseRules(t, rulesJSON(`[
		{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}
	]`))
	// The custom-format values in earlier tests are synthetic and low-entropy.
	input := "Use ACME_PROBE0000000000000000 with sk-CORPUSfakekey000000000000000000000000 for the call"
	res, err := RedactWithRules(input, set)
	if err != nil {
		t.Fatalf("RedactWithRules: %v", err)
	}
	if strings.Contains(res.Text, "ACME_PROBE") || strings.Contains(res.Text, "sk-CORPUSfakekey") {
		t.Errorf("raw synthetic values survived: %q", res.Text)
	}
	if res.Counts[TypeToken] == 0 {
		t.Errorf("custom token placeholder missing: %q counts=%v", res.Text, res.Counts)
	}
	if res.Counts[TypeAPIKey] == 0 {
		t.Errorf("built-in api-key placeholder missing: %q counts=%v", res.Text, res.Counts)
	}
	if !strings.Contains(res.Text, Placeholder(TypeToken)) || !strings.Contains(res.Text, Placeholder(TypeAPIKey)) {
		t.Errorf("expected token and api-key placeholders in %q", res.Text)
	}
	// The rule id is diagnostic only and never rendered into placeholders.
	if strings.Contains(res.Text, "acme-internal-token") {
		t.Errorf("rule id rendered into output: %q", res.Text)
	}

	// A custom rule overlapping a built-in span must not weaken/retype it.
	overlap := mustParseRules(t, rulesJSON(`[
		{"id":"overlap-key","pattern":"sk-[A-Za-z0-9_-]+","type":"token"}
	]`))
	ov, err := RedactWithRules("key sk-CORPUSfakekey000000000000000000000000", overlap)
	if err != nil {
		t.Fatalf("overlap RedactWithRules: %v", err)
	}
	if strings.Contains(ov.Text, Placeholder(TypeToken)) {
		t.Errorf("custom overlap retyped built-in api-key: %q", ov.Text)
	}
	if !strings.Contains(ov.Text, Placeholder(TypeAPIKey)) {
		t.Errorf("built-in api-key placeholder missing on overlap: %q", ov.Text)
	}
	if _, ok := ov.Counts[TypeAPIKey]; !ok || ov.Counts[TypeAPIKey] != 1 {
		t.Errorf("built-in count = %v, want api-key=1", ov.Counts)
	}

	// Existing placeholders stay atomic: rules cannot span into or mangle one.
	atomic := mustParseRules(t, rulesJSON(`[
		{"id":"whole-placeholder","pattern":"\\[REDACTED:[^\\]]+\\]","type":"secret"},
		{"id":"label-word","pattern":"REDACTED","type":"password"},
		{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}
	]`))
	prior := "keep [REDACTED:api-key] and ACME_PROBE0000000000000000"
	pa, err := RedactWithRules(prior, atomic)
	if err != nil {
		t.Fatalf("atomic RedactWithRules: %v", err)
	}
	if !strings.Contains(pa.Text, "[REDACTED:api-key]") {
		t.Errorf("existing placeholder mangled: %q", pa.Text)
	}
	if strings.Count(pa.Text, "REDACTED") != 2 {
		t.Errorf("placeholder re-redacted/doubled: %q", pa.Text)
	}
	if strings.Contains(pa.Text, "ACME_PROBE") {
		t.Errorf("custom rule next to placeholder not applied: %q", pa.Text)
	}
}

func TestRedactWithRulesIdempotentAndLayered(t *testing.T) {
	repoSet := mustParseRules(t, rulesJSON(`[
		{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}
	]`))
	// Layer combos include an org rule that also matches a validation probe.
	orgSet := mustParseRules(t, rulesJSON(`[
		{"id":"org-probe","pattern":"token-probe-[A-Za-z0-9-]+","type":"credential"}
	]`))
	input := "Use ACME_FAKEFAKEFAKEFAKEFAKE and token-probe-aaaa-aaaa and sk-CORPUSfakekey000000000000000000000000"
	first, err := RedactWithRules(input, repoSet, orgSet)
	if err != nil {
		t.Fatalf("RedactWithRules: %v", err)
	}
	if first.Counts[TypeToken] == 0 || first.Counts[TypeCredential] == 0 || first.Counts[TypeAPIKey] == 0 {
		t.Fatalf("layered counts = %v, want token+credential+api-key", first.Counts)
	}
	if strings.Contains(first.Text, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(first.Text, "token-probe-") || strings.Contains(first.Text, "sk-CORPUSfakekey") {
		t.Errorf("raw synthetic values survived layered pass: %q", first.Text)
	}
	second, err := RedactWithRules(first.Text, repoSet, orgSet)
	if err != nil {
		t.Fatalf("second RedactWithRules: %v", err)
	}
	if second.Text != first.Text {
		t.Errorf("not idempotent:\nfirst:  %q\nsecond: %q", first.Text, second.Text)
	}
	if second.Total() != 0 {
		t.Errorf("second pass inserted placeholders: %v", second.Counts)
	}

	// Empty/absent custom sets keep exact built-in behavior.
	empty := mustParseRules(t, rulesJSON(`[]`))
	builtin, err := Redact(input)
	if err != nil {
		t.Fatal(err)
	}
	withEmpty, err := RedactWithRules(input, empty)
	if err != nil {
		t.Fatal(err)
	}
	if builtin.Text != withEmpty.Text {
		t.Errorf("empty rule set changed built-in output: %q vs %q", builtin.Text, withEmpty.Text)
	}
}

func TestRedactWithRulesDeterministicTieAndMatchCounts(t *testing.T) {
	// Two rules matching the same span: first rule in file/layer order wins.
	set := mustParseRules(t, rulesJSON(`[
		{"id":"first","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"},
		{"id":"second","pattern":"ACME_PROBE0000[0-9]{10}","type":"credential"}
	]`))
	input := "plain ACME_PROBE0000000000000000 and x"
	for i := 0; i < 3; i++ {
		res, err := RedactWithRules(input, set)
		if err != nil {
			t.Fatal(err)
		}
		if res.Text != "plain [REDACTED:token] and x" {
			t.Fatalf("deterministic/tie output = %q", res.Text)
		}
	}
	counts := set.MatchCounts(input)
	if counts["first"] != 1 {
		t.Errorf("MatchCounts = %v, want first=1", counts)
	}
	if _, ok := counts["second"]; !ok {
		t.Errorf("MatchCounts missing overlapping raw match: %v", counts)
	}
	placeholderCounts := set.MatchCounts("plain [REDACTED:token] text")
	for id, n := range placeholderCounts {
		if n != 0 {
			t.Errorf("MatchCounts counted placeholder text for %s: %d", id, n)
		}
	}
}

func TestParseRulesFileSizeAndJSONRoundTripSanity(t *testing.T) {
	// Sanity check that a valid rules document marshals back to the strict shape.
	doc := map[string]any{
		"schemaVersion": RulesSchemaVersion,
		"rules": []map[string]string{
			{"id": "acme", "pattern": "ACME_[A-Za-z0-9]{16,}", "type": "token"},
		},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRulesBytes(data); err != nil {
		t.Fatalf("marshaled valid document rejected: %v", err)
	}
}
