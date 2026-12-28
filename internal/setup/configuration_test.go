package setup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/config"
	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
	"github.com/Spoonsk/promptreceipts/internal/skill"
)

func setupPolicySHA(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newPolicyFixtureRepo(t *testing.T, policyContent string) (source, rel, commit, sha string) {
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
	rel = "policy/policy.json"
	writeSetupFile(t, dir, rel, policyContent)
	setupGitRun(t, dir, "add", "-A")
	setupGitRun(t, dir, "commit", "-q", "-m", "synthetic org policy fixture")
	return filepath.ToSlash(dir), rel, setupGitRun(t, dir, "rev-parse", "HEAD"), setupPolicySHA([]byte(policyContent))
}

func policyPointerJSON(source, rel, commit, sha string) string {
	return `{"source":"` + source + `","path":"` + rel + `","commit":"` + commit + `","sha256":"` + sha + `"}`
}

func orgPolicyConfigJSON(source, rel, commit, sha string) string {
	return `{"orgPolicy":` + policyPointerJSON(source, rel, commit, sha) + `}`
}

func orgPolicyConfigWithSettings(source, rel, commit, sha, settings string) string {
	return `{"settings":` + settings + `,"orgPolicy":` + policyPointerJSON(source, rel, commit, sha) + `}`
}

func TestInitFetchesAndPinsOrgPolicyIntoCache(t *testing.T) {
	policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`
	source, rel, commit, sha := newPolicyFixtureRepo(t, policyContent)
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(source, rel, commit, sha))

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("Init org policy success: %v", err)
	}
	if !res.OrgPolicyConfigured || !res.OrgPolicyInForce {
		t.Errorf("org policy result = configured %v inForce %v, want both true (warnings %v)", res.OrgPolicyConfigured, res.OrgPolicyInForce, res.Warnings)
	}
	if hasWarningContaining(res.Warnings, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("successful org policy fetch warned: %v", res.Warnings)
	}
	if !strings.Contains(strings.Join(res.Actions, "\n"), "fetch org policy") {
		t.Errorf("actions missing org policy fetch: %v", res.Actions)
	}
	common := repo.CommonGitDir()
	policyPath, metaPath := rulelayers.PolicyCachePaths(common)
	if !strings.Contains(filepath.ToSlash(policyPath), "/promptreceipts/"+rulelayers.OrgPolicyCachePolicyName) {
		t.Errorf("policy cache path = %s, want under git-common-dir promptreceipts/", policyPath)
	}
	got, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("policy cache not written: %v", err)
	}
	if string(got) != policyContent {
		t.Errorf("cached policy bytes = %q, want %q", got, policyContent)
	}
	metaRaw, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("policy meta not written: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("policy meta JSON invalid: %v\n%s", err, metaRaw)
	}
	for k, want := range map[string]string{"source": source, "path": rel, "commit": commit, "sha256": sha} {
		if meta[k] != want {
			t.Errorf("policy meta[%s] = %v, want %q", k, meta[k], want)
		}
	}
	cfgRaw, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, cfgRaw)
	}
	if _, ok := cfg["orgPolicy"]; !ok {
		t.Errorf("orgPolicy field lost from config: %s", cfgRaw)
	}
	if string(cfg["reviewSkill"]) != "true" {
		t.Errorf("reviewSkill = %s, want true", cfg["reviewSkill"])
	}

	// Idempotent rerun: valid cache, no fetch action, no warning.
	again, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("rerun Init: %v", err)
	}
	if !again.OrgPolicyInForce {
		t.Errorf("rerun org policy not in force: %+v", again)
	}
	if len(again.Actions) != 0 {
		t.Errorf("idempotent rerun actions = %v, want none", again.Actions)
	}
	if hasWarningContaining(again.Warnings, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("rerun warnings = %v, want no policy warning", again.Warnings)
	}
}

func TestInitOrgPolicyBooleanLockControlsReviewSkillAndFlags(t *testing.T) {
	policyContent := `{"settings":{"reviewSkill":{"forced":false}}}`
	source, rel, commit, sha := newPolicyFixtureRepo(t, policyContent)
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(source, rel, commit, sha))

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("Init with forced reviewSkill=false: %v", err)
	}
	if res.ReviewSkillEnabled {
		t.Errorf("res.ReviewSkillEnabled = true, want effective false forced by org policy")
	}
	for _, h := range skill.Harnesses {
		if _, statErr := os.Stat(filepath.Join(repo.Root, filepath.FromSlash(h.RelativePath))); !os.IsNotExist(statErr) {
			t.Errorf("review skill %s installed despite org policy forced false (err=%v)", h.RelativePath, statErr)
		}
	}
	cfgRaw, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	var cfg map[string]any
	if err := json.Unmarshal(cfgRaw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["reviewSkill"] != false {
		t.Errorf("committed reviewSkill = %v, want false (policy-constrained repo value)", cfg["reviewSkill"])
	}
	// Explicit flag outside policy fails loud naming reviewSkill.
	_, err = Init(repo, Options{Executable: exe, Version: "v0.1.0", ReviewSkill: true, VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err == nil {
		t.Fatalf("--review-skill outside forced false policy succeeded")
	}
	for _, want := range []string{"reviewSkill", "org policy", "forced to false"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("flag policy error = %q, want %q", err.Error(), want)
		}
	}
}

func TestInitOrgPolicyOutOfPolicyOverrideFailsLoudBeforeChanges(t *testing.T) {
	policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`
	source, rel, commit, sha := newPolicyFixtureRepo(t, policyContent)
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigWithSettings(source, rel, commit, sha, `{"attachStaleWindowDays":3}`))
	before, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))

	_, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err == nil {
		t.Fatalf("out-of-policy repo override did not fail init")
	}
	for _, want := range []string{"attachStaleWindowDays", "below the org policy minimum 7", "refused, never clamped"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("init error = %q, want %q", err.Error(), want)
		}
	}
	after, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	if string(after) != string(before) {
		t.Errorf("config changed despite out-of-policy override")
	}
	hooksDir, _ := repo.HooksDir()
	for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
		if _, statErr := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(statErr) {
			t.Errorf("hook %s installed despite out-of-policy override", hook)
		}
	}
	for _, h := range skill.Harnesses {
		if _, statErr := os.Stat(filepath.Join(repo.Root, filepath.FromSlash(h.RelativePath))); !os.IsNotExist(statErr) {
			t.Errorf("skill %s installed despite out-of-policy override", h.RelativePath)
		}
	}
	policyPath, metaPath := rulelayers.PolicyCachePaths(repo.CommonGitDir())
	for _, p := range []string{policyPath, metaPath} {
		if _, statErr := os.Stat(p); !os.IsNotExist(statErr) {
			t.Errorf("policy cache %s left after failed init (err=%v)", p, statErr)
		}
	}
}

