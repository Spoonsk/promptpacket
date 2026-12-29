package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

const (
	corpusSyntheticOrgSecret = "ACME_FAKEFAKEFAKEFAKEFAKE"
	corpusSyntheticAPIKey    = "sk-CORPUSfakekey000000000000000000000000"
	corpusSyntheticUUID      = "3f2a9c4e-7b1d-4e8a-9c2f-6a0d1e3b5c7f"
	corpusSyntheticLocal     = "local-probe-aaaa"
)

type rulesTestCorpusJSONMiss struct {
	CaseID                   string         `json:"caseId"`
	Category                 string         `json:"category"`
	Expected                 map[string]int `json:"expected"`
	Actual                   map[string]int `json:"actual"`
	Missing                  map[string]int `json:"missing"`
	Extra                    map[string]int `json:"extra"`
	SurvivedSyntheticSecrets int            `json:"survivedSyntheticSecrets"`
}

type rulesTestCorpusJSONReport struct {
	SchemaVersion string `json:"schemaVersion"`
	Passed        bool   `json:"passed"`
	SecretCases   int    `json:"secretCases"`
	NearMissCases int    `json:"nearMissCases"`
	Categories    []struct {
		Category string `json:"category"`
		Total    int    `json:"total"`
		Caught   int    `json:"caught"`
	} `json:"categories"`
	NearMissCategories []struct {
		Category     string `json:"category"`
		Total        int    `json:"total"`
		OverRedacted int    `json:"overRedacted"`
	} `json:"nearMissCategories"`
	Misses          []rulesTestCorpusJSONMiss `json:"misses"`
	NearMissDetails []struct {
		CaseID       string         `json:"caseId"`
		Category     string         `json:"category"`
		OverRedacted bool           `json:"overRedacted"`
		Placeholders map[string]int `json:"placeholders"`
	} `json:"nearMissDetails"`
	Warnings []string `json:"warnings"`
}

func assertNoCorpusLeak(t *testing.T, outputs []string, forbidden ...string) {
	t.Helper()
	for _, out := range outputs {
		for _, value := range forbidden {
			if value != "" && strings.Contains(out, value) {
				t.Errorf("corpus output leaked raw/untrusted value %q:\n%s", value, out)
			}
		}
	}
}

func corpusBuiltInCaseJSON() string {
	return `{
  "id": "api-keys/example-case",
  "category": "api-keys/example",
  "description": "synthetic example api key",
  "prompt": "Synthetic example API call using ` + corpusSyntheticAPIKey + ` for the demo.",
  "expectedPlaceholders": { "api-key": 1 },
  "syntheticSecrets": ["` + corpusSyntheticAPIKey + `"]
}`
}

func corpusNearMissCaseJSON() string {
	return `{
  "id": "near-misses/uuid/example-case",
  "category": "near-misses/uuid",
  "description": "synthetic example near miss",
  "prompt": "Example request id ` + corpusSyntheticUUID + ` is public synthetic data.",
  "acceptableLoss": true
}`
}

func corpusACMEOrgCaseJSON(id string) string {
	return `{
  "id": "` + id + `",
  "category": "org/acme-token",
  "description": "synthetic example org-only rule shape",
  "prompt": "Synthetic example use ` + corpusSyntheticOrgSecret + ` for the internal call.",
  "expectedPlaceholders": { "token": 1 },
  "syntheticSecrets": ["` + corpusSyntheticOrgSecret + `"]
}`
}

