package corpus

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Spoonsk/promptpacket/internal/redaction"
)

func TestEmbeddedCorpusCoversRequiredCategories(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	topCounts := map[string]int{}
	nearCounts := map[string]int{}
	passwordCount := 0
	for _, c := range cases {
		top := c.Category
		if i := strings.Index(top, "/"); i >= 0 {
			top = top[:i]
		}
		topCounts[top]++
		if c.AcceptableLoss {
			nearCounts[c.Category]++
		}
		if c.Category == "credentials/password" {
			passwordCount++
		}
	}

	// Acceptance criteria: every scope category has multiple shapes.
	requiredTop := []string{
		"credentials", "api-keys", "tokens", "connection-strings", "urls",
		"env-dump", "tool-output", "base64", "context-keyword", "usernames",
		"internal-hostnames", "config", "near-misses",
	}
	for _, top := range requiredTop {
		if topCounts[top] < 2 {
			t.Errorf("top-level category %q has %d cases, want at least 2 shapes", top, topCounts[top])
		}
	}
	if passwordCount < 2 {
		t.Errorf("credentials/password has %d cases, want at least 2 shapes", passwordCount)
	}
	requiredNear := []string{
		"near-misses/sha", "near-misses/uuid", "near-misses/example-key",
		"near-misses/public-url", "near-misses/public-cert",
	}
	for _, cat := range requiredNear {
		if nearCounts[cat] < 1 {
			t.Errorf("near-miss category %q missing or empty", cat)
		}
	}
	if len(cases) < 50 {
		t.Errorf("embedded corpus has %d cases, want a broad corpus (>= 50)", len(cases))
	}
}

func TestEmbeddedCorpusIsSyntheticMarkedAndIdempotent(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, c := range cases {
		if !hasSyntheticMarker(c.Prompt) {
			t.Errorf("%s: prompt lacks a synthetic marker", c.ID)
		}
		first, err := redaction.Redact(c.Prompt)
		if err != nil {
			t.Fatalf("%s: first Redact error: %v", c.ID, err)
		}
		if first.Counts == nil {
			t.Errorf("%s: first Redact Counts is nil", c.ID)
		}
		second, err := redaction.Redact(first.Text)
		if err != nil {
			t.Fatalf("%s: second Redact error: %v", c.ID, err)
		}
		if second.Text != first.Text {
			t.Errorf("%s: redaction is not idempotent:\n first: %q\nsecond: %q", c.ID, first.Text, second.Text)
		}
		if second.Total() != 0 {
			t.Errorf("%s: second redaction pass inserted %d placeholders", c.ID, second.Total())
		}
	}
}

