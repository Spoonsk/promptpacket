package rulelayers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/redaction"
)

func sha256Pin(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validRulesBytes(t *testing.T) []byte {
	t.Helper()
	return []byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
}

func validPointer(t *testing.T, rulesBytes []byte) OrgRulesPointer {
	t.Helper()
	return OrgRulesPointer{
		Source: "https://github.com/acme/promptpacket-rules.git",
		Path:   "rules.json",
		Commit: strings.Repeat("a", 40),
		SHA256: sha256Pin(rulesBytes),
	}
}

func TestParseOrgRulesPointerValidation(t *testing.T) {
	valid := validPointer(t, validRulesBytes(t))
	good := []string{
		`{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`,
		`{"source":"https://github.com/acme/rules.git","path":"nested/rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`,
		`{"source":"git@github.com:acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`,
		`{"source":"ssh://git@github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`,
		`{"source":"file:///tmp/acme-rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`,
	}
	for _, body := range good {
		if _, err := ParseOrgRulesPointer(json.RawMessage(body)); err != nil {
			t.Errorf("valid pointer rejected: %v\n%s", err, body)
		}
	}

	bad := []struct {
		name string
		body string
		want string
	}{
		{"non-object", `[]`, "JSON object"},
		{"null", `null`, "JSON object"},
		{"unknown field marker", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `","MARKER_UNKNOWN_FIELD":true}`, "unknown field"},
		{"duplicate source key", `{"source":"https://github.com/acme/rules.git","source":"https://github.com/acme/other.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "duplicate JSON object key"},
		{"duplicate case-variant source key", `{"source":"https://github.com/acme/rules.git","SOURCE":"https://github.com/acme/other.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "duplicate JSON object key"},
		{"duplicate case-variant path key", `{"source":"https://github.com/acme/rules.git","path":"rules.json","Path":"other.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "duplicate JSON object key"},
		{"duplicate commit key", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","commit":"` + strings.Repeat("b", 40) + `","sha256":"` + valid.SHA256 + `"}`, "duplicate JSON object key"},
		{"duplicate case-variant sha256 key", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `","Sha256":"sha256:` + strings.Repeat("b", 64) + `"}`, "duplicate JSON object key"},
		{"duplicate marker key", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `","MARKER_DUP_KEY":1,"MARKER_DUP_KEY":2}`, "duplicate JSON object key"},
		{"duplicate case-variant marker key", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `","MARKER_CASE_DUP":1,"marker_case_dup":2}`, "duplicate JSON object key"},
		{"query credential source", `{"source":"https://github.com/acme/rules.git?token=MARKER_QUERY_TOKEN","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "query string or fragment"},
		{"fragment credential source", `{"source":"https://github.com/acme/rules.git#MARKER_FRAGMENT_TOKEN","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "query string or fragment"},
		{"missing source", `{"path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "source is required"},
		{"missing path", `{"source":"https://github.com/acme/rules.git","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "path is required"},
		{"missing commit", `{"source":"https://github.com/acme/rules.git","path":"rules.json","sha256":"` + valid.SHA256 + `"}`, "commit must be"},
		{"missing sha256", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `"}`, "sha256 must be"},
		{"trailing data", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"} {}`, "trailing"},
		{"userpass url", `{"source":"https://user:pass@github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not embed credentials"},
		{"token url", `{"source":"https://SECRETTOKEN@github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not embed credentials"},
		{"ssh token user", `{"source":"ssh://SECRETTOKEN@github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not embed credentials"},
		{"scp token user", `{"source":"SECRETTOKEN@github.com:acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not embed credentials"},
		{"remote helper", `{"source":"ext::sh-c-id","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "remote-helper"},
		{"leading dash", `{"source":"-upload-pack=evil","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not start"},
		{"bad scheme", `{"source":"ftp://example.com/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "scheme is not allowed"},
		{"missing host", `{"source":"https:///rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "include a host"},
		{"absolute path", `{"source":"https://github.com/acme/rules.git","path":"/rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "repository-relative"},
		{"dotdot path", `{"source":"https://github.com/acme/rules.git","path":"a/../rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "clean repository-relative"},
		{"dot path", `{"source":"https://github.com/acme/rules.git","path":"./rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "clean repository-relative"},
		{"backslash path", `{"source":"https://github.com/acme/rules.git","path":"dir\\rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "backslashes"},
		{"colon path", `{"source":"https://github.com/acme/rules.git","path":"dir:rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not contain ':'"},
		{"drive absolute path", `{"source":"https://github.com/acme/rules.git","path":"C:/rules.json","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must not contain ':'"},
		{"trailing slash path", `{"source":"https://github.com/acme/rules.git","path":"rules/","commit":"` + valid.Commit + `","sha256":"` + valid.SHA256 + `"}`, "must name a file"},
		{"short commit", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"abc1234","sha256":"` + valid.SHA256 + `"}`, "40-character"},
		{"uppercase commit", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("A", 40) + `","sha256":"` + valid.SHA256 + `"}`, "40-character"},
		{"bad sha prefix", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"md5:abc"}`, "sha256:"},
		{"uppercase sha hex", `{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + valid.Commit + `","sha256":"sha256:` + strings.Repeat("A", 64) + `"}`, "sha256:"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOrgRulesPointer(json.RawMessage(tc.body))
			if err == nil {
				t.Fatalf("accepted invalid pointer: %s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want %q", err.Error(), tc.want)
			}
			for _, secret := range []string{"user:pass", "SECRETTOKEN", "ext::", "MARKER_"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error echoed sensitive/untrusted pointer value %q: %q", secret, err.Error())
				}
			}
		})
	}
}

func TestOrgCacheWriteVerifyAndFailureReasons(t *testing.T) {
	rulesBytes := validRulesBytes(t)
	pointer := validPointer(t, rulesBytes)
	common := t.TempDir()

	// Missing cache.
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonMissing {
		t.Errorf("missing cache reason = %q, want %q", reason, OrgCacheReasonMissing)
	}

	// Write and verify.
	if err := WriteOrgCache(common, pointer, rulesBytes); err != nil {
		t.Fatalf("WriteOrgCache: %v", err)
	}
	rulesPath, metaPath := CachePaths(common)
	if runtime.GOOS != "windows" {
		for _, p := range []string{rulesPath, metaPath} {
			info, statErr := os.Stat(p)
			if statErr != nil {
				t.Fatalf("stat cache file %s: %v", p, statErr)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("cache file %s mode = %o, want 600", filepath.Base(p), perm)
			}
		}
	}
	if !strings.HasPrefix(rulesPath, filepath.Join(common, "promptpacket")) {
		t.Errorf("cache path not under common git dir promptpacket/: %s", rulesPath)
	}
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("meta not written: %v", err)
	}
	meta, err := parseOrgMeta(metaRaw)
	if err != nil {
		t.Fatalf("meta JSON invalid: %v\n%s", err, metaRaw)
	}
	if meta.Source != pointer.Source || meta.Path != pointer.Path || meta.Commit != pointer.Commit || meta.SHA256 != pointer.SHA256 {
		t.Errorf("meta = %+v, want pointer %+v", meta, pointer)
	}
	gotBytes, set, reason := CheckOrgCache(pointer, common)
	if reason != "" || set == nil || string(gotBytes) != string(rulesBytes) {
		t.Fatalf("CheckOrgCache = reason %q set %v bytes match %v", reason, set != nil, string(gotBytes) == string(rulesBytes))
	}

	// Stale pin (meta doesn't match committed pointer).
	stale := pointer
	stale.Commit = strings.Repeat("b", 40)
	if _, _, reason := CheckOrgCache(stale, common); reason != OrgCacheReasonStale {
		t.Errorf("stale pin reason = %q, want %q", reason, OrgCacheReasonStale)
	}

	// Digest mismatch (tampered cached rules bytes).
	tampered := append([]byte(nil), rulesBytes...)
	tampered = append(tampered, '\n')
	if err := writeFileAtomic(rulesPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonDigest {
		t.Errorf("digest mismatch reason = %q, want %q", reason, OrgCacheReasonDigest)
	}

	// Meta invalid (corrupt JSON and unknown field).
	if err := writeFileAtomic(metaPath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonMetaInvalid {
		t.Errorf("meta invalid reason = %q, want %q", reason, OrgCacheReasonMetaInvalid)
	}
	if err := writeFileAtomic(metaPath, []byte(`{"source":"x","path":"y","commit":"z","sha256":"w","extra":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonMetaInvalid {
		t.Errorf("meta unknown-field reason = %q, want %q", reason, OrgCacheReasonMetaInvalid)
	}
	if err := writeFileAtomic(metaPath, []byte(`{"source":"x","source":"y","path":"y","commit":"z","sha256":"w"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonMetaInvalid {
		t.Errorf("meta duplicate-key reason = %q, want %q", reason, OrgCacheReasonMetaInvalid)
	}
	if err := writeFileAtomic(metaPath, []byte(`{"source":"x","SOURCE":"y","path":"y","commit":"z","sha256":"w"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(pointer, common); reason != OrgCacheReasonMetaInvalid {
		t.Errorf("meta case-variant duplicate-key reason = %q, want %q", reason, OrgCacheReasonMetaInvalid)
	}

	// Invalid cached rules content with matching meta/digest is refused.
	invalidBytes := []byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"broad","pattern":".*","type":"token"}]}`)
	invalidPointer := pointer
	invalidPointer.SHA256 = sha256Pin(invalidBytes)
	metaBytes, _ := json.Marshal(OrgRulesMeta{
		Source: invalidPointer.Source, Path: invalidPointer.Path,
		Commit: invalidPointer.Commit, SHA256: invalidPointer.SHA256,
	})
	if err := writeFileAtomic(rulesPath, invalidBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(metaPath, metaBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, reason := CheckOrgCache(invalidPointer, common); reason != OrgCacheReasonInvalidRules {
		t.Errorf("invalid cached rules reason = %q, want %q", reason, OrgCacheReasonInvalidRules)
	}
	// WriteOrgCache refuses invalid rules content too.
	badPointer := pointer
	badPointer.SHA256 = sha256Pin(invalidBytes)
	if err := WriteOrgCache(t.TempDir(), badPointer, invalidBytes); err == nil {
		t.Errorf("WriteOrgCache accepted invalid rules content")
	}
}

func writeRepoFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadLayersRepoEnvOrgWarningsAndAdditive(t *testing.T) {
	t.Setenv(EnvRulesFile, "")
	repoRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
	envRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"local-probe","pattern":"local-probe-[a-z]+","type":"credential"}]}`
	orgRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"org-probe","pattern":"token-probe-[A-Za-z0-9-]+","type":"password"}]}`
	builtinInput := "Use ACME_FAKEFAKEFAKEFAKEFAKE and local-probe-aaaa and token-probe-aaaa-aaaa and sk-CORPUSfakekey000000000000000000000000"

	// Repo layer only.
	root := t.TempDir()
	common := t.TempDir()
	writeRepoFile(t, root, RepoRulesFile, repoRule)
	loaded := Load(root, common)
	if len(loaded.RuleSets) != 1 || len(loaded.Warnings) != 0 {
		t.Fatalf("repo-only layers = sets %d warnings %v", len(loaded.RuleSets), loaded.Warnings)
	}
	res, err := redaction.RedactWithRules(builtinInput, loaded.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, redaction.Placeholder(redaction.TypeToken)) || !strings.Contains(res.Text, redaction.Placeholder(redaction.TypeAPIKey)) {
		t.Errorf("repo layer did not apply additively with built-ins: %q", res.Text)
	}

	// Invalid repo rules: loud value-free warning, built-ins still work.
	badRoot := t.TempDir()
	badPatternMarker := "SYNTHETIC_REPO_PATTERN_MARKER_["
	writeRepoFile(t, badRoot, RepoRulesFile, `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"bad","pattern":"`+badPatternMarker+`","type":"token"}]}`)
	loadedBad := Load(badRoot, t.TempDir())
	if len(loadedBad.RuleSets) != 0 {
		t.Errorf("invalid repo rules loaded: %v", loadedBad.RuleSets)
	}
	if len(loadedBad.Warnings) == 0 || !strings.Contains(strings.Join(loadedBad.Warnings, "\n"), "REPO REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("invalid repo rules warning missing: %v", loadedBad.Warnings)
	}
	if strings.Contains(strings.Join(loadedBad.Warnings, "\n"), badPatternMarker) {
		t.Errorf("repo warning leaked rule pattern: %v", loadedBad.Warnings)
	}
	still, err := redaction.RedactWithRules(builtinInput, loadedBad.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(still.Text, redaction.Placeholder(redaction.TypeAPIKey)) || strings.Contains(still.Text, "sk-CORPUSfakekey") {
		t.Errorf("built-in redaction weakened when repo rules invalid: %q", still.Text)
	}

	// Match-nothing repo rules: advisory warning naming id, no pattern echo.
	advisoryRoot := t.TempDir()
	neverPattern := "NEVERMATCH_[0-9]{8}"
	writeRepoFile(t, advisoryRoot, RepoRulesFile, `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"never-matches","pattern":"`+neverPattern+`","type":"secret"}]}`)
	loadedAdvisory := Load(advisoryRoot, t.TempDir())
	if len(loadedAdvisory.RuleSets) != 1 || !strings.Contains(strings.Join(loadedAdvisory.Warnings, "\n"), "REPO REDACTION RULES ADVISORY") {
		t.Errorf("match-nothing repo advisory missing: sets=%d warnings=%v", len(loadedAdvisory.RuleSets), loadedAdvisory.Warnings)
	}
	if strings.Contains(strings.Join(loadedAdvisory.Warnings, "\n"), neverPattern) {
		t.Errorf("advisory warning leaked pattern: %v", loadedAdvisory.Warnings)
	}

	// Env override adds additively alongside repo rules.
	envRoot := t.TempDir()
	envCommon := t.TempDir()
	writeRepoFile(t, envRoot, RepoRulesFile, repoRule)
	envPath := writeRepoFile(t, t.TempDir(), "local-rules.json", envRule)
	t.Setenv(EnvRulesFile, envPath)
	loadedEnv := Load(envRoot, envCommon)
	if len(loadedEnv.RuleSets) != 2 {
		t.Fatalf("repo+env rule sets = %d, want 2 (warnings %v)", len(loadedEnv.RuleSets), loadedEnv.Warnings)
	}
	envRes, err := redaction.RedactWithRules("ACME_FAKEFAKEFAKEFAKEFAKE local-probe-aaaa sk-CORPUSfakekey000000000000000000000000", loadedEnv.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(envRes.Text, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(envRes.Text, "local-probe-aaaa") || strings.Contains(envRes.Text, "sk-CORPUSfakekey") {
		t.Errorf("repo+env layering leaked synthetic value: %q", envRes.Text)
	}

	// Invalid/missing env path warns loudly and does not skip silently.
	envPathMarker := "MARKER_ENV_MISSING_PATH"
	t.Setenv(EnvRulesFile, filepath.Join(t.TempDir(), envPathMarker+".json"))
	loadedMissingEnv := Load(envRoot, envCommon)
	joined := strings.Join(loadedMissingEnv.Warnings, "\n")
	if !strings.Contains(joined, "LOCAL REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(joined, "PROMPTPACKET_RULES_FILE") {
		t.Errorf("missing env override warning missing: %v", loadedMissingEnv.Warnings)
	}
	if strings.Contains(joined, envPathMarker) {
		t.Errorf("env warning leaked raw path marker: %v", loadedMissingEnv.Warnings)
	}
	if len(loadedMissingEnv.RuleSets) != 1 {
		t.Errorf("missing env override dropped repo layer: sets=%d", len(loadedMissingEnv.RuleSets))
	}

	// Invalid env rules content warns and is not applied; repo still applied.
	badEnvPath := writeRepoFile(t, t.TempDir(), "bad-local.json", `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"broad","pattern":".+","type":"token"}]}`)
	t.Setenv(EnvRulesFile, badEnvPath)
	loadedBadEnv := Load(envRoot, envCommon)
	if !strings.Contains(strings.Join(loadedBadEnv.Warnings, "\n"), "LOCAL REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("invalid env override warning missing: %v", loadedBadEnv.Warnings)
	}
	if len(loadedBadEnv.RuleSets) != 1 {
		t.Errorf("invalid env override was applied: sets=%d", len(loadedBadEnv.RuleSets))
	}

	// Org cache layer from committed .promptpacket.json pointer.
	orgRoot := t.TempDir()
	orgCommon := t.TempDir()
	orgBytes := []byte(orgRule)
	orgPointer := validPointer(t, orgBytes)
	orgPointer.Source = "file:///synthetic/org-rules.git"
	orgPointer.Path = "rules.json"
	writeRepoFile(t, orgRoot, repoConfigFile, `{"orgRules":{"source":"`+orgPointer.Source+`","path":"`+orgPointer.Path+`","commit":"`+orgPointer.Commit+`","sha256":"`+orgPointer.SHA256+`"}}`)
	if err := WriteOrgCache(orgCommon, orgPointer, orgBytes); err != nil {
		t.Fatalf("WriteOrgCache: %v", err)
	}
	t.Setenv(EnvRulesFile, "")
	loadedOrg := Load(orgRoot, orgCommon)
	if len(loadedOrg.RuleSets) != 1 || len(loadedOrg.Warnings) != 0 {
		t.Fatalf("org cache layer = sets %d warnings %v", len(loadedOrg.RuleSets), loadedOrg.Warnings)
	}
	orgRes, err := redaction.RedactWithRules("token-probe-aaaa-aaaa sk-CORPUSfakekey000000000000000000000000", loadedOrg.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(orgRes.Text, "token-probe-aaaa-aaaa") || strings.Contains(orgRes.Text, "sk-CORPUSfakekey") {
		t.Errorf("org layer output leaked synthetic value: %q", orgRes.Text)
	}

	// Digest-mismatched cache at runtime is refused with a loud warning.
	orgRulesPath, orgMetaPath := CachePaths(orgCommon)
	cachedBytes, readErr := os.ReadFile(orgRulesPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err := writeFileAtomic(orgRulesPath, append(cachedBytes, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	loadedDigest := Load(orgRoot, orgCommon)
	if len(loadedDigest.RuleSets) != 0 || !strings.Contains(strings.Join(loadedDigest.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(strings.Join(loadedDigest.Warnings, "\n"), "content digest does not match") {
		t.Errorf("digest-mismatched cache not refused loudly: sets=%d warnings=%v", len(loadedDigest.RuleSets), loadedDigest.Warnings)
	}

	// Invalid cached rules content at runtime is refused with a loud warning.
	invalidCached := []byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"broad","pattern":".*","type":"token"}]}`)
	invalidPointer := orgPointer
	invalidPointer.SHA256 = sha256Pin(invalidCached)
	invalidMeta, _ := json.Marshal(OrgRulesMeta{
		Source: invalidPointer.Source, Path: invalidPointer.Path,
		Commit: invalidPointer.Commit, SHA256: invalidPointer.SHA256,
	})
	if err := writeFileAtomic(orgRulesPath, invalidCached, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(orgMetaPath, invalidMeta, 0o600); err != nil {
		t.Fatal(err)
	}
	writeRepoFile(t, orgRoot, repoConfigFile, `{"orgRules":{"source":"`+invalidPointer.Source+`","path":"`+invalidPointer.Path+`","commit":"`+invalidPointer.Commit+`","sha256":"`+invalidPointer.SHA256+`"}}`)
	loadedInvalidOrg := Load(orgRoot, orgCommon)
	if len(loadedInvalidOrg.RuleSets) != 0 || !strings.Contains(strings.Join(loadedInvalidOrg.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(strings.Join(loadedInvalidOrg.Warnings, "\n"), "valid rules file") {
		t.Errorf("invalid cached rules not refused loudly: sets=%d warnings=%v", len(loadedInvalidOrg.RuleSets), loadedInvalidOrg.Warnings)
	}

	// Missing cache + repo rules: org warning loud, repo/built-in still apply.
	missingRoot := t.TempDir()
	missingCommon := t.TempDir()
	writeRepoFile(t, missingRoot, RepoRulesFile, repoRule)
	writeRepoFile(t, missingRoot, repoConfigFile, `{"orgRules":{"source":"`+orgPointer.Source+`","path":"`+orgPointer.Path+`","commit":"`+orgPointer.Commit+`","sha256":"`+orgPointer.SHA256+`"}}`)
	loadedMissingOrg := Load(missingRoot, missingCommon)
	missingWarn := strings.Join(loadedMissingOrg.Warnings, "\n")
	for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", orgPointer.Source, orgPointer.Path, orgPointer.Commit} {
		if !strings.Contains(missingWarn, want) {
			t.Errorf("missing org cache warning missing %q: %v", want, loadedMissingOrg.Warnings)
		}
	}
	if len(loadedMissingOrg.RuleSets) != 1 {
		t.Errorf("missing org cache sets = %d, want repo-only 1", len(loadedMissingOrg.RuleSets))
	}
	// Warning repeats every load (never silent after first run).
	again := Load(missingRoot, missingCommon)
	if len(again.Warnings) == 0 || !strings.Contains(strings.Join(again.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("missing org cache warning did not repeat: %v", again.Warnings)
	}
	// Repo and built-in rules still apply.
	stillOrgRes, err := redaction.RedactWithRules("ACME_FAKEFAKEFAKEFAKEFAKE sk-CORPUSfakekey000000000000000000000000", loadedMissingOrg.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stillOrgRes.Text, redaction.Placeholder(redaction.TypeToken)) || !strings.Contains(stillOrgRes.Text, redaction.Placeholder(redaction.TypeAPIKey)) {
		t.Errorf("missing org cache weakened repo/built-in redaction: %q", stillOrgRes.Text)
	}

	// Stale pin cache refused with loud warning.
	staleRoot := t.TempDir()
	staleCommon := t.TempDir()
	stalePointer := orgPointer
	stalePointer.Commit = strings.Repeat("c", 40)
	writeRepoFile(t, staleRoot, repoConfigFile, `{"orgRules":{"source":"`+stalePointer.Source+`","path":"`+stalePointer.Path+`","commit":"`+stalePointer.Commit+`","sha256":"`+stalePointer.SHA256+`"}}`)
	if err := WriteOrgCache(staleCommon, orgPointer, orgBytes); err != nil {
		t.Fatal(err)
	}
	loadedStale := Load(staleRoot, staleCommon)
	if len(loadedStale.RuleSets) != 0 || !strings.Contains(strings.Join(loadedStale.Warnings, "\n"), "stale pin") {
		t.Errorf("stale cache not refused loudly: sets=%d warnings=%v", len(loadedStale.RuleSets), loadedStale.Warnings)
	}

	// Malformed pointer (credential-bearing source) warns without echoing value.
	malformedRoot := t.TempDir()
	writeRepoFile(t, malformedRoot, repoConfigFile, `{"orgRules":{"source":"https://user:pass@example.com/org/rules.git","path":"rules.json","commit":"`+orgPointer.Commit+`","sha256":"`+orgPointer.SHA256+`"}}`)
	loadedMalformed := Load(malformedRoot, t.TempDir())
	malformedWarn := strings.Join(loadedMalformed.Warnings, "\n")
	if !strings.Contains(malformedWarn, "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("malformed pointer warning missing: %v", loadedMalformed.Warnings)
	}
	if strings.Contains(malformedWarn, "user:pass") {
		t.Errorf("malformed pointer warning echoed credentials: %v", loadedMalformed.Warnings)
	}

	// Unparseable config warns loudly (org configuration unknown).
	unparseableRoot := t.TempDir()
	writeRepoFile(t, unparseableRoot, repoConfigFile, "{not json")
	loadedUnparseable := Load(unparseableRoot, t.TempDir())
	if !strings.Contains(strings.Join(loadedUnparseable.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("unparseable config warning missing: %v", loadedUnparseable.Warnings)
	}
}

func TestLoadRequiredUnavailableSignal(t *testing.T) {
	t.Setenv(EnvRulesFile, "")

	t.Run("valid required layers are available", func(t *testing.T) {
		root := t.TempDir()
		common := t.TempDir()
		rules := validRulesBytes(t)
		pointer := validPointer(t, rules)
		writeRepoFile(t, root, RepoRulesFile, string(rules))
		if err := WriteOrgCache(common, pointer, rules); err != nil {
			t.Fatalf("WriteOrgCache: %v", err)
		}
		writeRepoFile(t, root, repoConfigFile, `{"orgRules":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
		loaded := Load(root, common)
		if loaded.RequiredUnavailable {
			t.Fatalf("valid repo/org layers marked unavailable: warnings=%v", loaded.Warnings)
		}
		if len(loaded.RuleSets) != 2 || len(loaded.Warnings) != 0 {
			t.Fatalf("valid repo/org layers = sets %d warnings %v", len(loaded.RuleSets), loaded.Warnings)
		}
	})

	t.Run("invalid committed repo rules set required unavailable", func(t *testing.T) {
		root := t.TempDir()
		writeRepoFile(t, root, RepoRulesFile, `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"bad","pattern":"SYNTHETIC_BAD_[","type":"token"}]}`)
		loaded := Load(root, t.TempDir())
		if !loaded.RequiredUnavailable {
			t.Fatalf("invalid committed repo rules did not set RequiredUnavailable (warnings=%v)", loaded.Warnings)
		}
		if len(loaded.RuleSets) != 0 {
			t.Fatalf("invalid committed repo rules loaded sets=%d", len(loaded.RuleSets))
		}
	})

	t.Run("malformed or unreadable orgRules config sets required unavailable", func(t *testing.T) {
		for _, body := range []string{
			`{"orgRules":{"source":"https://user:pass@example.com/org/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`,
			"{not json",
		} {
			root := t.TempDir()
			writeRepoFile(t, root, repoConfigFile, body)
			loaded := Load(root, t.TempDir())
			if !loaded.RequiredUnavailable {
				t.Errorf("malformed/unreadable org config did not set RequiredUnavailable (warnings=%v)", loaded.Warnings)
			}
		}
	})

	t.Run("missing stale or invalid org rules cache sets required unavailable", func(t *testing.T) {
		rules := validRulesBytes(t)
		pointer := validPointer(t, rules)
		root := t.TempDir()
		writeRepoFile(t, root, repoConfigFile, `{"orgRules":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)

		missing := Load(root, t.TempDir())
		if !missing.RequiredUnavailable {
			t.Errorf("missing org cache did not set RequiredUnavailable")
		}

		common := t.TempDir()
		if err := WriteOrgCache(common, pointer, rules); err != nil {
			t.Fatalf("WriteOrgCache: %v", err)
		}
		rulesPath, _ := CachePaths(common)
		cached, err := os.ReadFile(rulesPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(rulesPath, append(cached, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		digest := Load(root, common)
		if !digest.RequiredUnavailable {
			t.Errorf("digest-mismatched org cache did not set RequiredUnavailable")
		}
	})

	t.Run("optional local rules remain advisory and never set required unavailable", func(t *testing.T) {
		root := t.TempDir()
		writeRepoFile(t, root, RepoRulesFile, string(validRulesBytes(t)))
		t.Setenv(EnvRulesFile, filepath.Join(t.TempDir(), "missing-local-rules.json"))
		loaded := Load(root, t.TempDir())
		if loaded.RequiredUnavailable {
			t.Fatalf("invalid optional local rules set RequiredUnavailable (warnings=%v)", loaded.Warnings)
		}
		if !strings.Contains(strings.Join(loaded.Warnings, "\n"), "LOCAL REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("invalid optional local rules warning missing: %v", loaded.Warnings)
		}
		if len(loaded.RuleSets) != 1 {
			t.Errorf("valid repo layer dropped by optional local warning: sets=%d", len(loaded.RuleSets))
		}
	})

	t.Run("match-nothing repo advisory stays available", func(t *testing.T) {
		root := t.TempDir()
		writeRepoFile(t, root, RepoRulesFile, `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"never-matches","pattern":"NEVERMATCH_[0-9]{8}","type":"secret"}]}`)
		loaded := Load(root, t.TempDir())
		if loaded.RequiredUnavailable {
			t.Fatalf("advisory match-nothing repo rules set RequiredUnavailable (warnings=%v)", loaded.Warnings)
		}
		if !strings.Contains(strings.Join(loaded.Warnings, "\n"), "REPO REDACTION RULES ADVISORY") {
			t.Errorf("advisory warning missing: %v", loaded.Warnings)
		}
	})
}

func TestLoadEnvOverrideCannotWeakenBuiltins(t *testing.T) {
	t.Setenv(EnvRulesFile, "")
	envPath := writeRepoFile(t, t.TempDir(), "overlap-local.json",
		`{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"overlap-sk-token","pattern":"sk-[A-Za-z0-9_]{16,}","type":"token"}]}`)
	t.Setenv(EnvRulesFile, envPath)
	loaded := Load(t.TempDir(), t.TempDir())
	if len(loaded.RuleSets) != 1 {
		t.Fatalf("env rule set not loaded: sets=%d warnings=%v", len(loaded.RuleSets), loaded.Warnings)
	}
	res, err := redaction.RedactWithRules("key sk-CORPUSfakekey000000000000000000000000", loaded.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "sk-CORPUSfakekey") || !strings.Contains(res.Text, "[REDACTED:api-key]") {
		t.Errorf("built-in api-key not preserved with overlapping env rule: %q", res.Text)
	}
	if strings.Contains(res.Text, "[REDACTED:token]") {
		t.Errorf("env custom overlap retyped built-in api-key: %q", res.Text)
	}
}

func TestWriteOrgCacheFilesystemFailureIsValueFree(t *testing.T) {
	rulesBytes := validRulesBytes(t)
	pointer := validPointer(t, rulesBytes)
	common := filepath.Join(t.TempDir(), "MARKER_CACHE_WRITE_PATH")
	if err := os.MkdirAll(common, 0o755); err != nil {
		t.Fatal(err)
	}
	// Force MkdirAll(<common>/promptpacket) to fail with a regular file there.
	if err := os.WriteFile(filepath.Join(common, "promptpacket"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := WriteOrgCache(common, pointer, rulesBytes)
	if err == nil {
		t.Fatal("WriteOrgCache succeeded despite blocked cache directory")
	}
	if !strings.Contains(err.Error(), "could not write org rules cache") || !strings.Contains(err.Error(), "filesystem error") {
		t.Errorf("cache write error = %q, want fixed reason category", err.Error())
	}
	if strings.Contains(err.Error(), "MARKER_") || strings.Contains(err.Error(), common) {
		t.Errorf("cache write error leaked raw path/marker: %q", err.Error())
	}
}

func TestLoadOrgMatchNothingAdvisory(t *testing.T) {
	t.Setenv(EnvRulesFile, "")
	root := t.TempDir()
	common := t.TempDir()
	neverPattern := "ORGNEVER_[0-9]{8}"
	orgBytes := []byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"org-never","pattern":"` + neverPattern + `","type":"secret"}]}`)
	pointer := validPointer(t, orgBytes)
	writeRepoFile(t, root, repoConfigFile, `{"orgRules":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
	if err := WriteOrgCache(common, pointer, orgBytes); err != nil {
		t.Fatal(err)
	}
	loaded := Load(root, common)
	if len(loaded.RuleSets) != 1 {
		t.Fatalf("org match-nothing rules not in force (valid rules still apply): sets=%d warnings=%v", len(loaded.RuleSets), loaded.Warnings)
	}
	joined := strings.Join(loaded.Warnings, "\n")
	if !strings.Contains(joined, "ORG REDACTION RULES ADVISORY") || !strings.Contains(joined, "org-never") {
		t.Errorf("org match-nothing advisory missing: %v", loaded.Warnings)
	}
	if strings.Contains(joined, neverPattern) {
		t.Errorf("org advisory leaked rule pattern: %v", loaded.Warnings)
	}
}

func TestLoadRuntimeWarningsNeverEchoUntrustedMarkers(t *testing.T) {
	t.Setenv(EnvRulesFile, "")

	// Repo rules with unknown field / unknown type markers: loud warning but no marker echo.
	repoMarkers := []string{
		`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[],"MARKER_REPO_ROOT_FIELD":1}`,
		`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_REPO_TYPE"}]}`,
	}
	for _, body := range repoMarkers {
		root := t.TempDir()
		writeRepoFile(t, root, RepoRulesFile, body)
		loaded := Load(root, t.TempDir())
		joined := strings.Join(loaded.Warnings, "\n")
		if !strings.Contains(joined, "REPO REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("repo invalid marker warning missing: %v", loaded.Warnings)
		}
		if strings.Contains(joined, "MARKER_") {
			t.Errorf("repo warning echoed untrusted marker: %v", loaded.Warnings)
		}
	}

	// Env override with unknown type marker: loud warning, no marker echo.
	envRoot := t.TempDir()
	envPath := writeRepoFile(t, t.TempDir(), "env-bad.json",
		`{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"local","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_ENV_TYPE"}]}`)
	t.Setenv(EnvRulesFile, envPath)
	loadedEnv := Load(envRoot, t.TempDir())
	envJoined := strings.Join(loadedEnv.Warnings, "\n")
	if !strings.Contains(envJoined, "LOCAL REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("env invalid marker warning missing: %v", loadedEnv.Warnings)
	}
	if strings.Contains(envJoined, "MARKER_") {
		t.Errorf("env warning echoed untrusted marker: %v", loadedEnv.Warnings)
	}
	t.Setenv(EnvRulesFile, "")

	// Org pointer unknown field / query-credential markers: loud warning, no marker echo.
	orgPointerMarkers := []string{
		`{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `","MARKER_ORG_FIELD":1}}`,
		`{"orgRules":{"source":"https://github.com/acme/rules.git?token=MARKER_ORG_QUERY","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`,
		`{"orgRules":{"source":"https://github.com/acme/rules.git#MARKER_ORG_FRAGMENT","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`,
		`{"orgRules":{"source":"https://github.com/acme/rules.git","SOURCE":"https://github.com/acme/other.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`,
		`{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"},"ORGRULES":{"source":"https://github.com/acme/other.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `","MARKER_CFG_DUP":1}}`,
	}
	for _, cfgBody := range orgPointerMarkers {
		root := t.TempDir()
		writeRepoFile(t, root, repoConfigFile, cfgBody)
		loaded := Load(root, t.TempDir())
		joined := strings.Join(loaded.Warnings, "\n")
		if !strings.Contains(joined, "ORG REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("org malformed pointer warning missing: %v", loaded.Warnings)
		}
		if strings.Contains(joined, "MARKER_") {
			t.Errorf("org pointer warning echoed untrusted marker: %v", loaded.Warnings)
		}
	}
}

func TestStubGitHelperForFetchTimeout(t *testing.T) {
	if os.Getenv("PROMPTPACKET_STUB_GIT") == "" {
		return
	}
	if os.Getenv("PROMPTPACKET_STUB_GIT_CHILD") != "" {
		time.Sleep(1800 * time.Millisecond)
		os.Exit(0)
	}
	args := make([]string, 0, len(os.Args))
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-test.") {
			continue
		}
		args = append(args, a)
	}
	if len(args) == 0 {
		os.Exit(2)
	}
	switch args[0] {
	case "init":
		os.Exit(0)
	case "fetch":
		child := exec.Command(os.Args[0], "-test.run=TestStubGitHelperForFetchTimeout", "child-sleep")
		child.Env = append(os.Environ(), "PROMPTPACKET_STUB_GIT_CHILD=1")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		_ = child.Start()
		time.Sleep(10 * time.Second)
		os.Exit(0)
	default:
		os.Exit(3)
	}
}

func TestFetchOrgRulesTimeoutIsBoundedWithPipeHoldingChild(t *testing.T) {
	oldTimeout := orgFetchTimeout
	oldWait := orgFetchWaitDelay
	oldExe := orgGitExecutable
	oldPrefix := orgGitPrefixArgs
	t.Cleanup(func() {
		orgFetchTimeout = oldTimeout
		orgFetchWaitDelay = oldWait
		orgGitExecutable = oldExe
		orgGitPrefixArgs = oldPrefix
	})
	orgFetchTimeout = 1 * time.Second
	orgFetchWaitDelay = 100 * time.Millisecond
	orgGitExecutable = os.Args[0]
	orgGitPrefixArgs = []string{"-test.run=TestStubGitHelperForFetchTimeout"}
	t.Setenv("PROMPTPACKET_STUB_GIT", "1")

	pointer := validPointer(t, validRulesBytes(t))
	start := time.Now()
	_, err := FetchOrgRules(pointer)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("hanging stub git fetch succeeded")
	}
	if !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "download failed") {
		t.Errorf("timeout error = %q, want bounded download failure/timed out", err.Error())
	}
	if elapsed > 1600*time.Millisecond {
		t.Errorf("timeout not bounded with pipe-holding child: elapsed %s", elapsed)
	}
}

func TestParseOrgPolicyPointerValidation(t *testing.T) {
	commit := strings.Repeat("a", 40)
	sha := "sha256:" + strings.Repeat("b", 64)
	good := []string{
		`{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`,
		`{"source":"file:///tmp/acme-policy.git","path":"nested/policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`,
		`{"source":"git@github.com:acme/policy.git","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`,
	}
	for _, body := range good {
		p, err := ParseOrgPolicyPointer(json.RawMessage(body))
		if err != nil {
			t.Errorf("valid orgPolicy pointer rejected: %v\n%s", err, body)
			continue
		}
		if p.Validate() != nil {
			t.Errorf("Validate rejected parsed pointer: %s", body)
		}
	}
	bad := []struct {
		name string
		body string
		want string
	}{
		{"non-object", `[]`, "JSON object"},
		{"unknown field", `{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `","MARKER_POLICY_POINTER_FIELD":1}`, "unknown field"},
		{"duplicate key", `{"source":"https://github.com/acme/policy.git","source":"https://github.com/acme/other.git","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`, "duplicate JSON object key"},
		{"missing sha", `{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + commit + `"}`, "sha256 must be"},
		{"credential source", `{"source":"https://user:pass@github.com/acme/policy.git","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`, "must not embed credentials"},
		{"query source", `{"source":"https://github.com/acme/policy.git?token=MARKER_TOKEN","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`, "query string or fragment"},
		{"remote helper", `{"source":"ext::sh-c-id","path":"policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`, "remote-helper"},
		{"bad path", `{"source":"https://github.com/acme/policy.git","path":"../policy.json","commit":"` + commit + `","sha256":"` + sha + `"}`, "clean repository-relative"},
		{"short commit", `{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"abc","sha256":"` + sha + `"}`, "40-character"},
		{"bad sha", `{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + commit + `","sha256":"md5:abc"}`, "sha256:"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseOrgPolicyPointer(json.RawMessage(tc.body))
			if err == nil {
				t.Fatalf("accepted invalid orgPolicy pointer: %s", tc.body)
			}
			if !strings.Contains(err.Error(), "orgPolicy") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want orgPolicy + %q", err.Error(), tc.want)
			}
			for _, secret := range []string{"user:pass", "MARKER_"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("orgPolicy error echoed %q: %q", secret, err.Error())
				}
			}
		})
	}
}

func TestOrgPolicyCacheWriteVerifyAndFailureReasons(t *testing.T) {
	policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`)
	pointer := OrgPolicyPointer{
		Source: "https://github.com/acme/promptpacket-policy.git",
		Path:   "policy.json",
		Commit: strings.Repeat("a", 40),
		SHA256: sha256Pin(policyBytes),
	}
	common := t.TempDir()
	if _, reason := CheckOrgPolicyCache(pointer, common); reason != OrgPolicyCacheReasonMissing {
		t.Errorf("missing policy cache reason = %q, want %q", reason, OrgPolicyCacheReasonMissing)
	}
	if err := WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
		t.Fatalf("WriteOrgPolicyCache: %v", err)
	}
	policyPath, metaPath := PolicyCachePaths(common)
	if !strings.HasPrefix(policyPath, filepath.Join(common, "promptpacket")) {
		t.Errorf("policy cache path = %s, want under common git dir promptpacket/", policyPath)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{policyPath, metaPath} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatalf("stat %s: %v", p, err)
			}
			if perm := info.Mode().Perm(); perm != 0o600 {
				t.Errorf("cache file %s mode = %o, want 600", filepath.Base(p), perm)
			}
		}
	}
	gotBytes, reason := CheckOrgPolicyCache(pointer, common)
	if reason != "" || string(gotBytes) != string(policyBytes) {
		t.Fatalf("CheckOrgPolicyCache = reason %q bytes match %v", reason, string(gotBytes) == string(policyBytes))
	}
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]any
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("policy meta invalid: %v\n%s", err, metaRaw)
	}
	for k, want := range map[string]string{"source": pointer.Source, "path": pointer.Path, "commit": pointer.Commit, "sha256": pointer.SHA256} {
		if meta[k] != want {
			t.Errorf("policy meta[%s] = %v, want %q", k, meta[k], want)
		}
	}
	// Stale pin.
	stale := pointer
	stale.Commit = strings.Repeat("b", 40)
	if _, reason := CheckOrgPolicyCache(stale, common); reason != OrgPolicyCacheReasonStale {
		t.Errorf("stale policy reason = %q, want %q", reason, OrgPolicyCacheReasonStale)
	}
	// Digest tamper.
	if err := os.WriteFile(policyPath, append(append([]byte(nil), policyBytes...), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, reason := CheckOrgPolicyCache(pointer, common); reason != OrgPolicyCacheReasonDigest {
		t.Errorf("digest policy reason = %q, want %q", reason, OrgPolicyCacheReasonDigest)
	}
	// Invalid metadata (malformed, unknown field, duplicate key).
	for _, body := range []string{"not json", `{"source":"x","path":"y","commit":"z","sha256":"w","extra":1}`, `{"source":"x","source":"y","path":"y","commit":"z","sha256":"w"}`} {
		if err := os.WriteFile(metaPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, reason := CheckOrgPolicyCache(pointer, common); reason != OrgPolicyCacheReasonMetaInvalid {
			t.Errorf("invalid policy meta reason = %q, want %q (body %s)", reason, OrgPolicyCacheReasonMetaInvalid, body)
		}
	}
	// Write refuses digest mismatch and writes value-free error.
	badPointer := pointer
	badPointer.SHA256 = "sha256:" + strings.Repeat("0", 64)
	if err := WriteOrgPolicyCache(t.TempDir(), badPointer, policyBytes); err != ErrOrgPolicyWrite {
		t.Errorf("WriteOrgPolicyCache digest mismatch error = %v, want ErrOrgPolicyWrite", err)
	}
	// Cache-write failure due to file blocking parent directory is a fixed reason.
	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, "promptpacket"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteOrgPolicyCache(blocked, pointer, policyBytes); err != ErrOrgPolicyWrite {
		t.Errorf("WriteOrgPolicyCache blocked dir error = %v, want ErrOrgPolicyWrite", err)
	}
	RemoveOrgPolicyCache(common)
	if _, reason := CheckOrgPolicyCache(pointer, common); reason != OrgPolicyCacheReasonMissing {
		t.Errorf("removed policy cache reason = %q, want missing", reason)
	}
}

func TestFetchOrgPolicyViaLocalGitFixtureAndTimeout(t *testing.T) {
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	sourceDir := t.TempDir()
	runGit(t, sourceDir, "init", "-q", "-b", "main")
	runGit(t, sourceDir, "config", "user.name", "Test User")
	runGit(t, sourceDir, "config", "user.email", "test@example.com")
	runGit(t, sourceDir, "config", "commit.gpgsign", "false")
	policyBytes := []byte(`{"settings":{"hookTimeoutSeconds":{"min":1,"max":10}}}`)
	if err := os.MkdirAll(filepath.Join(sourceDir, "ops"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "ops", "policy.json"), policyBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, sourceDir, "add", "-A")
	runGit(t, sourceDir, "commit", "-q", "-m", "synthetic org policy fixture")
	commit := runGit(t, sourceDir, "rev-parse", "HEAD")
	pointer := OrgPolicyPointer{
		Source: filepath.ToSlash(sourceDir),
		Path:   "ops/policy.json",
		Commit: commit,
		SHA256: sha256Pin(policyBytes),
	}
	got, err := FetchOrgPolicyWithTimeout(pointer, 5*time.Second)
	if err != nil {
		t.Fatalf("FetchOrgPolicyWithTimeout: %v", err)
	}
	if string(got) != string(policyBytes) {
		t.Errorf("fetched policy bytes = %q, want %q", string(got), policyBytes)
	}
	// Digest mismatch and missing path are value-free reasons.
	badDigest := pointer
	badDigest.SHA256 = "sha256:" + strings.Repeat("0", 64)
	if _, err := FetchOrgPolicyWithTimeout(badDigest, 5*time.Second); err == nil || !strings.Contains(err.Error(), "content digest does not match") {
		t.Errorf("digest mismatch error = %v", err)
	}
	badPath := pointer
	badPath.Path = "ops/missing.json"
	if _, err := FetchOrgPolicyWithTimeout(badPath, 5*time.Second); err == nil || !strings.Contains(err.Error(), "policy file path was not found") {
		t.Errorf("missing path error = %v", err)
	}
	// Credential pointer validation rejects before shelling out.
	badPointer := pointer
	badPointer.Source = "https://user:pass@example.com/org/policy.git"
	if _, err := FetchOrgPolicyWithTimeout(badPointer, 5*time.Second); err == nil || strings.Contains(err.Error(), "user:pass") {
		t.Errorf("credential pointer error = %v", err)
	}
}

func TestFetchOrgRulesWithTimeoutUsesExplicitTimeout(t *testing.T) {
	oldTimeout := orgFetchTimeout
	oldWait := orgFetchWaitDelay
	oldExe := orgGitExecutable
	oldPrefix := orgGitPrefixArgs
	t.Cleanup(func() {
		orgFetchTimeout = oldTimeout
		orgFetchWaitDelay = oldWait
		orgGitExecutable = oldExe
		orgGitPrefixArgs = oldPrefix
	})
	// Package default remains 30s; the explicit per-call timeout drives the
	// bounded fetch (as used by init's orgRulesFetchTimeoutSeconds setting).
	orgFetchTimeout = 30 * time.Second
	orgFetchWaitDelay = 100 * time.Millisecond
	orgGitExecutable = os.Args[0]
	orgGitPrefixArgs = []string{"-test.run=TestStubGitHelperForFetchTimeout"}
	t.Setenv("PROMPTPACKET_STUB_GIT", "1")

	pointer := validPointer(t, validRulesBytes(t))
	start := time.Now()
	_, err := FetchOrgRulesWithTimeout(pointer, 300*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("hanging stub git fetch succeeded")
	}
	if !strings.Contains(err.Error(), "timed out after 300ms") {
		t.Errorf("explicit timeout error = %q, want 300ms timeout reason", err.Error())
	}
	if elapsed > 900*time.Millisecond {
		t.Errorf("explicit timeout not honoured: elapsed %s", elapsed)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func newOrgRulesGitFixture(t *testing.T) (source, rulesPath, commit string, rulesBytes []byte) {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test User")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "commit.gpgsign", "false")
	rulesBytes = []byte(`{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	writeRepoFile(t, dir, "ops/rules.json", string(rulesBytes))
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-q", "-m", "synthetic org rules fixture")
	commit = runGit(t, dir, "rev-parse", "HEAD")
	return dir, "ops/rules.json", commit, rulesBytes
}

func TestFetchOrgRulesViaLocalGitFixture(t *testing.T) {
	sourceDir, relPath, commit, rulesBytes := newOrgRulesGitFixture(t)
	source := filepath.ToSlash(sourceDir)
	pointer := OrgRulesPointer{
		Source: source,
		Path:   relPath,
		Commit: commit,
		SHA256: sha256Pin(rulesBytes),
	}
	got, err := FetchOrgRules(pointer)
	if err != nil {
		t.Fatalf("FetchOrgRules: %v", err)
	}
	if string(got) != string(rulesBytes) {
		t.Errorf("fetched bytes = %q, want %q", got, rulesBytes)
	}

	// Download failure (nonexistent source).
	badSource := pointer
	badSource.Source = filepath.ToSlash(filepath.Join(t.TempDir(), "missing-rules-repo.git"))
	if _, err := FetchOrgRules(badSource); err == nil || !strings.Contains(err.Error(), "download failed") {
		t.Errorf("bad source error = %v, want download failed", err)
	}

	// Missing pinned commit.
	badCommit := pointer
	badCommit.Commit = strings.Repeat("0", 40)
	if _, err := FetchOrgRules(badCommit); err == nil || !strings.Contains(err.Error(), "pinned commit is not available") {
		t.Errorf("missing commit error = %v, want pinned commit not available", err)
	}

	// Missing path at pinned commit.
	badPath := pointer
	badPath.Path = "ops/missing.json"
	if _, err := FetchOrgRules(badPath); err == nil || !strings.Contains(err.Error(), "rules file path was not found") {
		t.Errorf("missing path error = %v, want rules path not found", err)
	}

	// Digest mismatch (stale/tampered pin).
	badDigest := pointer
	badDigest.SHA256 = "sha256:" + strings.Repeat("0", 64)
	if _, err := FetchOrgRules(badDigest); err == nil || !strings.Contains(err.Error(), "content digest does not match") {
		t.Errorf("digest mismatch error = %v, want digest mismatch", err)
	}

	// Invalid pointer never shells out.
	badPointer := pointer
	badPointer.Source = "https://user:pass@example.com/org/rules.git"
	if _, err := FetchOrgRules(badPointer); err == nil || strings.Contains(err.Error(), "user:pass") {
		t.Errorf("credential pointer error = %v, want value-free validation error", err)
	}
}

func TestLoadLocalOverrideIndependentOfRepo(t *testing.T) {
	validRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"local-probe","pattern":"local-probe-[a-z]+","type":"credential"}]}`

	t.Setenv(EnvRulesFile, "")
	if set, warnings := LoadLocalOverride(); set != nil || len(warnings) != 0 {
		t.Errorf("unset %s = set %v warnings %v, want silent nil", EnvRulesFile, set, warnings)
	}

	validPath := writeRepoFile(t, t.TempDir(), "local-rules.json", validRule)
	t.Setenv(EnvRulesFile, validPath)
	set, warnings := LoadLocalOverride()
	if set == nil || len(warnings) != 1 || !strings.Contains(warnings[0], "LOCAL REDACTION RULES ADVISORY") || !strings.Contains(warnings[0], "local-probe") {
		t.Fatalf("valid local override = set %v warnings %v, want rule set with advisory warning", set, warnings)
	}
	res, err := redaction.RedactWithRules("synthetic local-probe-aaaa", set)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "local-probe-aaaa") || !strings.Contains(res.Text, "[REDACTED:credential]") {
		t.Errorf("local override did not redact: %q", res.Text)
	}

	marker := "MARKER_MISSING_LOCAL_OVERRIDE_PATH"
	t.Setenv(EnvRulesFile, filepath.Join(t.TempDir(), marker+".json"))
	set, warnings = LoadLocalOverride()
	if set != nil || len(warnings) == 0 {
		t.Fatalf("missing local override = set %v warnings %v, want loud warning and nil set", set, warnings)
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "LOCAL REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(joined, EnvRulesFile) {
		t.Errorf("missing local override warning missing banner: %v", warnings)
	}
	if strings.Contains(joined, marker) {
		t.Errorf("missing local override warning leaked path marker: %v", warnings)
	}
}