func TestE2ERulesTestCorpusPassFailJSONValueFreeAndDeterministic(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()

	passDir := filepath.Join(dir, "pass-corpus")
	apiPath := writeE2EFile(t, passDir, "01-api-key.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	writeE2EFile(t, passDir, "02-near-miss.json", `{"cases":[`+corpusNearMissCaseJSON()+`]}`)
	writeE2EFile(t, passDir, "notes.txt", "not a case file")

	forbidden := []string{
		corpusSyntheticAPIKey, corpusSyntheticUUID,
		"Synthetic example API call", "Example request id",
	}

	// Passing directory of *.json: exit 0, human PASS report, value-free.
	res := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", passDir)
	if res.code != 0 {
		t.Fatalf("passing corpus exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	if res.stderr != "" {
		t.Errorf("passing corpus stderr = %q, want empty", res.stderr)
	}
	for _, want := range []string{
		"Result: PASS",
		"api-keys/example",
		"near-misses/uuid",
		"Misses (must-redact failures): 0",
		"never prints prompt text",
	} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("passing corpus text missing %q:\n%s", want, res.stdout)
		}
	}
	assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, forbidden...)

	// Passing single file and --corpus=<path> form: exit 0.
	single := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", apiPath)
	if single.code != 0 || !strings.Contains(single.stdout, "Result: PASS") {
		t.Errorf("single-file corpus = code %d stdout %q stderr %q, want PASS", single.code, single.stdout, single.stderr)
	}
	eqForm := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus="+apiPath, "--json")
	if eqForm.code != 0 {
		t.Errorf("--corpus=<path> --json = code %d stderr %q, want 0", eqForm.code, eqForm.stderr)
	}
	assertNoCorpusLeak(t, []string{single.stdout, single.stderr, eqForm.stdout, eqForm.stderr}, forbidden...)

	// Passing --json report: deterministic and value-free.
	jsonRes := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", passDir, "--json")
	if jsonRes.code != 0 || jsonRes.stderr != "" {
		t.Fatalf("pass --json = code %d stderr %q stdout %s", jsonRes.code, jsonRes.stderr, jsonRes.stdout)
	}
	assertNoCorpusLeak(t, []string{jsonRes.stdout, jsonRes.stderr}, forbidden...)
	var rep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(jsonRes.stdout), &rep); err != nil {
		t.Fatalf("pass --json invalid: %v\n%s", err, jsonRes.stdout)
	}
	if rep.SchemaVersion != "promptpacket-rules-test-corpus/0.1" || !rep.Passed || rep.SecretCases != 1 || rep.NearMissCases != 1 {
		t.Errorf("pass report header = %+v", rep)
	}
	if len(rep.Misses) != 0 {
		t.Errorf("pass report misses = %+v, want none", rep.Misses)
	}
	if len(rep.Categories) != 1 || rep.Categories[0].Category != "api-keys/example" || rep.Categories[0].Caught != 1 || rep.Categories[0].Total != 1 {
		t.Errorf("pass report categories = %+v", rep.Categories)
	}
	if len(rep.NearMissCategories) != 1 || rep.NearMissCategories[0].Category != "near-misses/uuid" || rep.NearMissCategories[0].Total != 1 || rep.NearMissCategories[0].OverRedacted != 1 {
		t.Errorf("pass report nearMissCategories = %+v, want 1 case and 1 over-redacted (acceptable loss)", rep.NearMissCategories)
	}
	if len(rep.NearMissDetails) != 1 || rep.NearMissDetails[0].CaseID != "near-misses/uuid/example-case" || !rep.NearMissDetails[0].OverRedacted {
		t.Errorf("pass report nearMissDetails = %+v, want over-redacted acceptable-loss detail", rep.NearMissDetails)
	}
	jsonAgain := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--json", "--corpus", passDir)
	if jsonAgain.code != 0 || jsonAgain.stdout != jsonRes.stdout || jsonAgain.stderr != "" {
		t.Errorf("pass --json not deterministic or flag order changed output:\nfirst:\n%s\nsecond (code %d, stderr %q):\n%s", jsonRes.stdout, jsonAgain.code, jsonAgain.stderr, jsonAgain.stdout)
	}

	// One passing case plus one deliberately failing case: report the miss by
	// id/category and exit non-zero, in text and JSON, without echoing values.
	failDir := filepath.Join(dir, "fail-corpus")
	writeE2EFile(t, failDir, "01-pass.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	writeE2EFile(t, failDir, "02-fail.json", `{"cases":[`+corpusACMEOrgCaseJSON("org/acme-token/miss-example")+`]}`)
	failForbidden := append(append([]string{}, forbidden...), corpusSyntheticOrgSecret, "Synthetic example use")

	failText := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", failDir)
	if failText.code != 1 {
		t.Fatalf("failing corpus exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", failText.code, failText.stdout, failText.stderr)
	}
	if failText.stderr != "" {
		t.Errorf("failing corpus stderr = %q, want report-only stdout", failText.stderr)
	}
	for _, want := range []string{
		"Result: FAIL",
		"[MISS] org/acme-token/miss-example [org/acme-token]",
		"expected {token=1}",
		"missing {token=1}",
		"survived synthetic values=1",
	} {
		if !strings.Contains(failText.stdout, want) {
			t.Errorf("failing corpus text missing %q:\n%s", want, failText.stdout)
		}
	}
	assertNoCorpusLeak(t, []string{failText.stdout, failText.stderr}, failForbidden...)

	failJSON := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", failDir, "--json")
	if failJSON.code != 1 {
		t.Fatalf("failing --json exit = %d, want 1\nstdout:\n%s\nstderr:\n%s", failJSON.code, failJSON.stdout, failJSON.stderr)
	}
	if failJSON.stderr != "" {
		t.Errorf("failing --json stderr = %q, want empty", failJSON.stderr)
	}
	assertNoCorpusLeak(t, []string{failJSON.stdout, failJSON.stderr}, failForbidden...)
	var failRep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(failJSON.stdout), &failRep); err != nil {
		t.Fatalf("fail --json invalid: %v\n%s", err, failJSON.stdout)
	}
	if failRep.Passed || len(failRep.Misses) != 1 {
		t.Fatalf("fail report = %+v, want passed=false and one miss", failRep)
	}
	m := failRep.Misses[0]
	if m.CaseID != "org/acme-token/miss-example" || m.Category != "org/acme-token" {
		t.Errorf("miss identity = %+v", m)
	}
	if m.Missing["token"] != 1 || m.Expected["token"] != 1 || m.SurvivedSyntheticSecrets != 1 {
		t.Errorf("miss counts = %+v, want expected token=1 missing token=1 survived=1", m)
	}
	if len(failRep.Categories) != 2 {
		t.Errorf("fail categories = %+v, want both api-keys and org categories", failRep.Categories)
	}
}