func TestEvaluateAndReportMechanics(t *testing.T) {
	cases := []Case{
		{
			ID:                   "credentials/password/pass",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "synthetic example SECRET-ONE",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"SECRET-ONE"},
		},
		{
			ID:                   "credentials/password/no-placeholder",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "synthetic example SECRET-TWO",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"SECRET-TWO"},
		},
		{
			ID:                   "credentials/password/extra-redaction-ok",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "synthetic example SECRET-THREE",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"SECRET-THREE"},
		},
		{
			ID:                   "credentials/password/placeholder-but-value-survived",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "synthetic example SECRET-FOUR",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"SECRET-FOUR"},
		},
		{
			ID:             "near-misses/uuid/ok",
			Category:       "near-misses/uuid",
			Description:    "synthetic example",
			Prompt:         "Example near miss untouched",
			AcceptableLoss: true,
		},
		{
			ID:             "near-misses/sha/over",
			Category:       "near-misses/sha",
			Description:    "synthetic example",
			Prompt:         "Example near miss over-redacted",
			AcceptableLoss: true,
		},
	}

	responses := map[string]redaction.Result{
		"synthetic example SECRET-ONE":    {Text: "synthetic example [REDACTED:password]", Counts: map[redaction.Type]int{redaction.TypePassword: 1}},
		"synthetic example SECRET-TWO":    {Text: "synthetic example SECRET-TWO", Counts: map[redaction.Type]int{}},
		"synthetic example SECRET-THREE":  {Text: "synthetic example [REDACTED:password] [REDACTED:secret]", Counts: map[redaction.Type]int{redaction.TypePassword: 1, redaction.TypeSecret: 1}},
		"synthetic example SECRET-FOUR":   {Text: "synthetic example [REDACTED:password] SECRET-FOUR", Counts: map[redaction.Type]int{redaction.TypePassword: 1}},
		"Example near miss untouched":     {Text: "Example near miss untouched", Counts: map[redaction.Type]int{}},
		"Example near miss over-redacted": {Text: "[REDACTED:secret]", Counts: map[redaction.Type]int{redaction.TypeSecret: 1}},
	}
	redact := func(in string) (redaction.Result, error) {
		res, ok := responses[in]
		if !ok {
			return redaction.Result{}, errors.New("unexpected prompt")
		}
		return res, nil
	}

	report, err := Evaluate(cases, redact)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if report.SecretCases != 4 || report.NearMissCases != 2 {
		t.Fatalf("SecretCases=%d NearMissCases=%d, want 4 and 2", report.SecretCases, report.NearMissCases)
	}
	if len(report.Categories) != 1 {
		t.Fatalf("Categories = %+v, want 1 category", report.Categories)
	}
	if got := report.Categories[0]; got.Category != "credentials/password" || got.Total != 4 || got.Caught != 2 {
		t.Errorf("category stats = %+v, want credentials/password total=4 caught=2", got)
	}
	if len(report.Misses) != 2 {
		t.Fatalf("Misses = %+v, want 2 misses", report.Misses)
	}
	for _, m := range report.Misses {
		switch m.CaseID {
		case "credentials/password/no-placeholder":
			if m.Missing["password"] != 1 {
				t.Errorf("no-placeholder miss Missing = %v, want password=1", m.Missing)
			}
			if m.SurvivedSyntheticSecrets != 1 {
				t.Errorf("no-placeholder miss survived = %d, want 1", m.SurvivedSyntheticSecrets)
			}
		case "credentials/password/placeholder-but-value-survived":
			if len(m.Missing) != 0 {
				t.Errorf("survived-value miss Missing = %v, want empty (placeholder present)", m.Missing)
			}
			if m.SurvivedSyntheticSecrets != 1 {
				t.Errorf("survived-value miss survived = %d, want 1", m.SurvivedSyntheticSecrets)
			}
		default:
			t.Errorf("unexpected miss %s", m.CaseID)
		}
	}

	if len(report.NearMissCategories) != 2 {
		t.Fatalf("NearMissCategories = %+v, want 2 categories", report.NearMissCategories)
	}
	for _, nm := range report.NearMissCategories {
		switch nm.Category {
		case "near-misses/uuid":
			if nm.Total != 1 || nm.OverRedacted != 0 {
				t.Errorf("uuid near-miss stats = %+v, want total=1 over-redacted=0", nm)
			}
		case "near-misses/sha":
			if nm.Total != 1 || nm.OverRedacted != 1 {
				t.Errorf("sha near-miss stats = %+v, want total=1 over-redacted=1", nm)
			}
		default:
			t.Errorf("unexpected near-miss category %s", nm.Category)
		}
	}
	if len(report.NearMissDetails) != 2 {
		t.Fatalf("NearMissDetails = %+v, want 2 details", report.NearMissDetails)
	}

	var buf bytes.Buffer
	if err := WriteReport(&buf, report); err != nil {
		t.Fatalf("WriteReport: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Secret-bearing cases: 4 in 1 categories",
		"credentials/password",
		"50.0%",
		"Near-miss cases (acceptable-loss; over-redaction is not a failure): 2 in 2 categories",
		"[MISS] credentials/password/no-placeholder [credentials/password] expected {password=1}; actual {none}; missing {password=1}; survived synthetic values=1",
		"[OVER] near-misses/sha/over [near-misses/sha] over-redacted (secret=1)",
		"[OK]   near-misses/uuid/ok [near-misses/uuid] untouched",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	for _, secret := range []string{"SECRET-ONE", "SECRET-TWO", "SECRET-THREE", "SECRET-FOUR"} {
		if strings.Contains(out, secret) {
			t.Errorf("report leaked synthetic secret %q", secret)
		}
	}
}

func TestEvaluateEngineErrorNamesCaseWithoutLeakingPrompt(t *testing.T) {
	cases := []Case{{
		ID:                   "example/engine-error",
		Category:             "example-category",
		Description:          "synthetic example",
		Prompt:               "synthetic example CORPUS-TOP-SECRET-999",
		ExpectedPlaceholders: map[string]int{"password": 1},
	}}
	_, err := Evaluate(cases, func(string) (redaction.Result, error) {
		return redaction.Result{}, errors.New("engine exploded")
	})
	if err == nil {
		t.Fatal("Evaluate error = nil, want engine error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "example/engine-error") {
		t.Errorf("error missing case id: %v", err)
	}
	if !strings.Contains(msg, "engine exploded") {
		t.Errorf("error missing engine error text: %v", err)
	}
	if strings.Contains(msg, "CORPUS-TOP-SECRET-999") {
		t.Errorf("error leaked prompt value: %v", err)
	}
}

func validSecretCase() Case {
	return Case{
		ID:                   "credentials/password/base",
		Category:             "credentials/password",
		Description:          "synthetic example case",
		Prompt:               "The password is SYNTHVALUE123 for the synthetic example.",
		ExpectedPlaceholders: map[string]int{"password": 1},
		SyntheticSecrets:     []string{"SYNTHVALUE123"},
	}
}

func validNearMissCase() Case {
	return Case{
		ID:             "near-misses/uuid/example",
		Category:       "near-misses/uuid",
		Description:    "synthetic example near miss",
		Prompt:         "Example synthetic id value",
		AcceptableLoss: true,
	}
}

func TestValidateAcceptsValidCases(t *testing.T) {
	if err := Validate([]Case{validSecretCase(), validNearMissCase()}); err != nil {
		t.Fatalf("Validate valid cases = %v, want nil", err)
	}
}

func TestValidateRejectsMalformedCases(t *testing.T) {
	mutate := func(fn func(*Case)) []Case {
		c := validSecretCase()
		fn(&c)
		return []Case{c}
	}
	near := func(fn func(*Case)) []Case {
		c := validNearMissCase()
		fn(&c)
		return []Case{c}
	}

	tests := []struct {
		name    string
		cases   []Case
		wantSub string
	}{
		{"no-cases", nil, "no cases"},
		{"missing-id", mutate(func(c *Case) { c.ID = "" }), "missing id"},
		{"bad-id-slug", mutate(func(c *Case) { c.ID = "Bad ID!" }), "id must be a lowercase slug"},
		{"duplicate-id", []Case{validSecretCase(), validSecretCase()}, "duplicate id"},
		{"missing-category", mutate(func(c *Case) { c.Category = "" }), "missing category"},
		{"bad-category-slug", mutate(func(c *Case) { c.Category = "Credentials/PASSWORD" }), "category must be a lowercase slug"},
		{"missing-description", mutate(func(c *Case) { c.Description = " " }), "missing description"},
		{"missing-prompt", mutate(func(c *Case) { c.Prompt = "  " }), "missing prompt"},
		{"missing-synthetic-marker", mutate(func(c *Case) {
			c.Prompt = "The password is SYNTHVALUE123"
		}), "synthetic marker"},
		{"secret-case-missing-expected", mutate(func(c *Case) { c.ExpectedPlaceholders = nil }), "must declare expectedPlaceholders"},
		{"unknown-placeholder-type", mutate(func(c *Case) {
			c.ExpectedPlaceholders = map[string]int{"bogus": 1}
		}), "not in the redaction vocabulary"},
		{"zero-expected-count", mutate(func(c *Case) {
			c.ExpectedPlaceholders = map[string]int{"password": 0}
		}), "must be positive"},
		{"near-miss-without-acceptable-loss", []Case{{
			ID:                   "near-misses/uuid/x",
			Category:             "near-misses/uuid",
			Description:          "example",
			Prompt:               "Example prompt",
			ExpectedPlaceholders: map[string]int{"secret": 1},
			SyntheticSecrets:     []string{"Example"},
		}}, "must set acceptableLoss true"},
		{"acceptable-loss-outside-near-misses", mutate(func(c *Case) { c.AcceptableLoss = true }),
			"only valid for near-misses/ categories"},
		{"acceptable-loss-with-expected", near(func(c *Case) {
			c.ExpectedPlaceholders = map[string]int{"secret": 1}
		}), "must not declare expectedPlaceholders"},
		{"acceptable-loss-with-synthetic-secrets", near(func(c *Case) {
			c.SyntheticSecrets = []string{"Example"}
		}), "must not declare syntheticSecrets"},
		{"synthetic-secret-not-in-prompt", mutate(func(c *Case) {
			c.SyntheticSecrets = []string{"NOT-IN-PROMPT"}
		}), "does not appear verbatim in the prompt"},
		{"synthetic-secret-too-short", mutate(func(c *Case) {
			c.SyntheticSecrets = []string{"abc"}
		}), "too short"},
		{"synthetic-secret-too-short-five", mutate(func(c *Case) {
			c.Prompt = "The password is SYNTHVALUE123 abcde for the synthetic example."
			c.SyntheticSecrets = []string{"abcde"}
		}), "minimum 6 characters"},
		{"synthetic-secret-is-placeholder", mutate(func(c *Case) {
			c.Prompt = "Example [REDACTED:password] SYNTHVALUE123"
			c.SyntheticSecrets = []string{"[REDACTED:password]"}
		}), "must be a synthetic value, not a placeholder"},
		{"synthetic-secret-overlaps-placeholder-vocabulary", mutate(func(c *Case) {
			c.SyntheticSecrets = []string{"password"}
		}), "overlaps the placeholder vocabulary"},
		{"synthetic-secret-overlaps-placeholder-substring", mutate(func(c *Case) {
			c.Prompt = "The password is SYNTHVALUE123 for the synthetic example api-key."
			c.SyntheticSecrets = []string{"api-key"}
		}), "overlaps the placeholder vocabulary"},
		{"synthetic-secret-overlaps-marker-word", mutate(func(c *Case) {
			c.SyntheticSecrets = []string{"example"}
		}), "overlaps a synthetic marker word"},
		{"synthetic-secret-overlaps-marker-substring", mutate(func(c *Case) {
			c.Prompt = "The password is SYNTHVALUE123 for the synthetic fixture example."
			c.SyntheticSecrets = []string{"fixtur"}
		}), "overlaps a synthetic marker word"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.cases)
			if err == nil {
				t.Fatalf("Validate = nil, want error containing %q", tt.wantSub)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("Validate error = %q, want substring %q", err.Error(), tt.wantSub)
			}
			if strings.Contains(err.Error(), "SYNTHVALUE123") {
				t.Errorf("Validate error leaked a prompt/synthetic value: %q", err.Error())
			}
		})
	}
}

