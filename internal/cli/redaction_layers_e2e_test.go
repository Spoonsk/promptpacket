package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
)

func cliShaPin(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func cliOrgFixture(t *testing.T, env []string, rulesContent string) (source, rel, commit, sha string) {
	t.Helper()
	fixture := newTestRepo(t, env)
	rel = "org/rules.json"
	fixture.writeFile(rel, rulesContent)
	fixture.git("add", "-A")
	fixture.git("commit", "-q", "-m", "synthetic org rules fixture")
	commit = strings.TrimSpace(fixture.git("rev-parse", "HEAD"))
	return filepath.ToSlash(fixture.dir), rel, commit, cliShaPin([]byte(rulesContent))
}

func cliOrgConfig(source, rel, commit, sha string) string {
	return `{"orgRules":{"source":"` + source + `","path":"` + rel + `","commit":"` + commit + `","sha256":"` + sha + `"}}`
}

func (r *testRepo) commitWithEnv(extra []string, msg string, files map[string]string) (string, cmdResult) {
	r.t.Helper()
	for rel, content := range files {
		r.writeFile(rel, content)
	}
	add := runCmdE2E(r.t, "git", r.dir, r.env, nil, "add", "-A")
	if add.code != 0 {
		r.t.Fatalf("git add failed (code %d): %s", add.code, add.stderr)
	}
	res := runCmdE2E(r.t, "git", r.dir, withEnv(r.env, extra...), nil, "commit", "-m", msg)
	sha := ""
	if res.code == 0 {
		sha = strings.TrimSpace(r.git("rev-parse", "HEAD"))
	}
	return sha, res
}

func storedNoteEntries(t *testing.T, r *testRepo, commit string) []logschema.Entry {
	t.Helper()
	body, ok := r.note(commit)
	if !ok {
		t.Fatalf("no promptreceipts note attached to %s", commit)
	}
	entries, err := logschema.ParseStream([]byte(body))
	if err != nil {
		t.Fatalf("note body is not a valid container: %v\n%s", err, body)
	}
	return entries
}

func TestE2EInitRepoRulesValidationStatusAndExitCode(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	writeE2EFile(t, r.dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"broad","pattern":".+","type":"token"}]}`)
	res := r.cliInit()
	if res.code != 1 || res.stdout != "" {
		t.Fatalf("init invalid repo rules = code %d stdout %q stderr %q, want exit 1 with empty stdout", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "committed .promptreceipts-rules.json is invalid") || !strings.Contains(res.stderr, "match-everything") {
		t.Errorf("invalid repo rules stderr missing diagnostic: %q", res.stderr)
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".promptreceipts.json")); !os.IsNotExist(err) {
		t.Errorf("config written despite invalid repo rules (err=%v)", err)
	}

	// Valid repo rules: init reports status and does not warn.
	r2 := newTestRepo(t, env)
	writeE2EFile(t, r2.dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	res2 := r2.initWired()
	if !strings.Contains(res2.stdout, "Redaction rules: committed .promptreceipts-rules.json valid (1 rule(s))") {
		t.Errorf("init status missing repo rules line:\n%s", res2.stdout)
	}
	if !strings.Contains(res2.stdout, "Org rules: not configured") {
		t.Errorf("init status missing org not-configured line:\n%s", res2.stdout)
	}
	if strings.Contains(res2.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("valid repo rules warned: %q", res2.stderr)
	}
}

func TestE2ERepoRulesLayerAppliedInHookCommitAndIdempotent(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	writeE2EFile(t, r.dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	r.initWired()
	prompt := "Use ACME_FAKEFAKEFAKEFAKEFAKE and sk-CORPUSfakekey000000000000000000000000 for the call"
	r.writePending(e2eEntry("e1", "opencode", "ses_rules", 1, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha, commitRes := r.commitRes("feat: repo rule layer", map[string]string{"app.txt": "one\n"})
	if commitRes.code != 0 {
		t.Fatalf("commit failed: %s\n%s", commitRes.stdout, commitRes.stderr)
	}
	if strings.Contains(commitRes.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("valid repo rules warned during commit: %q", commitRes.stderr)
	}
	entries := storedNoteEntries(t, r, sha)
	if len(entries) != 1 {
		t.Fatalf("note entries = %d, want 1", len(entries))
	}
	stored := entries[0].Prompt
	if strings.Contains(stored, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(stored, "sk-CORPUSfakekey") {
		t.Errorf("note stored raw synthetic values: %q", stored)
	}
	if !strings.Contains(stored, "[REDACTED:token]") || !strings.Contains(stored, "[REDACTED:api-key]") {
		t.Errorf("note missing repo-rule token or built-in api-key placeholder: %q", stored)
	}

	// Repeat with the same raw prompt in a new entry: deterministic, idempotent.
	r.writePending(e2eEntry("e2", "opencode", "ses_rules", 2, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha2, commitRes2 := r.commitRes("feat: repo rule layer repeat", map[string]string{"app.txt": "two\n"})
	if commitRes2.code != 0 {
		t.Fatalf("second commit failed: %s\n%s", commitRes2.stdout, commitRes2.stderr)
	}
	entries2 := storedNoteEntries(t, r, sha2)
	if len(entries2) != 1 {
		t.Fatalf("second note entries = %d, want 1", len(entries2))
	}
	if entries2[0].Prompt != stored {
		t.Errorf("repeat commit not deterministic/idempotent:\nfirst:  %q\nsecond: %q", stored, entries2[0].Prompt)
	}
}

func TestE2EOrgRulesIncludeAppliedAtInitAndFailureWarnsInHook(t *testing.T) {
	env := newE2EEnv(t)
	fixtureContent := `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"org-acme-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
	source, rel, commit, sha := cliOrgFixture(t, env, fixtureContent)
	r := newTestRepo(t, env)
	r.writeFile(".promptreceipts.json", cliOrgConfig(source, rel, commit, sha))

	initRes := r.initWired()
	if initRes.code != 0 {
		t.Fatalf("init with orgRules failed: %s\n%s", initRes.stdout, initRes.stderr)
	}
	if !strings.Contains(initRes.stdout, "Org rules: in force") {
		t.Errorf("init status missing org in-force line:\n%s", initRes.stdout)
	}
	if initRes.stderr != "" && strings.Contains(initRes.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("successful org fetch warned: %q", initRes.stderr)
	}
	cachePath := filepath.Join(r.gitDir(), "promptreceipts", "org-rules.json")
	metaPath := filepath.Join(r.gitDir(), "promptreceipts", "org-rules.meta.json")
	cached, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("org cache not written: %v", err)
	}
	if string(cached) != fixtureContent {
		t.Errorf("org cache bytes = %q, want %q", cached, fixtureContent)
	}
	if _, err := os.Stat(metaPath); err != nil {
		t.Errorf("org cache meta not written: %v", err)
	}

	// Commit with org rule in force: org + built-in redaction applied.
	prompt := "Use ACME_FAKEFAKEFAKEFAKEFAKE and sk-CORPUSfakekey000000000000000000000000 for the call"
	r.writePending(e2eEntry("e1", "opencode", "ses_org", 1, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha1, commitRes := r.commitRes("feat: org rules applied", map[string]string{"app.txt": "one\n"})
	if commitRes.code != 0 {
		t.Fatalf("commit failed: %s\n%s", commitRes.stdout, commitRes.stderr)
	}
	if strings.Contains(commitRes.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("org not-in-force warned with valid cache: %q", commitRes.stderr)
	}
	entries := storedNoteEntries(t, r, sha1)
	if len(entries) != 1 || strings.Contains(entries[0].Prompt, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(entries[0].Prompt, "sk-CORPUSfakekey") {
		t.Errorf("org/builtin redaction failed in hook: %+v", entries)
	}
	if !strings.Contains(entries[0].Prompt, "[REDACTED:token]") || !strings.Contains(entries[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("org/builtin placeholders missing: %q", entries[0].Prompt)
	}

	// Missing cache: loud warning every hook run, built-ins still redacted.
	if err := os.Remove(cachePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(metaPath); err != nil {
		t.Fatal(err)
	}
	r.writePending(e2eEntry("e2", "opencode", "ses_org", 2, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha2, commitRes2 := r.commitRes("feat: missing org cache", map[string]string{"app.txt": "two\n"})
	if commitRes2.code != 0 {
		t.Fatalf("commit with missing org cache failed: %s\n%s", commitRes2.stdout, commitRes2.stderr)
	}
	if !strings.Contains(commitRes2.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("missing org cache did not warn loudly: %q", commitRes2.stderr)
	}
	entries2 := storedNoteEntries(t, r, sha2)
	if len(entries2) != 1 {
		t.Fatalf("missing-cache note entries = %d, want 1", len(entries2))
	}
	if strings.Contains(entries2[0].Prompt, "sk-CORPUSfakekey") || !strings.Contains(entries2[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("built-in redaction silently lost with missing org cache: %q", entries2[0].Prompt)
	}
	if strings.Contains(entries2[0].Prompt, "[REDACTED:token]") {
		t.Errorf("org rule applied despite missing cache: %q", entries2[0].Prompt)
	}

	// Stale pin (cache meta does not match committed pointer): refusal warning.
	oldPointer := rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
	if err := rulelayers.WriteOrgCache(r.gitDir(), oldPointer, []byte(fixtureContent)); err != nil {
		t.Fatalf("WriteOrgCache: %v", err)
	}
	staleCommit := strings.Repeat("d", 40)
	r.writeFile(".promptreceipts.json", cliOrgConfig(source, rel, staleCommit, sha))
	r.writePending(e2eEntry("e3", "opencode", "ses_org", 3, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha3, commitRes3 := r.commitRes("feat: stale org pin", map[string]string{"app.txt": "three\n"})
	if commitRes3.code != 0 {
		t.Fatalf("commit with stale org pin failed: %s\n%s", commitRes3.stdout, commitRes3.stderr)
	}
	staleErr := commitRes3.stderr
	if !strings.Contains(staleErr, "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(staleErr, "stale pin") {
		t.Errorf("stale org pin did not warn loudly: %q", staleErr)
	}
	for _, want := range []string{source, rel, staleCommit} {
		if !strings.Contains(staleErr, want) {
			t.Errorf("stale org warning missing %q: %q", want, staleErr)
		}
	}
	entries3 := storedNoteEntries(t, r, sha3)
	if len(entries3) != 1 || strings.Contains(entries3[0].Prompt, "sk-CORPUSfakekey") || !strings.Contains(entries3[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("built-in redaction lost with stale org pin: %+v", entries3)
	}
}

func TestE2EInitCacheWriteFailureIsValueFree(t *testing.T) {
	env := newE2EEnv(t)
	fixtureContent := `{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"org-acme-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
	source, rel, commit, sha := cliOrgFixture(t, env, fixtureContent)

	workDir := t.TempDir()
	markerGitName := "MARKER_OS_PATH_LEAK_GITDIR"
	markerGitDir := filepath.Join(t.TempDir(), markerGitName)
	initRepo := runCmdE2E(t, "git", filepath.Dir(markerGitDir), env, nil,
		"init", "-q", "--separate-git-dir", markerGitDir, workDir)
	if initRepo.code != 0 {
		t.Fatalf("git init --separate-git-dir failed (code %d): %s", initRepo.code, initRepo.stderr)
	}
	r := &testRepo{t: t, dir: workDir, env: env}
	r.writeFile(".promptreceipts.json", cliOrgConfig(source, rel, commit, sha))
	// Force cache-write failure: a regular file where the cache directory is expected.
	if err := os.WriteFile(filepath.Join(markerGitDir, "promptreceipts"), []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}

	res := r.cliInit()
	if res.code != 0 {
		t.Fatalf("init with cache-write failure must stay warn-only (exit 0), got code %d\nstdout:\n%s\nstderr:\n%s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") ||
		!strings.Contains(res.stderr, "could not write org rules cache") ||
		!strings.Contains(res.stderr, "filesystem error") {
		t.Errorf("cache write failure warning missing fixed reason category:\n%s", res.stderr)
	}
	if !strings.Contains(res.stdout, "Org rules: configured but NOT IN FORCE") {
		t.Errorf("init status missing not-in-force line:\n%s", res.stdout)
	}
	for _, output := range []string{res.stdout, res.stderr} {
		if strings.Contains(output, markerGitName) {
			t.Errorf("init output leaked raw OS/cache path marker %q:\nstdout:\n%s\nstderr:\n%s", markerGitName, res.stdout, res.stderr)
		}
	}
}

func TestE2ELocalEnvRulesOverrideAppliedAndInvalidWarnsInHook(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	writeE2EFile(t, r.dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`)
	r.initWired()
	prompt := "Use ACME_FAKEFAKEFAKEFAKEFAKE and local-probe-aaaa and sk-CORPUSfakekey000000000000000000000000"

	envRulesPath := writeE2EFile(t, t.TempDir(), "local-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"local-probe-rule","pattern":"local-probe-[a-z]+","type":"credential"}]}`)
	r.writePending(e2eEntry("e1", "opencode", "ses_env", 1, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha1, res1 := r.commitWithEnv([]string{"PROMPTRECEIPTS_RULES_FILE=" + envRulesPath}, "feat: local env rules", map[string]string{"app.txt": "one\n"})
	if res1.code != 0 {
		t.Fatalf("commit with env rules failed: %s\n%s", res1.stdout, res1.stderr)
	}
	if strings.Contains(res1.stderr, "LOCAL REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("valid env override warned: %q", res1.stderr)
	}
	entries1 := storedNoteEntries(t, r, sha1)
	if len(entries1) != 1 || strings.Contains(entries1[0].Prompt, "ACME_FAKEFAKEFAKEFAKEFAKE") || strings.Contains(entries1[0].Prompt, "local-probe-aaaa") || strings.Contains(entries1[0].Prompt, "sk-CORPUSfakekey") {
		t.Errorf("repo+env+builtin layering leaked synthetic value: %+v", entries1)
	}
	if !strings.Contains(entries1[0].Prompt, "[REDACTED:token]") || !strings.Contains(entries1[0].Prompt, "[REDACTED:credential]") || !strings.Contains(entries1[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("repo/env/builtin placeholders missing: %q", entries1[0].Prompt)
	}

	// Invalid/missing env override: loud warning, repo+builtin still apply.
	missingEnvPath := filepath.Join(t.TempDir(), "missing-local.json")
	r.writePending(e2eEntry("e2", "opencode", "ses_env", 2, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha2, res2 := r.commitWithEnv([]string{"PROMPTRECEIPTS_RULES_FILE=" + missingEnvPath}, "feat: missing env rules", map[string]string{"app.txt": "two\n"})
	if res2.code != 0 {
		t.Fatalf("commit with missing env rules failed: %s\n%s", res2.stdout, res2.stderr)
	}
	if !strings.Contains(res2.stderr, "LOCAL REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(res2.stderr, "PROMPTRECEIPTS_RULES_FILE") {
		t.Errorf("missing env override did not warn loudly: %q", res2.stderr)
	}
	entries2 := storedNoteEntries(t, r, sha2)
	if len(entries2) != 1 {
		t.Fatalf("missing-env note entries = %d, want 1", len(entries2))
	}
	if strings.Contains(entries2[0].Prompt, "sk-CORPUSfakekey") || strings.Contains(entries2[0].Prompt, "ACME_FAKEFAKEFAKEFAKEFAKE") {
		t.Errorf("built-in/repo redaction weakened by bad env override: %q", entries2[0].Prompt)
	}
	if !strings.Contains(entries2[0].Prompt, "[REDACTED:token]") || !strings.Contains(entries2[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("repo/builtin placeholders missing with bad env override: %q", entries2[0].Prompt)
	}
	if strings.Contains(entries2[0].Prompt, "[REDACTED:credential]") {
		t.Errorf("missing env override rule applied: %q", entries2[0].Prompt)
	}
}

func TestE2EInvalidRepoRulesWarnOnlyInHook(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.initWired()
	badPatternMarker := "SYNTHETIC_RUNTIME_REPO_PATTERN_["
	writeE2EFile(t, r.dir, ".promptreceipts-rules.json",
		`{"schemaVersion":"promptreceipts-rules/0.1","rules":[{"id":"bad-regex","pattern":"`+badPatternMarker+`","type":"token"}]}`)
	prompt := "Use sk-CORPUSfakekey000000000000000000000000 and ACME_FAKEFAKEFAKEFAKEFAKE"
	r.writePending(e2eEntry("e1", "opencode", "ses_badrepo", 1, prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha, commitRes := r.commitRes("feat: invalid repo rules warn only", map[string]string{"app.txt": "one\n"})
	if commitRes.code != 0 {
		t.Fatalf("commit with invalid repo rules blocked: %s\n%s", commitRes.stdout, commitRes.stderr)
	}
	if !strings.Contains(commitRes.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") {
		t.Errorf("invalid repo rules did not warn loudly in hook: %q", commitRes.stderr)
	}
	if strings.Contains(commitRes.stderr, badPatternMarker) {
		t.Errorf("hook warning leaked rule pattern: %q", commitRes.stderr)
	}
	entries := storedNoteEntries(t, r, sha)
	if len(entries) != 1 || strings.Contains(entries[0].Prompt, "sk-CORPUSfakekey") || !strings.Contains(entries[0].Prompt, "[REDACTED:api-key]") {
		t.Errorf("built-in redaction lost when repo rules invalid: %+v", entries)
	}
}

func TestRulesAndInitHelpMentionsRedactionLayers(t *testing.T) {
	for _, args := range [][]string{{"rules", "--help"}, {"rules", "-h"}, {"help", "rules"}, {"rules", "test", "--help"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Errorf("args %v: code=%d stderr=%q", args, code, stderr)
			continue
		}
		for _, want := range []string{
			"promptreceipts rules —",
			"rules test <rules-file> <samples-file> [--json]",
			"docs/redaction-rules.md",
			"Exit codes",
			"value-free",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v: help missing %q:\n%s", args, want, stdout)
			}
		}
	}
	_, usage, _ := run(t, "--help")
	if !strings.Contains(usage, "rules") {
		t.Errorf("usage output missing rules command:\n%s", usage)
	}
	code, stdout, stderr := run(t, "rules")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "promptreceipts rules —") {
		t.Errorf("rules alone = code %d stdout %q stderr %q, want help", code, stdout, stderr)
	}

	for _, args := range [][]string{{"init", "--help"}, {"help", "init"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("args %v: code=%d stderr=%q", args, code, stderr)
		}
		for _, want := range []string{
			".promptreceipts-rules.json",
			"orgRules",
			"ORG REDACTION RULES ARE NOT IN FORCE",
			"PROMPTRECEIPTS_RULES_FILE",
			"docs/redaction-rules.md",
			"promptreceipts/org-rules.json",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v: init help missing %q:\n%s", args, want, stdout)
			}
		}
	}
}

func TestRulesCommandUsageErrorsAdditional(t *testing.T) {
	code, stdout, stderr := run(t, "rules", "test", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "Usage:") {
		t.Errorf("rules test --help = (%d, %q, %q)", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "rules", "--nope")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("rules --nope = (%d, %q, %q), want exit 2 unknown flag", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "rules", "bogus")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown subcommand") {
		t.Errorf("rules bogus = (%d, %q, %q), want exit 2 unknown subcommand", code, stdout, stderr)
	}
	// Missing file errors are value-free exit 1.
	code, stdout, stderr = run(t, "rules", "test", filepath.Join(t.TempDir(), "missing-rules.json"), filepath.Join(t.TempDir(), "missing-samples.txt"))
	if code != 1 || stdout != "" || !strings.Contains(stderr, "rules file is invalid") {
		t.Errorf("rules test missing files = (%d, %q, %q), want exit 1 value-free error", code, stdout, stderr)
	}
}
