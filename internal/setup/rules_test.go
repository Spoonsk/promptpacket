package setup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
)

func setupTestExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "promptreceipts")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func setupRuleSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func setupValidRules(field string) string {
	return `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"` + field + `-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
}

func writeSetupFile(t *testing.T, root, rel, content string) string {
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

func setupGitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRulesFixtureRepo(t *testing.T, rulesContent string) (source, path, commit, sha string) {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	dir := t.TempDir()
	setupGitRun(t, dir, "init", "-q", "-b", "main")
	setupGitRun(t, dir, "config", "user.name", "Test User")
	setupGitRun(t, dir, "config", "user.email", "test@example.com")
	setupGitRun(t, dir, "config", "commit.gpgsign", "false")
	rel := "rules.json"
	writeSetupFile(t, dir, rel, rulesContent)
	setupGitRun(t, dir, "add", "-A")
	setupGitRun(t, dir, "commit", "-q", "-m", "synthetic org rules fixture")
	return filepath.ToSlash(dir), rel, setupGitRun(t, dir, "rev-parse", "HEAD"), setupRuleSHA([]byte(rulesContent))
}

func orgConfigJSON(source, path, commit, sha string) string {
	return `{"orgRules":{"source":"` + source + `","path":"` + path + `","commit":"` + commit + `","sha256":"` + sha + `"}}`
}

func hasWarningContaining(warnings []string, want string) bool {
	for _, w := range warnings {
		if strings.Contains(w, want) {
			return true
		}
	}
	return false
}

func TestInitValidatesCommittedRepoRules(t *testing.T) {
	t.Run("valid repo rules recognized", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, rulelayers.RepoRulesFile, setupValidRules("acme"))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init with valid repo rules: %v", err)
		}
		if !res.RepoRulesPresent || res.RepoRulesCount != 1 {
			t.Errorf("repo rules result = present %v count %d, want true/1", res.RepoRulesPresent, res.RepoRulesCount)
		}
		if hasWarningContaining(res.Warnings, "REPO REDACTION RULES") || hasWarningContaining(res.Warnings, "ORG REDACTION RULES") {
			t.Errorf("valid repo rules warnings = %v, want none for redaction layers", res.Warnings)
		}
	})

	t.Run("match-nothing repo rule warns value-free", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		neverPattern := "NEVERMATCH_[0-9]{8}"
		writeSetupFile(t, repo.Root, rulelayers.RepoRulesFile,
			`{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"never-matches","pattern":"`+neverPattern+`","type":"secret"}]}`)
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init with match-nothing rule: %v", err)
		}
		joined := strings.Join(res.Warnings, "\n")
		if !strings.Contains(joined, "REPO REDACTION RULES ADVISORY") || !strings.Contains(joined, "never-matches") {
			t.Errorf("match-nothing warning missing: %v", res.Warnings)
		}
		if strings.Contains(joined, neverPattern) {
			t.Errorf("warning leaked rule pattern: %v", res.Warnings)
		}
	})

	invalidCases := []struct {
		name    string
		content string
		want    string
		forbid  []string
	}{
		{"malformed JSON", "{not json", "strict JSON", nil},
		{"match-everything", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"broad","pattern":".+","type":"token"}]}`, "match-everything", nil},
		{"duplicate root key marker", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","MARKER_INIT_DUP":1,"MARKER_INIT_DUP":2,"rules":[]}`, "duplicate JSON object key", []string{"MARKER_INIT_DUP"}},
		{"duplicate rule field", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"dupfield","pattern":"ACME_[A-Za-z0-9]{16,}","pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]}`, "duplicate JSON object key", nil},
		{"unknown type marker", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"bad-type","pattern":"ACME_[A-Za-z0-9]{16,}","type":"MARKER_INIT_TYPE"}]}`, "unknown placeholder type", []string{"MARKER_INIT_TYPE"}},
		{"unknown field marker", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"typo","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token","MARKER_INIT_FIELD":true}]}`, "unknown field", []string{"MARKER_INIT_FIELD"}},
		{"duplicate id", `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"dup","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"},{"id":"dup","pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]}`, "duplicate rule id", nil},
	}
	for _, tc := range invalidCases {
		t.Run("invalid repo rules fail init before changes: "+tc.name, func(t *testing.T) {
			repo := newTempRepo(t)
			exe := setupTestExe(t)
			writeSetupFile(t, repo.Root, rulelayers.RepoRulesFile, tc.content)
			_, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
			if err == nil {
				t.Fatalf("invalid repo rules did not fail init")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("init error = %q, want %q", err.Error(), tc.want)
			}
			for _, marker := range tc.forbid {
				if strings.Contains(err.Error(), marker) {
					t.Errorf("init error echoed untrusted marker %q: %q", marker, err.Error())
				}
			}
			if _, statErr := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(statErr) {
				t.Errorf("config written despite invalid repo rules (err=%v)", statErr)
			}
			hooksDir, herr := repo.HooksDir()
			if herr != nil {
				t.Fatal(herr)
			}
			for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
				if _, statErr := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(statErr) {
					t.Errorf("hook %s installed despite invalid repo rules (err=%v)", hook, statErr)
				}
			}
		})
	}
}