func TestSurvivedSyntheticSecretsIgnoresPlaceholderText(t *testing.T) {
	if got := stripPlaceholders("a[REDACTED:api-key]b[REDACTED:secret]c"); got != "abc" {
		t.Errorf("stripPlaceholders = %q, want %q", got, "abc")
	}
	// A synthetic literal that happens to be a substring of placeholder text
	// must not count as surviving redaction.
	if got := survivedSyntheticSecrets("[REDACTED:password]", []string{"password"}); got != 0 {
		t.Errorf("survivedSyntheticSecrets(placeholder, password) = %d, want 0", got)
	}
	if got := survivedSyntheticSecrets("[REDACTED:api-key] and CORPUS-SECRET", []string{"CORPUS-SECRET"}); got != 1 {
		t.Errorf("survivedSyntheticSecrets = %d, want 1", got)
	}
	if got := survivedSyntheticSecrets("plain text snippet", []string{"plain"}); got != 1 {
		t.Errorf("survivedSyntheticSecrets(plain) = %d, want 1", got)
	}
}

func TestValidateErrorDoesNotEchoOverlapValues(t *testing.T) {
	cases := []Case{
		{
			ID:                   "credentials/echo-check",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "The password is SYNTHVALUE123 for the synthetic example password.",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"password"},
		},
		{
			ID:                   "credentials/echo-check-marker",
			Category:             "credentials/password",
			Description:          "synthetic example",
			Prompt:               "The password is SYNTHVALUE123 for the synthetic example.",
			ExpectedPlaceholders: map[string]int{"password": 1},
			SyntheticSecrets:     []string{"example"},
		},
	}
	for _, c := range cases {
		err := Validate([]Case{c})
		if err == nil {
			t.Fatalf("%s: Validate = nil, want error", c.ID)
		}
		for _, secret := range c.SyntheticSecrets {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("%s: Validate error echoes synthetic secret %q: %v", c.ID, secret, err)
			}
		}
		if strings.Contains(err.Error(), "SYNTHVALUE123") {
			t.Errorf("%s: Validate error echoes prompt value: %v", c.ID, err)
		}
	}
}