func TestInitOrgPolicyFailuresWarnLoudlyAndLeaveNoCache(t *testing.T) {
	validContent := `{"settings":{"hookTimeoutSeconds":{"min":1,"max":10}}}`
	source, rel, commit, sha := newPolicyFixtureRepo(t, validContent)

	t.Run("bad source download failure removes stale cache", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		badSource := filepath.ToSlash(filepath.Join(t.TempDir(), "missing-org-policy.git"))
		writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(badSource, rel, commit, sha))
		oldPointer := rulelayers.OrgPolicyPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgPolicyCache(repo.CommonGitDir(), oldPointer, []byte(validContent)); err != nil {
			t.Fatal(err)
		}
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init with unreachable org policy source must stay warn-only: %v", err)
		}
		if res.OrgPolicyConfigured && res.OrgPolicyInForce {
			t.Errorf("org policy reported in force despite failed fetch")
		}
		joined := strings.Join(res.Warnings, "\n")
		for _, want := range []string{"ORG POLICY IS NOT IN FORCE", badSource, rel, commit, "download failed"} {
			if !strings.Contains(joined, want) {
				t.Errorf("warning missing %q: %v", want, res.Warnings)
			}
		}
		policyPath, metaPath := rulelayers.PolicyCachePaths(repo.CommonGitDir())
		for _, p := range []string{policyPath, metaPath} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("stale policy cache file left after failed fetch: %s (err=%v)", p, err)
			}
		}
		// Other init work still applied (warn-only).
		if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); err != nil {
			t.Errorf("config not written on policy failure: %v", err)
		}
		hooksDir, _ := repo.HooksDir()
		if _, err := os.Stat(filepath.Join(hooksDir, "post-commit")); err != nil {
			t.Errorf("hooks not installed on policy failure: %v", err)
		}
	})

	t.Run("missing pinned commit", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(source, rel, strings.Repeat("0", 40), sha))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		joined := strings.Join(res.Warnings, "\n")
		if !strings.Contains(joined, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(joined, "pinned commit is not available") {
			t.Errorf("missing commit warning = %v", res.Warnings)
		}
	})

	t.Run("sha256 mismatch", func(t *testing.T) {
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(source, rel, commit, "sha256:"+strings.Repeat("0", 64)))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		if !strings.Contains(strings.Join(res.Warnings, "\n"), "ORG POLICY IS NOT IN FORCE") || !strings.Contains(strings.Join(res.Warnings, "\n"), "content digest does not match") {
			t.Errorf("digest mismatch warning = %v", res.Warnings)
		}
		policyPath, _ := rulelayers.PolicyCachePaths(repo.CommonGitDir())
		if _, err := os.Stat(policyPath); !os.IsNotExist(err) {
			t.Errorf("policy cache written despite digest mismatch")
		}
	})

	t.Run("invalid policy content does not echo values", func(t *testing.T) {
		invalidContent := `{"settings":{"reviewSkill":{"forced":"MARKER_POLICY_SECRET_VALUE"}}}`
		badSource, badRel, badCommit, badSHA := newPolicyFixtureRepo(t, invalidContent)
		repo := newTempRepo(t)
		exe := setupTestExe(t)
		writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(badSource, badRel, badCommit, badSHA))
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("Init warn-only: %v", err)
		}
		joined := strings.Join(res.Warnings, "\n")
		if !strings.Contains(joined, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(joined, "policy file failed validation") {
			t.Errorf("invalid policy warning = %v", res.Warnings)
		}
		if strings.Contains(joined, "MARKER_POLICY_SECRET_VALUE") {
			t.Errorf("invalid policy warning echoed untrusted value: %v", res.Warnings)
		}
		policyPath, metaPath := rulelayers.PolicyCachePaths(repo.CommonGitDir())
		for _, p := range []string{policyPath, metaPath} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("cache written despite invalid policy content: %s", p)
			}
		}
	})

	t.Run("cache write failure is fixed value-free reason", func(t *testing.T) {
		workDir := t.TempDir()
		gitDir := filepath.Join(t.TempDir(), "MARKER_POLICY_GITDIR_PATH")
		setupGitRun(t, filepath.Dir(gitDir), "init", "-q", "--separate-git-dir", gitDir, workDir)
		repo, err := gitutil.Discover(workDir)
		if err != nil {
			t.Fatal(err)
		}
		exe := setupTestExe(t)
		writeSetupFile(t, workDir, repoConfigFile, orgPolicyConfigJSON(source, rel, commit, sha))
		if err := os.WriteFile(filepath.Join(gitDir, "promptreceipts"), []byte("blocker"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
		if err != nil {
			t.Fatalf("cache write failure must stay warn-only: %v", err)
		}
		joined := strings.Join(res.Warnings, "\n")
		for _, want := range []string{"ORG POLICY IS NOT IN FORCE", "could not write org policy cache", "filesystem error"} {
			if !strings.Contains(joined, want) {
				t.Errorf("cache write failure warning missing %q: %v", want, res.Warnings)
			}
		}
		if strings.Contains(joined, "MARKER_POLICY_GITDIR_PATH") {
			t.Errorf("cache write failure warning leaked raw path: %v", res.Warnings)
		}
	})
}

func TestInitOrgPolicyDryRunPlansWithoutFetchingOrWriting(t *testing.T) {
	repo := newTempRepo(t)
	exe := setupTestExe(t)
	badSource := filepath.ToSlash(filepath.Join(t.TempDir(), "no-such-org-policy.git"))
	commit := strings.Repeat("a", 40)
	sha := "sha256:" + strings.Repeat("b", 64)
	writeSetupFile(t, repo.Root, repoConfigFile, orgPolicyConfigJSON(badSource, "policy.json", commit, sha))

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", DryRun: true, VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("dry-run Init: %v", err)
	}
	if hasWarningContaining(res.Warnings, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("dry-run policy warning = %v, want none (fetch not attempted)", res.Warnings)
	}
	if !res.OrgPolicyConfigured || res.OrgPolicyInForce {
		t.Errorf("dry-run org policy fields = configured %v inForce %v, want true/false", res.OrgPolicyConfigured, res.OrgPolicyInForce)
	}
	if !strings.Contains(strings.Join(res.Actions, "\n"), "fetch org policy") {
		t.Errorf("dry-run actions missing org policy fetch plan: %v", res.Actions)
	}
	policyPath, metaPath := rulelayers.PolicyCachePaths(repo.CommonGitDir())
	for _, p := range []string{policyPath, metaPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("dry-run wrote policy cache file %s (err=%v)", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); err != nil {
		t.Errorf("dry-run removed/modified config: %v", err)
	}
}

func TestInitMalformedOrgPolicyPointerFailsBeforeChanges(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"non-object", `{"orgPolicy":[]}`, "orgPolicy"},
		{"missing field", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `"}}`, "sha256"},
		{"credential URL", `{"orgPolicy":{"source":"https://user:pass@github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "must not embed credentials"},
		{"query credential source", `{"orgPolicy":{"source":"https://github.com/acme/policy.git?token=MARKER_POLICY_QUERY","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "query string or fragment"},
		{"short commit", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"abc123","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "40-character"},
		{"unknown field marker", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `","MARKER_POLICY_POINTER_FIELD":1}}`, "unknown field"},
		{"duplicate pointer field marker", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `","MARKER_POLICY_DUP":1,"MARKER_POLICY_DUP":2}}`, "duplicate JSON object key"},
		{"duplicate config root key", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"},"MARKER_POLICY_ROOT_DUP":1,"MARKER_POLICY_ROOT_DUP":2}`, "duplicate JSON object key"},
		{"duplicate case-variant pointer field", `{"orgPolicy":{"source":"https://github.com/acme/policy.git","Source":"https://github.com/acme/other.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("a", 64) + `"}}`, "duplicate JSON object key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTempRepo(t)
			exe := setupTestExe(t)
			writeSetupFile(t, repo.Root, repoConfigFile, tc.body)
			before, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
			_, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
			if err == nil {
				t.Fatalf("malformed orgPolicy did not fail init")
			}
			if !strings.Contains(err.Error(), tc.want) || (tc.want != "duplicate JSON object key" && !strings.Contains(err.Error(), "orgPolicy")) {
				t.Errorf("init error = %q, want orgPolicy + %q", err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), "user:pass") || strings.Contains(err.Error(), "MARKER_") {
				t.Errorf("init error echoed credentials/untrusted marker: %q", err.Error())
			}
			after, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
			if string(after) != string(before) {
				t.Errorf("config changed despite malformed orgPolicy")
			}
			hooksDir, _ := repo.HooksDir()
			for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
				if _, statErr := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(statErr) {
					t.Errorf("hook %s installed despite malformed orgPolicy", hook)
				}
			}
		})
	}
}

func TestInitVisibilityTimeoutUsesConfiguredSetting(t *testing.T) {
	checkDeadline := func(t *testing.T, repo gitutil.Repo, wantSeconds float64) {
		t.Helper()
		var got time.Duration
		res, err := Init(repo, Options{
			Executable: setupTestExe(t), Version: "v0.1.0",
			VisibilityDetector: func(ctx context.Context, _ RemoteIdentity) Visibility {
				if deadline, ok := ctx.Deadline(); ok {
					got = time.Until(deadline)
				}
				return VisibilityPrivate
			},
		})
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if res.Visibility != VisibilityPrivate {
			t.Errorf("visibility = %q, want private", res.Visibility)
		}
		if got < time.Duration((wantSeconds-1.5)*float64(time.Second)) || got > time.Duration((wantSeconds+1.5)*float64(time.Second)) {
			t.Errorf("visibility deadline remaining = %s, want about %.0fs", got, wantSeconds)
		}
	}

	t.Run("repo config", func(t *testing.T) {
		repo := newTempRepo(t)
		writeSetupFile(t, repo.Root, repoConfigFile, `{"settings":{"visibilityCheckTimeoutSeconds":12}}`)
		checkDeadline(t, repo, 12)
	})
	t.Run("machine config", func(t *testing.T) {
		repo := newTempRepo(t)
		machinePath, err := config.MachineConfigPath()
		if err != nil {
			t.Fatalf("MachineConfigPath: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(machinePath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(machinePath, []byte(`{"settings":{"visibilityCheckTimeoutSeconds":9}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		checkDeadline(t, repo, 9)
	})
}