func TestE2ERulesTestCorpusOrgLayerRequiredFailsLoudWhenNotInForce(t *testing.T) {
	env := newE2EEnv(t)
	orgRulesContent := `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"org-acme-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
	source, rel, commit, sha := cliOrgFixture(t, env, orgRulesContent)

	r := newTestRepo(t, env)
	pointer := cliOrgConfig(source, rel, commit, sha)
	r.writeFile(".promptpacket.json", pointer)
	corpusDir := filepath.Join(t.TempDir(), "org-corpus")
	corpusPath := writeE2EFile(t, corpusDir, "org-cases.json",
		`{"cases":[`+corpusACMEOrgCaseJSON("org/acme-token/example-case")+`,`+corpusBuiltInCaseJSON()+`]}`)
	forbidden := []string{corpusSyntheticOrgSecret, corpusSyntheticAPIKey, "ACME_[A-Za-z0-9]{16,}", "Synthetic example use"}

	// Cache missing before init: must fail loud, not silently test built-ins.
	for _, args := range [][]string{
		{"rules", "test", "--corpus", corpusPath},
		{"rules", "test", "--corpus", corpusPath, "--json"},
	} {
		res := r.cli(args...)
		if res.code != 1 || res.stdout != "" {
			t.Errorf("missing org cache args %v = code %d stdout %q stderr %q, want exit 1 with empty stdout", args, res.code, res.stdout, res.stderr)
		}
		for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "cached org rules are missing", "layer is not in force"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("missing org cache stderr missing %q: %q", want, res.stderr)
			}
		}
		assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, forbidden...)
	}

	// After init fetches/pins the org rules cache, org-only + built-in cases pass.
	r.initWired()
	res := r.cli("rules", "test", "--corpus", corpusPath, "--json")
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("org layer in force corpus = code %d stderr %q stdout %s", res.code, res.stderr, res.stdout)
	}
	assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, forbidden...)
	var rep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
		t.Fatalf("org in-force --json invalid: %v\n%s", err, res.stdout)
	}
	if !rep.Passed || rep.SecretCases != 2 || len(rep.Misses) != 0 {
		t.Errorf("org in-force report = %+v, want passed with 2 secret cases", rep)
	}
	// Without the org layer the ACME case must miss (proves the org case is
	// not satisfied by weaker built-ins).
	tmpRepo := newTestRepo(t, env)
	tmpRepo.writeFile("org-only.json", `{"cases":[`+corpusACMEOrgCaseJSON("org/acme-token/example-case")+`]}`)
	noOrg := tmpRepo.cli("rules", "test", "--corpus", filepath.Join(tmpRepo.dir, "org-only.json"), "--json")
	if noOrg.code != 1 {
		t.Errorf("org-only case without org layer = code %d, want miss exit 1\nstdout:\n%s\nstderr:\n%s", noOrg.code, noOrg.stdout, noOrg.stderr)
	}
	assertNoCorpusLeak(t, []string{noOrg.stdout, noOrg.stderr}, forbidden...)

	// Stale cache meta (pointer commit changed): fails loud.
	staleCommit := strings.Repeat("d", 40)
	r.writeFile(".promptpacket.json", cliOrgConfig(source, rel, staleCommit, sha))
	stale := r.cli("rules", "test", "--corpus", corpusPath)
	if stale.code != 1 || stale.stdout != "" {
		t.Errorf("stale org pin = code %d stdout %q stderr %q, want exit 1 empty stdout", stale.code, stale.stdout, stale.stderr)
	}
	for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "stale pin"} {
		if !strings.Contains(stale.stderr, want) {
			t.Errorf("stale org pin stderr missing %q: %q", want, stale.stderr)
		}
	}
	assertNoCorpusLeak(t, []string{stale.stdout, stale.stderr}, forbidden...)
	r.writeFile(".promptpacket.json", pointer)

	// Digest-mismatched cache content: fails loud.
	rulesPath := filepath.Join(r.gitDir(), "promptpacket", "org-rules.json")
	tampered := `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"org-acme-token","pattern":"OTHER_[A-Za-z0-9]{16,}","type":"token"}]}`
	if err := os.WriteFile(rulesPath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	digest := r.cli("rules", "test", "--corpus", corpusPath)
	if digest.code != 1 || digest.stdout != "" {
		t.Errorf("digest org cache = code %d stdout %q stderr %q, want exit 1 empty stdout", digest.code, digest.stdout, digest.stderr)
	}
	for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "content digest does not match"} {
		if !strings.Contains(digest.stderr, want) {
			t.Errorf("digest org cache stderr missing %q: %q", want, digest.stderr)
		}
	}
	assertNoCorpusLeak(t, []string{digest.stdout, digest.stderr}, append(forbidden, "OTHER_[A-Za-z0-9]{16,}")...)

	// Invalid cached org rules file (meta/digest match pointer, rules invalid):
	// fails loud and never echoes the invalid pattern.
	invalidRules := `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"bad-regex","pattern":"MARKER_ORG_INVALID_PATTERN_[","type":"token"}]}`
	invalidSha := cliShaPin([]byte(invalidRules))
	meta := `{"source":` + jsonString(source) + `,"path":` + jsonString(rel) + `,"commit":"` + commit + `","sha256":"` + invalidSha + `"}`
	if err := os.WriteFile(rulesPath, []byte(invalidRules), 0o600); err != nil {
		t.Fatal(err)
	}
	metaPath := filepath.Join(r.gitDir(), "promptpacket", "org-rules.meta.json")
	if err := os.WriteFile(metaPath, []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	r.writeFile(".promptpacket.json", cliOrgConfig(source, rel, commit, invalidSha))
	invalid := r.cli("rules", "test", "--corpus", corpusPath)
	if invalid.code != 1 || invalid.stdout != "" {
		t.Errorf("invalid org cache = code %d stdout %q stderr %q, want exit 1 empty stdout", invalid.code, invalid.stdout, invalid.stderr)
	}
	for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "not a valid rules file"} {
		if !strings.Contains(invalid.stderr, want) {
			t.Errorf("invalid org cache stderr missing %q: %q", want, invalid.stderr)
		}
	}
	assertNoCorpusLeak(t, []string{invalid.stdout, invalid.stderr}, append(forbidden, "MARKER_ORG_INVALID_PATTERN_[", "bad-regex")...)

	// Restoring a valid cache recovers the passing gate.
	if err := rulelayers.WriteOrgCache(r.gitDir(), rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}, []byte(orgRulesContent)); err != nil {
		t.Fatalf("WriteOrgCache restore: %v", err)
	}
	r.writeFile(".promptpacket.json", pointer)
	recovered := r.cli("rules", "test", "--corpus", corpusPath)
	if recovered.code != 0 || !strings.Contains(recovered.stdout, "Result: PASS") {
		t.Errorf("recovered org cache corpus = code %d stdout %q stderr %q, want PASS", recovered.code, recovered.stdout, recovered.stderr)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func withPathEnv(env []string, path string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(key, "PATH") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "PATH="+path)
}

func TestInsideRepoWorkTreeAtDetectsMarkers(t *testing.T) {
	// A .git file (linked worktree marker) in a parent is detected.
	worktreeRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(worktreeRoot, ".git"), []byte("gitdir: synthetic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(worktreeRoot, "a", "b")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if !insideRepoWorkTreeAt(nested) {
		t.Errorf("insideRepoWorkTreeAt(nested linked worktree) = false, want true")
	}
	// A .git directory containing git-dir entries (normal clone marker) is
	// detected.
	cloneRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cloneRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cloneRoot, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !insideRepoWorkTreeAt(cloneRoot) {
		t.Errorf("insideRepoWorkTreeAt(.git dir) = false, want true")
	}
	// An unrelated empty directory named .git is not a work tree marker.
	oddRoot := t.TempDir()
	if err := os.Mkdir(filepath.Join(oddRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if insideRepoWorkTreeAt(oddRoot) {
		t.Errorf("insideRepoWorkTreeAt(empty .git dir) = true, want false")
	}
	// No valid .git marker above a plain directory is not a work tree.
	plain := t.TempDir()
	if insideRepoWorkTreeAt(filepath.Join(plain, "sub")) {
		t.Errorf("insideRepoWorkTreeAt(plain missing dir) = true, want false")
	}
	if insideRepoWorkTreeAt(plain) {
		t.Errorf("insideRepoWorkTreeAt(plain temp dir) = true, want false")
	}
}

func TestE2ERulesTestCorpusLocalOverrideOutsideWorkTree(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()
	corpusPath := writeE2EFile(t, dir, "local-outside.json",
		`{"cases":[{"id":"local/credential/outside-case","category":"local/credential","description":"synthetic example local rule shape","prompt":"Synthetic example `+corpusSyntheticLocal+` for the call.","expectedPlaceholders":{"credential":1},"syntheticSecrets":["`+corpusSyntheticLocal+`"]}]}`)
	envRulesPath := writeE2EFile(t, t.TempDir(), "local-rules.json",
		`{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"local-probe-rule","pattern":"local-probe-[a-z]+","type":"credential"}]}`)
	missingEnvRules := filepath.Join(t.TempDir(), "MARKER_MISSING_OUTSIDE_ENV_RULES.json")
	forbidden := []string{corpusSyntheticLocal, "local-probe-[a-z]+", "Synthetic example local-probe", "MARKER_MISSING_OUTSIDE_ENV_RULES"}

	// Outside any work tree without the env override: built-ins only, so the
	// local-rule case misses (proves the local layer normally supplies it).
	noEnv := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", corpusPath)
	if noEnv.code != 1 || noEnv.stderr != "" {
		t.Fatalf("local corpus outside work tree without env = code %d stderr %q stdout %s, want miss exit 1", noEnv.code, noEnv.stderr, noEnv.stdout)
	}
	assertNoCorpusLeak(t, []string{noEnv.stdout, noEnv.stderr}, forbidden...)

	// Valid local override is loaded even outside a work tree (not repo-scoped)
	// and satisfies the case.
	withLocalEnv := runCmdE2E(t, e2eBinary, dir, withEnv(env, "PROMPTPACKET_RULES_FILE="+envRulesPath), nil, "rules", "test", "--corpus", corpusPath, "--json")
	if withLocalEnv.code != 0 || withLocalEnv.stderr != "" {
		t.Fatalf("local corpus outside work tree with valid env = code %d stderr %q stdout %s, want pass", withLocalEnv.code, withLocalEnv.stderr, withLocalEnv.stdout)
	}
	var rep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(withLocalEnv.stdout), &rep); err != nil {
		t.Fatalf("outside valid env --json invalid: %v\n%s", err, withLocalEnv.stdout)
	}
	if !rep.Passed || len(rep.Misses) != 0 {
		t.Errorf("outside valid env report = %+v, want passed", rep)
	}
	assertNoCorpusLeak(t, []string{withLocalEnv.stdout, withLocalEnv.stderr}, forbidden...)

	// Invalid/unreadable local override outside a work tree fails loud (never
	// silently skipped).
	badEnv := runCmdE2E(t, e2eBinary, dir, withEnv(env, "PROMPTPACKET_RULES_FILE="+missingEnvRules), nil, "rules", "test", "--corpus", corpusPath)
	if badEnv.code != 1 || badEnv.stdout != "" {
		t.Fatalf("local corpus outside work tree with invalid env = code %d stdout %q stderr %q, want exit 1 empty stdout", badEnv.code, badEnv.stdout, badEnv.stderr)
	}
	for _, want := range []string{"LOCAL REDACTION RULES ARE NOT IN FORCE", "PROMPTPACKET_RULES_FILE", "layer is not in force"} {
		if !strings.Contains(badEnv.stderr, want) {
			t.Errorf("outside invalid local override stderr missing %q: %q", want, badEnv.stderr)
		}
	}
	assertNoCorpusLeak(t, []string{badEnv.stdout, badEnv.stderr}, forbidden...)
}

func TestE2ERulesTestCorpusGitDiscoveryFailureInsideRepoFailsLoud(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	corpusPath := filepath.Join(t.TempDir(), "builtin.json")
	writeE2EFile(t, filepath.Dir(corpusPath), "builtin.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	emptyPathDir := t.TempDir()
	// A .git directory exists in r.dir, but git cannot be found on the
	// cleared PATH, so repository discovery fails inside a detected work tree.
	for _, args := range [][]string{
		{"rules", "test", "--corpus", corpusPath},
		{"rules", "test", "--corpus", corpusPath, "--json"},
	} {
		res := runCmdE2E(t, e2eBinary, r.dir, withPathEnv(env, emptyPathDir), nil, args...)
		if res.code != 1 || res.stdout != "" {
			t.Errorf("discovery failure args %v = code %d stdout %q stderr %q, want exit 1 empty stdout", args, res.code, res.stdout, res.stderr)
		}
		for _, want := range []string{"work tree was detected but repository discovery failed", "in force"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("discovery failure stderr missing %q: %q", want, res.stderr)
			}
		}
		assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, corpusSyntheticAPIKey, "Synthetic example API call", "executable file not found", "exec:")
	}
}

func TestE2ERulesTestCorpusRepoAndLocalLayersAndInvalidFailLoud(t *testing.T) {
	env := newE2EEnv(t)

	// Invalid committed repo rules: fail loud even when the corpus would pass
	// with built-ins only (no silent weakening).
	rBad := newTestRepo(t, env)
	badPattern := "MARKER_REPO_INVALID_PATTERN_["
	writeE2EFile(t, rBad.dir, ".promptpacket-rules.json",
		`{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"bad-regex","pattern":"`+badPattern+`","type":"token"}]}`)
	badCorpus := filepath.Join(t.TempDir(), "builtin-only.json")
	writeE2EFile(t, filepath.Dir(badCorpus), "builtin-only.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	for _, args := range [][]string{
		{"rules", "test", "--corpus", badCorpus},
		{"rules", "test", "--corpus", badCorpus, "--json"},
	} {
		res := rBad.cli(args...)
		if res.code != 1 || res.stdout != "" {
			t.Errorf("invalid repo rules args %v = code %d stdout %q stderr %q, want exit 1 empty stdout", args, res.code, res.stdout, res.stderr)
		}
		for _, want := range []string{"REPO REDACTION RULES ARE NOT IN FORCE", ".promptpacket-rules.json", "layer is not in force"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("invalid repo rules stderr missing %q: %q", want, res.stderr)
			}
		}
		assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, badPattern, corpusSyntheticAPIKey, "Synthetic example API call")
	}

	// Valid committed repo rules are part of the effective stack: the
	// ACME-only case passes with the repo rule and misses without it.
	r := newTestRepo(t, env)
	repoRules := `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"repo-acme-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
	writeE2EFile(t, r.dir, ".promptpacket-rules.json", repoRules)
	orgOnly := filepath.Join(t.TempDir(), "org-only.json")
	writeE2EFile(t, filepath.Dir(orgOnly), "org-only.json", `{"cases":[`+corpusACMEOrgCaseJSON("org/acme-token/example-case")+`]}`)
	withRepo := r.cli("rules", "test", "--corpus", orgOnly)
	if withRepo.code != 0 || !strings.Contains(withRepo.stdout, "Result: PASS") {
		t.Errorf("repo rule corpus = code %d stdout %q stderr %q, want PASS", withRepo.code, withRepo.stdout, withRepo.stderr)
	}
	assertNoCorpusLeak(t, []string{withRepo.stdout, withRepo.stderr}, corpusSyntheticOrgSecret, "ACME_[A-Za-z0-9]{16,}")

	// Invalid local env override fails loud (no silent skip).
	missingEnvRules := filepath.Join(t.TempDir(), "MARKER_MISSING_ENV_RULES.json")
	badLocal := r.cliEnv([]string{"PROMPTPACKET_RULES_FILE=" + missingEnvRules}, "rules", "test", "--corpus", orgOnly)
	if badLocal.code != 1 || badLocal.stdout != "" {
		t.Errorf("invalid local override = code %d stdout %q stderr %q, want exit 1 empty stdout", badLocal.code, badLocal.stdout, badLocal.stderr)
	}
	for _, want := range []string{"LOCAL REDACTION RULES ARE NOT IN FORCE", "PROMPTPACKET_RULES_FILE", "layer is not in force"} {
		if !strings.Contains(badLocal.stderr, want) {
			t.Errorf("invalid local override stderr missing %q: %q", want, badLocal.stderr)
		}
	}
	assertNoCorpusLeak(t, []string{badLocal.stdout, badLocal.stderr}, "MARKER_MISSING_ENV_RULES", corpusSyntheticOrgSecret)

	// Valid local debug override is part of the effective stack: a local-rule
	// case passes only when the env override is set.
	localCorpusDir := filepath.Join(t.TempDir(), "local-corpus")
	localCorpus := writeE2EFile(t, localCorpusDir, "local.json",
		`{"cases":[{"id":"local/credential/example-case","category":"local/credential","description":"synthetic example local rule shape","prompt":"Synthetic example `+corpusSyntheticLocal+` for the call.","expectedPlaceholders":{"credential":1},"syntheticSecrets":["`+corpusSyntheticLocal+`"]}]}`)
	withoutLocal := r.cli("rules", "test", "--corpus", localCorpus)
	if withoutLocal.code != 1 {
		t.Errorf("local case without env = code %d, want miss exit 1\nstdout:\n%s\nstderr:\n%s", withoutLocal.code, withoutLocal.stdout, withoutLocal.stderr)
	}
	envRulesPath := writeE2EFile(t, t.TempDir(), "local-rules.json",
		`{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"local-probe-rule","pattern":"local-probe-[a-z]+","type":"credential"}]}`)
	withLocal := r.cliEnv([]string{"PROMPTPACKET_RULES_FILE=" + envRulesPath}, "rules", "test", "--corpus", localCorpus, "--json")
	if withLocal.code != 0 || withLocal.stderr != "" {
		t.Fatalf("local case with env = code %d stderr %q stdout %s", withLocal.code, withLocal.stderr, withLocal.stdout)
	}
	var localRep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(withLocal.stdout), &localRep); err != nil {
		t.Fatalf("local override --json invalid: %v\n%s", err, withLocal.stdout)
	}
	if !localRep.Passed || len(localRep.Misses) != 0 {
		t.Errorf("local override report = %+v, want passed", localRep)
	}
	assertNoCorpusLeak(t, []string{withoutLocal.stdout, withoutLocal.stderr, withLocal.stdout, withLocal.stderr}, corpusSyntheticLocal, "local-probe-[a-z]+", "Synthetic example local-probe")

	// Valid layer with a match-nothing advisory warning stays in force, is
	// reported as a warning, and does not fail a passing corpus.
	rAdvisory := newTestRepo(t, env)
	writeE2EFile(t, rAdvisory.dir, ".promptpacket-rules.json",
		`{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"never-matches","pattern":"NEVERMATCH_[0-9]{8}","type":"secret"}]}`)
	builtinCorpus := filepath.Join(t.TempDir(), "builtin.json")
	writeE2EFile(t, filepath.Dir(builtinCorpus), "builtin.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	advisory := rAdvisory.cli("rules", "test", "--corpus", builtinCorpus, "--json")
	if advisory.code != 0 || advisory.stderr != "" {
		t.Fatalf("advisory repo rules = code %d stderr %q stdout %s", advisory.code, advisory.stderr, advisory.stdout)
	}
	var advisoryRep rulesTestCorpusJSONReport
	if err := json.Unmarshal([]byte(advisory.stdout), &advisoryRep); err != nil {
		t.Fatalf("advisory --json invalid: %v\n%s", err, advisory.stdout)
	}
	if !advisoryRep.Passed || len(advisoryRep.Warnings) != 1 || !strings.Contains(advisoryRep.Warnings[0], "REPO REDACTION RULES ADVISORY") || !strings.Contains(advisoryRep.Warnings[0], "never-matches") {
		t.Errorf("advisory report = %+v, want passed with advisory warning", advisoryRep)
	}
	assertNoCorpusLeak(t, []string{advisory.stdout, advisory.stderr}, corpusSyntheticAPIKey, "NEVERMATCH_[0-9]{8}")
}