func TestLoadFSValidOrderAndMalformedFiles(t *testing.T) {
	validCaseJSON := func(id, category, secret string) string {
		return `{
  "id": "` + id + `",
  "category": "` + category + `",
  "description": "synthetic example",
  "prompt": "synthetic example ` + secret + `",
  "expectedPlaceholders": {"password": 1},
  "syntheticSecrets": ["` + secret + `"]
}`
	}

	t.Run("sorted-order", func(t *testing.T) {
		f := fstest.MapFS{
			"cases/b.json": &fstest.MapFile{Data: []byte(`{"cases":[` + validCaseJSON("credentials/password/two", "credentials/password", "SYNTH-TWO") + `]}`)},
			"cases/a.json": &fstest.MapFile{Data: []byte(`{"cases":[` + validCaseJSON("credentials/password/one", "credentials/password", "SYNTH-ONE") + `]}`)},
		}
		cases, err := LoadFS(f, "cases/*.json")
		if err != nil {
			t.Fatalf("LoadFS: %v", err)
		}
		if len(cases) != 2 || cases[0].ID != "credentials/password/one" || cases[1].ID != "credentials/password/two" {
			t.Fatalf("cases order = %+v, want sorted by file name (one then two)", cases)
		}
	})

	bad := []struct {
		name    string
		files   fstest.MapFS
		pattern string
		wantSub string
	}{
		{
			name:    "no-matching-files",
			files:   fstest.MapFS{},
			pattern: "cases/*.json",
			wantSub: "no files match",
		},
		{
			name:    "malformed-json",
			files:   fstest.MapFS{"cases/bad.json": &fstest.MapFile{Data: []byte(`{"cases":[`)}},
			pattern: "cases/*.json",
			wantSub: "parse cases/bad.json",
		},
		{
			name: "unknown-field",
			files: fstest.MapFS{"cases/bad.json": &fstest.MapFile{Data: []byte(
				`{"cases":[{"id":"x/y","category":"x","description":"example","prompt":"Example synthetic","expectedPlaceholders":{"password":1},"bogusField":true}]}`)}},
			pattern: "cases/*.json",
			wantSub: "unknown field",
		},
		{
			name: "trailing-data",
			files: fstest.MapFS{"cases/bad.json": &fstest.MapFile{Data: []byte(
				`{"cases":[` + validCaseJSON("credentials/password/two", "credentials/password", "SYNTH-TWO") + `]}{"cases":[]}`)}},
			pattern: "cases/*.json",
			wantSub: "trailing data",
		},
		{
			name:    "empty-cases",
			files:   fstest.MapFS{"cases/bad.json": &fstest.MapFile{Data: []byte(`{"cases":[]}`)}},
			pattern: "cases/*.json",
			wantSub: "has no cases",
		},
		{
			name: "duplicate-across-files",
			files: fstest.MapFS{
				"cases/a.json": &fstest.MapFile{Data: []byte(`{"cases":[` + validCaseJSON("credentials/password/dup", "credentials/password", "SYNTH-ONE") + `]}`)},
				"cases/b.json": &fstest.MapFile{Data: []byte(`{"cases":[` + validCaseJSON("credentials/password/dup", "credentials/password", "SYNTH-TWO") + `]}`)},
			},
			pattern: "cases/*.json",
			wantSub: "duplicate id",
		},
	}

	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadFS(tt.files, tt.pattern)
			if err == nil {
				t.Fatalf("LoadFS = nil error, want error containing %q", tt.wantSub)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("LoadFS error = %q, want substring %q", err.Error(), tt.wantSub)
			}
		})
	}
}