func TestInitMalformedOrgRulesPointerFailsBeforeChanges(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"non-object", `{"orgRules":[]}`, "orgRules"},
		{"missing field", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `"}}`, "sha256"},
		{"credential URL", `{"orgRules":{"source":"https://user:pass@github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "must not embed credentials"},
		{"query credential source", `{"orgRules":{"source":"https://github.com/acme/rules.git?token=MARKER_INIT_QUERY","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "query string or fragment"},
		{"fragment credential source", `{"orgRules":{"source":"https://github.com/acme/rules.git#MARKER_INIT_FRAGMENT","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "query string or fragment"},
		{"short commit", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"abc123","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "40-character"},
		{"unknown field marker", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `","MARKER_INIT_ORG_FIELD":1}}`, "unknown field"},
		{"duplicate pointer field marker", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `","MARKER_INIT_DUP":1,"MARKER_INIT_DUP":2}}`, "duplicate JSON object key"},
		{"duplicate config root key", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"},"MARKER_INIT_ROOT_DUP":1,"MARKER_INIT_ROOT_DUP":2}`, "duplicate JSON object key"},
		{"duplicate case-variant config root key", `{"orgRules":{"source":"https://github.com/acme/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"},"ORGRULES":{"MARKER_INIT_CASE_DUP":1}}`, "duplicate JSON object key"},
		{"duplicate case-variant pointer field", `{"orgRules":{"source":"https://github.com/acme/rules.git","Source":"https://github.com/acme/other.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "duplicate JSON object key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTempRepo(t)
			exe := setupTestExe(t)
			writeSetupFile(t, repo.Root, repoConfigFile, tc.body)
			before, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
			_, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
			if err == nil {
				t.Fatalf("malformed orgRules did not fail init")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("init error = %q, want %q", err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), "user:pass") || strings.Contains(err.Error(), "MARKER_") {
				t.Errorf("init error echoed credentials/untrusted marker: %q", err.Error())
			}
			after, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
			if string(after) != string(before) {
				t.Errorf("config changed despite malformed orgRules")
			}
			hooksDir, _ := repo.HooksDir()
			for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
				if _, statErr := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(statErr) {
					t.Errorf("hook %s installed despite malformed orgRules", hook)
				}
			}
		})
	}
}

func TestInitFetchesAndPinsOrgRulesIntoCache(t *testing.T) {
	fixtureContent := setupValidRules("org")
	source, rel, commit, sha := newRulesFixtureRepo(t, fixtureContent)
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(source, rel, commit, sha))

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("Init org success: %v", err)
	}
	if !res.OrgRulesConfigured || !res.OrgRulesInForce {
		t.Errorf("org rules result = configured %v inForce %v, want both true (warnings %v)", res.OrgRulesConfigured, res.OrgRulesInForce, res.Warnings)
	}
	if hasWarningContaining(res.Warnings, "ORG REDACTION RULES") || hasWarningContaining(res.Warnings, "REPO REDACTION RULES") {
		t.Errorf("org success warnings = %v, want no redaction-layer warnings", res.Warnings)
	}
	if !strings.Contains(strings.Join(res.Actions, "\n"), "fetch org redaction rules") {
		t.Errorf("actions missing org fetch: %v", res.Actions)
	}
	common := repo.CommonGitDir()
	rulesPath, metaPath := rulelayers.CachePaths(common)
	if !strings.Contains(filepath.ToSlash(rulesPath), "/promptreceipts/"+rulelayers.OrgRulesCacheRulesName) {
		t.Errorf("cache rules path = %s, want under git-common-dir promptreceipts/", rulesPath)
	}
	gotBytes, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("cache rules not written: %v", err)
	}
	if string(gotBytes) != fixtureContent {
		t.Errorf("cached rules bytes = %q, want %q", gotBytes, fixtureContent)
	}
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("cache meta not written: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("meta JSON invalid: %v\n%s", err, metaRaw)
	}
	for k, want := range map[string]string{"source": source, "path": rel, "commit": commit, "sha256": sha} {
		if meta[k] != want {
			t.Errorf("meta[%s] = %v, want %q", k, meta[k], want)
		}
	}
	// Cache is under the repository git dir, not a worktree file tracked by git.
	relFromRoot, relErr := filepath.Rel(repo.Root, rulesPath)
	if relErr != nil || !(strings.HasPrefix(filepath.ToSlash(relFromRoot), ".git/")) {
		t.Errorf("cache path = %s (rel %s), want under repo .git dir, not a worktree file", rulesPath, relFromRoot)
	}
	// Config update preserved the orgRules include field.
	cfgRaw, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, cfgRaw)
	}
	if string(cfg["reviewSkill"]) != "true" {
		t.Errorf("reviewSkill = %s, want true", cfg["reviewSkill"])
	}
	if _, ok := cfg["orgRules"]; !ok {
		t.Errorf("orgRules field lost from config: %s", cfgRaw)
	}

	// Idempotent rerun: cache valid, no fetch action, no warnings.
	again, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("rerun Init: %v", err)
	}
	if !again.OrgRulesInForce {
		t.Errorf("rerun org rules not in force: %+v", again)
	}
	if len(again.Actions) != 0 {
		t.Errorf("idempotent rerun actions = %v, want none", again.Actions)
	}
	if hasWarningContaining(again.Warnings, "ORG REDACTION RULES") || hasWarningContaining(again.Warnings, "REPO REDACTION RULES") {
		t.Errorf("idempotent rerun warnings = %v, want no redaction-layer warnings", again.Warnings)
	}
}

func TestInitOrgRulesFailuresWarnLoudlyAndLeaveNoCache(t *testing.T) {
	validFixtureContent := setupValidRules("org")
	source, rel, commit, sha := newRulesFixtureRepo(t, validFixtureContent)

	t.Run("bad source download failure", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		badSource := filepath.ToSlash(filepath.Join(t.TempDir(), "missing-org-rules.git"))
		writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(badSource, rel, commit, sha))
		// Pre-existing stale cache must be removed on failure.
		oldPointer := rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgCache(repo.CommonGitDir(), oldPointer, []byte(validFixtureContent)); err != nil {
			t.Fatal(err)
		}
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init with unreachable org source must stay warn-only: %v", err)
		}
		if res.OrgRulesConfigured && res.OrgRulesInForce {
			t.Errorf("org rules reported in force despite failed fetch")
		}
		joined := strings.Join(res.Warnings, "\n")
		for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", badSource, rel, commit, "download failed"} {
			if !strings.Contains(joined, want) {
				t.Errorf("warning missing %q: %v", want, res.Warnings)
			}
		}
		rulesPath, metaPath := rulelayers.CachePaths(repo.CommonGitDir())
		if _, statErr := os.Stat(rulesPath); !os.IsNotExist(statErr) {
			t.Errorf("cache rules left after failed fetch (err=%v)", statErr)
		}
		if _, statErr := os.Stat(metaPath); !os.IsNotExist(statErr) {
			t.Errorf("cache meta left after failed fetch (err=%v)", statErr)
		}
		// Other init work still applied (warn-only, never blocks setup).
		if _, statErr := os.Stat(filepath.Join(repo.Root, repoConfigFile)); statErr != nil {
			t.Errorf("config not written on org failure: %v", statErr)
		}
		hooksDir, _ := repo.HooksDir()
		if _, statErr := os.Stat(filepath.Join(hooksDir, "post-commit")); statErr != nil {
			t.Errorf("hooks not installed on org failure: %v", statErr)
		}
	})

	t.Run("missing pinned commit", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(source, rel, strings.Repeat("0", 40), sha))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(strings.Join(res.Warnings, "\n"), "pinned commit is not available") {
			t.Errorf("missing commit warning = %v", res.Warnings)
		}
		if _, _, reason := rulelayers.CheckOrgCache(rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: strings.Repeat("0", 40), SHA256: sha}, repo.CommonGitDir()); reason != rulelayers.OrgCacheReasonMissing {
			t.Errorf("cache reason after missing commit = %q", reason)
		}
	})

	t.Run("sha256 mismatch", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		wrongSHA := "sha256:" + strings.Repeat("0", 64)
		writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(source, rel, commit, wrongSHA))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(strings.Join(res.Warnings, "\n"), "content digest does not match") {
			t.Errorf("digest mismatch warning = %v", res.Warnings)
		}
		rulesPath, _ := rulelayers.CachePaths(repo.CommonGitDir())
		if _, statErr := os.Stat(rulesPath); !os.IsNotExist(statErr) {
			t.Errorf("cache rules written despite digest mismatch")
		}
	})

	t.Run("invalid org rules content", func(t *testing.T) {
		invalidContent := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"broad","pattern":"SYNTHETIC_ORG_BAD_PATTERN_[","type":"token"}]}`
		badSource, badRel, badCommit, badSHA := newRulesFixtureRepo(t, invalidContent)
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(badSource, badRel, badCommit, badSHA))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		joined := strings.Join(res.Warnings, "\n")
		if !strings.Contains(joined, "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(joined, "rules file failed validation") {
			t.Errorf("invalid org rules warning = %v", res.Warnings)
		}
		if strings.Contains(joined, "SYNTHETIC_ORG_BAD_PATTERN_") {
			t.Errorf("warning leaked org rule pattern: %v", res.Warnings)
		}
		rulesPath, metaPath := rulelayers.CachePaths(repo.CommonGitDir())
		if _, statErr := os.Stat(rulesPath); !os.IsNotExist(statErr) {
			t.Errorf("cache rules written despite invalid content")
		}
		if _, statErr := os.Stat(metaPath); !os.IsNotExist(statErr) {
			t.Errorf("cache meta written despite invalid content")
		}
	})
}

func TestInitOrgRulesMatchNothingAdvisoryWarning(t *testing.T) {
	neverPattern := "NEVERORG_[0-9]{8}"
	content := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"org-never","pattern":"` + neverPattern + `","type":"secret"}]}`
	source, rel, commit, sha := newRulesFixtureRepo(t, content)
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(source, rel, commit, sha))
	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("Init org match-nothing: %v", err)
	}
	if !res.OrgRulesInForce {
		t.Errorf("org match-nothing valid rules not in force: %+v", res)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "ORG REDACTION RULES ADVISORY") || !strings.Contains(joined, "org-never") {
		t.Errorf("org match-nothing advisory warning missing: %v", res.Warnings)
	}
	if strings.Contains(joined, neverPattern) {
		t.Errorf("org advisory warning leaked rule pattern: %v", res.Warnings)
	}
}

func TestInitOrgRulesDryRunPlansWithoutFetchingOrWriting(t *testing.T) {
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	// Dry-run must not fetch: point at a source that would fail if fetched.
	badSource := filepath.ToSlash(filepath.Join(t.TempDir(), "no-such-org-rules.git"))
	commit := strings.Repeat("a", 40)
	sha := "sha256:" + strings.Repeat("b", 64)
	writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(badSource, "rules.json", commit, sha))

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", DryRun: true, VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("dry-run Init: %v", err)
	}
	if hasWarningContaining(res.Warnings, "ORG REDACTION RULES") {
		t.Errorf("dry-run fetch failure warning = %v, want none (fetch not attempted)", res.Warnings)
	}
	if !res.OrgRulesConfigured || res.OrgRulesInForce {
		t.Errorf("dry-run org fields = configured %v inForce %v, want configured true in force false", res.OrgRulesConfigured, res.OrgRulesInForce)
	}
	if !strings.Contains(strings.Join(res.Actions, "\n"), "fetch org redaction rules") {
		t.Errorf("dry-run actions missing org fetch plan: %v", res.Actions)
	}
	rulesPath, metaPath := rulelayers.CachePaths(repo.CommonGitDir())
	for _, path := range []string{rulesPath, metaPath} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Errorf("dry-run wrote cache file %s (err=%v)", path, statErr)
		}
	}
	if _, statErr := os.Stat(filepath.Join(repo.Root, repoConfigFile)); statErr != nil {
		t.Errorf("dry-run removed/modified config: %v", statErr)
	}

	// Dry-run still validates committed repo rules strictly.
	badRepo := newTempRepo(t)
	writeSetupFile(t, badRepo.Root, rulelayers.RepoRulesFile, `{"schemaVersion":"`+redaction.RulesSchemaVersion+`","rules":[{"id":"broad","pattern":".+","type":"token"}]}`)
	if _, err := Init(badRepo, Options{Executable: exe, Version: "v0.1.0", DryRun: true, VisibilityDetector: staticVisibility(VisibilityPrivate)}); err == nil {
		t.Errorf("dry-run accepted invalid repo rules")
	}
}

func TestInitOrgRulesCacheSharedAcrossLinkedWorktree(t *testing.T) {
	t.Setenv(rulelayers.EnvRulesFile, "")
	fixtureContent := setupValidRules("org")
	source, rel, commit, sha := newRulesFixtureRepo(t, fixtureContent)

	repo := newTempRepo(t)
	exe := setupTestExe(t)
	setupGitRun(t, repo.Root, "config", "user.name", "Test User")
	setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
	setupGitRun(t, repo.Root, "config", "commit.gpgsign", "false")
	writeSetupFile(t, repo.Root, repoConfigFile, orgConfigJSON(source, rel, commit, sha))
	setupGitRun(t, repo.Root, "add", "-A")
	setupGitRun(t, repo.Root, "commit", "-q", "-m", "synthetic rules config")

	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	setupGitRun(t, repo.Root, "worktree", "add", "-q", "-b", "wt-branch", wtDir)
	wtRepo, err := gitutil.Discover(wtDir)
	if err != nil {
		t.Fatalf("Discover linked worktree: %v", err)
	}
	if filepath.Clean(wtRepo.CommonGitDir()) != filepath.Clean(repo.CommonGitDir()) {
		t.Fatalf("worktree common git dir = %s, want main %s", wtRepo.CommonGitDir(), repo.CommonGitDir())
	}

	res, err := Init(wtRepo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("Init in linked worktree: %v", err)
	}
	if !res.OrgRulesInForce {
		t.Errorf("worktree org rules not in force: %+v", res)
	}
	mainRulesPath, mainMetaPath := rulelayers.CachePaths(repo.CommonGitDir())
	if _, err := os.Stat(mainRulesPath); err != nil {
		t.Errorf("cache rules not written under shared common git dir: %v", err)
	}
	if _, err := os.Stat(mainMetaPath); err != nil {
		t.Errorf("cache meta not written under shared common git dir: %v", err)
	}
	wtCandidate, _ := rulelayers.CachePaths(wtRepo.GitDir)
	if _, err := os.Stat(wtCandidate); !os.IsNotExist(err) {
		t.Errorf("cache unexpectedly written under per-worktree git dir %s (err=%v)", wtCandidate, err)
	}

	// Runtime loader in the linked worktree uses the shared cache.
	loaded := rulelayers.LoadForRepo(wtRepo)
	if len(loaded.RuleSets) != 1 || len(loaded.Warnings) != 0 {
		t.Fatalf("worktree runtime layers = sets %d warnings %v", len(loaded.RuleSets), loaded.Warnings)
	}
	redacted, err := redaction.RedactWithRules("ACME_FAKEFAKEFAKEFAKEFAKE", loaded.RuleSets...)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(redacted.Text, "ACME_FAKEFAKEFAKEFAKEFAKE") || !strings.Contains(redacted.Text, redaction.Placeholder(redaction.TypeToken)) {
		t.Errorf("worktree runtime org rule not applied: %q", redacted.Text)
	}
}