func TestE2ERulesTestCorpusMalformedFailLoudAndUsageErrors(t *testing.T) {
	env := newE2EEnv(t)
	dir := t.TempDir()

	// Malformed/invalid case files fail loud naming the file/case, value-free.
	malformed := []struct {
		name     string
		body     string
		want     []string
		forbid   []string
		fileName string
	}{
		{
			name:     "malformed-json",
			body:     `{"cases":[`,
			want:     []string{"bad.json", "malformed JSON"},
			fileName: "bad.json",
		},
		{
			name:     "unknown-field",
			body:     `{"cases":[{"id":"org/acme/token","category":"org/acme","description":"synthetic example","prompt":"Synthetic example MARKER_PROMPT_VALUE","expectedPlaceholders":{"token":1},"MARKER_UNKNOWN_FIELD":true}]}`,
			want:     []string{"bad.json", "unknown field"},
			forbid:   []string{"MARKER_UNKNOWN_FIELD", "MARKER_PROMPT_VALUE"},
			fileName: "bad.json",
		},
		{
			name:     "trailing-data",
			body:     `{"cases":[` + corpusBuiltInCaseJSON() + `]}{"cases":[]}`,
			want:     []string{"bad.json", "trailing data"},
			forbid:   []string{corpusSyntheticAPIKey},
			fileName: "bad.json",
		},
		{
			name:     "duplicate-json-key",
			body:     `{"cases":[` + corpusBuiltInCaseJSON() + `],"Cases":[]}`,
			want:     []string{"bad.json", "duplicate JSON object key"},
			forbid:   []string{"Cases"},
			fileName: "bad.json",
		},
		{
			name:     "validation-error-names-case",
			body:     `{"cases":[{"id":"org/acme-token/missing-expectations","category":"org/acme-token","description":"synthetic example","prompt":"MARKER_PROMPT_VALUE only","expectedPlaceholders":{"token":1}}]}`,
			want:     []string{"org/acme-token/missing-expectations", "synthetic marker"},
			forbid:   []string{"MARKER_PROMPT_VALUE"},
			fileName: "bad.json",
		},
	}
	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			path := writeE2EFile(t, dir, tc.name+"/"+tc.fileName, tc.body)
			res := runCmdE2E(t, e2eBinary, dir, env, nil, "rules", "test", "--corpus", path)
			if res.code != 1 || res.stdout != "" {
				t.Fatalf("%s = code %d stdout %q stderr %q, want exit 1 empty stdout", tc.name, res.code, res.stdout, res.stderr)
			}
			if !strings.Contains(res.stderr, "corpus could not be loaded") {
				t.Errorf("%s stderr missing load failure prefix: %q", tc.name, res.stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(res.stderr, want) {
					t.Errorf("%s stderr missing %q: %q", tc.name, want, res.stderr)
				}
			}
			assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, append(tc.forbid, dir)...)
		})
	}

	// Usage errors exit 2 with empty stdout and value-free stderr.
	goodCorpus := writeE2EFile(t, dir, "good/cases.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	goodRules := writeE2EFile(t, dir, "rules.json", `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	goodSamples := writeE2EFile(t, dir, "samples.txt", "Use ACME_FAKEFAKEFAKEFAKEFAKE\n")
	missingMarkerPath := filepath.Join(dir, "MARKER_MISSING_CORPUS_PATH")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"corpus without value", []string{"rules", "test", "--corpus"}, "requires a <dir-or-file> path"},
		{"corpus empty value", []string{"rules", "test", "--corpus", ""}, "requires a <dir-or-file> path"},
		{"corpus next flag", []string{"rules", "test", "--corpus", "--json"}, "requires a <dir-or-file> path"},
		{"corpus equals empty", []string{"rules", "test", "--corpus="}, "requires a <dir-or-file> path"},
		{"corpus nonexistent path", []string{"rules", "test", "--corpus", missingMarkerPath}, "corpus path does not exist"},
		{"corpus combined with positionals", []string{"rules", "test", "--corpus", goodCorpus, goodRules, goodSamples}, "cannot be combined with positional arguments"},
		{"corpus twice", []string{"rules", "test", "--corpus", goodCorpus, "--corpus", goodCorpus}, "only once"},
	} {
		res := runCmdE2E(t, e2eBinary, dir, env, nil, tc.args...)
		if res.code != 2 || res.stdout != "" {
			t.Errorf("%s = code %d stdout %q stderr %q, want exit 2 with empty stdout", tc.name, res.code, res.stdout, res.stderr)
		}
		if !strings.Contains(res.stderr, tc.want) {
			t.Errorf("%s stderr missing %q: %q", tc.name, tc.want, res.stderr)
		}
		assertNoCorpusLeak(t, []string{res.stdout, res.stderr}, "MARKER_MISSING_CORPUS_PATH")
	}

	// Leading-dash path handling is consistent and documented: the
	// space-separated form treats it as a missing path (exit 2), while
	// --corpus=<path> reads the file.
	dashDir := t.TempDir()
	writeE2EFile(t, dashDir, "-dash-cases.json", `{"cases":[`+corpusBuiltInCaseJSON()+`]}`)
	dashSpace := runCmdE2E(t, e2eBinary, dashDir, env, nil, "rules", "test", "--corpus", "-dash-cases.json")
	if dashSpace.code != 2 || dashSpace.stdout != "" || !strings.Contains(dashSpace.stderr, "requires a <dir-or-file> path") {
		t.Errorf("--corpus -dash = code %d stdout %q stderr %q, want usage exit 2", dashSpace.code, dashSpace.stdout, dashSpace.stderr)
	}
	dashEq := runCmdE2E(t, e2eBinary, dashDir, env, nil, "rules", "test", "--corpus=-dash-cases.json")
	if dashEq.code != 0 || dashEq.stderr != "" || !strings.Contains(dashEq.stdout, "Result: PASS") {
		t.Errorf("--corpus=-dash = code %d stdout %q stderr %q, want PASS", dashEq.code, dashEq.stdout, dashEq.stderr)
	}
	assertNoCorpusLeak(t, []string{dashSpace.stdout, dashSpace.stderr, dashEq.stdout, dashEq.stderr}, corpusSyntheticAPIKey, "Synthetic example API call")

	// Help documents the corpus surface and keeps the single-file usage line.
	for _, args := range [][]string{{"rules", "--help"}, {"rules", "test", "--help"}, {"help", "rules"}} {
		res := runCmdE2E(t, e2eBinary, dir, env, nil, args...)
		if res.code != 0 || res.stderr != "" {
			t.Errorf("help args %v = code %d stderr %q", args, res.code, res.stderr)
			continue
		}
		for _, want := range []string{
			"rules test <rules-file> <samples-file> [--json]",
			"rules test --corpus <dir-or-file> [--json]",
			"ORG REDACTION RULES ARE NOT IN FORCE",
			"never prompt text",
			"Exit codes",
			"synthetic",
			"repository discovery fails",
			"--corpus=<path>",
			"outside any work tree",
		} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("help args %v missing %q:\n%s", args, want, res.stdout)
			}
		}
	}
}