func TestEmbeddedCorpusReportNeverLeaksSyntheticValues(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	report, err := Evaluate(cases, redaction.Redact)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	var buf bytes.Buffer
	if err := WriteReport(&buf, report); err != nil {
		t.Fatalf("WriteReport: %v", err)
	}
	out := buf.String()
	for _, c := range cases {
		for _, secret := range c.SyntheticSecrets {
			if secret == "" {
				continue
			}
			if strings.Contains(out, secret) {
				t.Errorf("report leaked synthetic value for case %s", c.ID)
			}
		}
		if strings.Contains(out, c.Prompt) && len(c.Prompt) > 20 {
			t.Errorf("report leaked prompt text for case %s", c.ID)
		}
	}
}

func testCaseJSON(id, category, secret string) string {
	return `{
  "id": "` + id + `",
  "category": "` + category + `",
  "description": "synthetic example",
  "prompt": "synthetic example ` + secret + `",
  "expectedPlaceholders": {"password": 1},
  "syntheticSecrets": ["` + secret + `"]
}`
}

func TestLoadPathFileDirectoryOrderAndExample(t *testing.T) {
	dir := t.TempDir()
	casesDir := filepath.Join(dir, "cases")
	if err := os.MkdirAll(casesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) string {
		path := filepath.Join(casesDir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	bPath := write("b.json", `{"cases":[`+testCaseJSON("credentials/password/two", "credentials/password", "SYNTH-TWO")+`]}`)
	write("a.json", `{"cases":[`+testCaseJSON("credentials/password/one", "credentials/password", "SYNTH-ONE")+`]}`)
	write("notes.txt", "not a case file")

	got, err := LoadPath(casesDir)
	if err != nil {
		t.Fatalf("LoadPath(dir): %v", err)
	}
	if len(got) != 2 || got[0].ID != "credentials/password/one" || got[1].ID != "credentials/password/two" {
		t.Fatalf("LoadPath(dir) order = %+v, want sorted one then two", got)
	}

	single, err := LoadPath(bPath)
	if err != nil {
		t.Fatalf("LoadPath(file): %v", err)
	}
	if len(single) != 1 || single[0].ID != "credentials/password/two" {
		t.Fatalf("LoadPath(file) = %+v", single)
	}

	// The documented example case file must stay loadable and valid.
	example, err := LoadPath(filepath.Join("..", "..", "..", "docs", "examples", "org-redaction-corpus-example.json"))
	if err != nil {
		t.Fatalf("LoadPath(example): %v", err)
	}
	if len(example) != 3 {
		t.Errorf("example case count = %d, want 3", len(example))
	}

	// Missing path, empty dir and dir without *.json fail value-free.
	missing := filepath.Join(dir, "MARKER_MISSING_PATH")
	if _, err := LoadPath(missing); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("LoadPath(missing) err = %v, want does not exist", err)
	} else if strings.Contains(err.Error(), "MARKER_MISSING_PATH") {
		t.Errorf("missing path error leaked path marker: %v", err)
	}
	emptyDir := filepath.Join(dir, "empty")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPath(emptyDir); err == nil || !strings.Contains(err.Error(), "no *.json") {
		t.Errorf("LoadPath(empty dir) err = %v, want no *.json", err)
	}
	txtDir := filepath.Join(dir, "txt")
	if err := os.MkdirAll(txtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(txtDir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPath(txtDir); err == nil || !strings.Contains(err.Error(), "no *.json") {
		t.Errorf("LoadPath(txt dir) err = %v, want no *.json", err)
	}
}

func TestLoadPathStrictDecodeErrorsNameFileAndStayValueFree(t *testing.T) {
	valid := `{"cases":[` + testCaseJSON("credentials/password/one", "credentials/password", "SYNTH-ONE") + `]}`
	tests := []struct {
		name     string
		body     string
		want     string
		forbid   []string
		wantFile bool
	}{
		{name: "malformed-json", body: `{"cases":[`, want: "parse bad.json", wantFile: true},
		{name: "unknown-field", body: `{"cases":[{"id":"x/y","category":"x","description":"example","prompt":"Example synthetic","expectedPlaceholders":{"password":1},"MARKER_UNKNOWN_FIELD":true}]}`, want: "unknown field", forbid: []string{"MARKER_UNKNOWN_FIELD"}, wantFile: true},
		{name: "unknown-case-field", body: `{"cases":[{"id":"x/y","category":"x","description":"example","prompt":"Example synthetic","expectedPlaceholders":{"password":1},"syntheticSecrets":["MARKER_SECRET_VALUE"],"MARKER_DESC_VALUE":"x"}]}`, want: "unknown field", forbid: []string{"MARKER_DESC_VALUE"}, wantFile: true},
		{name: "trailing-data", body: valid + `{"cases":[]}`, want: "trailing data", wantFile: true},
		{name: "trailing-secret-marker", body: valid + `MARKER_TRAILING_SECRET`, want: "parse bad.json", forbid: []string{"MARKER_TRAILING_SECRET"}, wantFile: true},
		{name: "duplicate-root-key", body: `{"cases":[` + testCaseJSON("credentials/password/one", "credentials/password", "SYNTH-ONE") + `],"Cases":[]}`, want: "duplicate JSON object key", forbid: []string{"Cases"}, wantFile: true},
		{name: "duplicate-case-key", body: `{"cases":[{"id":"credentials/password/one","ID":"MARKER_CASE_ID_VALUE","category":"credentials/password","description":"example","prompt":"Example synthetic MARKER_PROMPT_VALUE"},{"id":"x","category":"x","description":"example","prompt":"Example synthetic","expectedPlaceholders":{"password":1}}]}`, want: "duplicate JSON object key", forbid: []string{"MARKER_CASE_ID_VALUE", "MARKER_PROMPT_VALUE"}, wantFile: true},
		{name: "non-object-root", body: `[]`, want: "JSON root must be a JSON object", wantFile: true},
		{name: "empty-cases", body: `{"cases":[]}`, want: "has no cases", wantFile: true},
		{name: "validation-bad-id-value-free", body: `{"cases":[{"id":"MARKER_BAD_ID_VALUE!","category":"x","description":"example","prompt":"Example synthetic","expectedPlaceholders":{"password":1}}]}`, want: "id must be a lowercase slug", forbid: []string{"MARKER_BAD_ID_VALUE"}, wantFile: true},
		{name: "validation-bad-type-value-free", body: `{"cases":[{"id":"credentials/password/one","category":"credentials/password","description":"example","prompt":"Example synthetic MARKER_PROMPT_VALUE","expectedPlaceholders":{"MARKER_TYPE_VALUE":1}}]}`, want: "not in the redaction vocabulary", forbid: []string{"MARKER_TYPE_VALUE", "MARKER_PROMPT_VALUE"}, wantFile: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "bad.json")
			if err := os.WriteFile(path, []byte(tt.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadPath(path)
			if err == nil {
				t.Fatalf("LoadPath = nil, want error containing %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("LoadPath error = %q, want substring %q", err.Error(), tt.want)
			}
			if tt.wantFile && !strings.Contains(err.Error(), "bad.json") {
				t.Errorf("LoadPath error = %q, want file name bad.json named", err.Error())
			}
			if strings.Contains(err.Error(), dir) {
				t.Errorf("LoadPath error leaked raw directory path: %q", err.Error())
			}
			for _, marker := range tt.forbid {
				if strings.Contains(err.Error(), marker) {
					t.Errorf("LoadPath error leaked untrusted marker %q: %v", marker, err)
				}
			}
		})
	}
}

func TestLoadPathDuplicateIDAcrossFilesFails(t *testing.T) {
	dir := t.TempDir()
	body := `{"cases":[` + testCaseJSON("credentials/password/dup", "credentials/password", "SYNTH-ONE") + `]}`
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadPath(dir)
	if err == nil || !strings.Contains(err.Error(), "duplicate id") {
		t.Fatalf("LoadPath duplicate ids err = %v, want duplicate id", err)
	}
	if !strings.Contains(err.Error(), "b.json") || !strings.Contains(err.Error(), "credentials/password/dup") {
		t.Errorf("duplicate id error = %q, want source file b.json and case id named", err.Error())
	}
	if strings.Contains(err.Error(), dir) {
		t.Errorf("duplicate id error leaked raw directory path: %q", err.Error())
	}
}

func TestLoadPathDirectoryValidationNamesSourceFileAndCase(t *testing.T) {
	tests := []struct {
		name   string
		files  map[string]string
		want   []string
		forbid []string
	}{
		{
			name: "duplicate-id",
			files: map[string]string{
				"a.json": `{"cases":[` + testCaseJSON("credentials/password/dup", "credentials/password", "SYNTH-ONE") + `]}`,
				"b.json": `{"cases":[` + testCaseJSON("credentials/password/dup", "credentials/password", "SYNTH-TWO") + `]}`,
			},
			want:   []string{"b.json", "credentials/password/dup", "duplicate id"},
			forbid: []string{"SYNTH-ONE", "SYNTH-TWO"},
		},
		{
			name: "unknown-placeholder-type",
			files: map[string]string{
				"bad-type.json": `{"cases":[{"id":"credentials/password/bad-type","category":"credentials/password","description":"synthetic example","prompt":"Example synthetic MARKER_PROMPT_VALUE","expectedPlaceholders":{"MARKER_TYPE_VALUE":1}}]}`,
			},
			want:   []string{"bad-type.json", "credentials/password/bad-type", "not in the redaction vocabulary"},
			forbid: []string{"MARKER_TYPE_VALUE", "MARKER_PROMPT_VALUE"},
		},
		{
			name: "invalid-id",
			files: map[string]string{
				"bad-id.json": `{"cases":[{"id":"MARKER_BAD_ID_VALUE!","category":"x","description":"synthetic example","prompt":"Example synthetic MARKER_PROMPT_VALUE","expectedPlaceholders":{"password":1}}]}`,
			},
			want:   []string{"bad-id.json", "case #1", "id must be a lowercase slug"},
			forbid: []string{"MARKER_BAD_ID_VALUE", "MARKER_PROMPT_VALUE"},
		},
		{
			name: "missing-synthetic-marker",
			files: map[string]string{
				"bad-prompt.json": `{"cases":[{"id":"credentials/password/bad-prompt","category":"credentials/password","description":"synthetic example","prompt":"MARKER_PROMPT_VALUE only","expectedPlaceholders":{"password":1}}]}`,
			},
			want:   []string{"bad-prompt.json", "credentials/password/bad-prompt", "synthetic marker"},
			forbid: []string{"MARKER_PROMPT_VALUE"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, body := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := LoadPath(dir)
			if err == nil {
				t.Fatalf("LoadPath = nil, want validation error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("LoadPath error = %q, want substring %q", err.Error(), want)
				}
			}
			for _, marker := range tt.forbid {
				if strings.Contains(err.Error(), marker) {
					t.Errorf("LoadPath error leaked untrusted/prompt marker %q: %v", marker, err)
				}
			}
			if strings.Contains(err.Error(), dir) {
				t.Errorf("LoadPath error leaked raw directory path: %q", err.Error())
			}
		})
	}
}
