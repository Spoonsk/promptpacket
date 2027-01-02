package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/rulelayers"
	"github.com/Spoonsk/promptpacket/internal/skill"
)

func cliPolicyFixture(t *testing.T, env []string, policyContent string) (source, rel, commit, sha string) {
	t.Helper()
	fixture := newTestRepo(t, env)
	rel = "org/policy.json"
	fixture.writeFile(rel, policyContent)
	fixture.git("add", "-A")
	fixture.git("commit", "-q", "-m", "synthetic org policy fixture")
	commit = strings.TrimSpace(fixture.git("rev-parse", "HEAD"))
	return filepath.ToSlash(fixture.dir), rel, commit, cliShaPin([]byte(policyContent))
}

func cliPolicyPointerJSON(source, rel, commit, sha string) string {
	return `{"source":"` + source + `","path":"` + rel + `","commit":"` + commit + `","sha256":"` + sha + `"}`
}

func cliPolicyConfig(source, rel, commit, sha string) string {
	return `{"orgPolicy":` + cliPolicyPointerJSON(source, rel, commit, sha) + `}`
}

func cliPolicyConfigWithSettings(source, rel, commit, sha, settings string) string {
	return `{"settings":` + settings + `,"orgPolicy":` + cliPolicyPointerJSON(source, rel, commit, sha) + `}`
}

func writeE2EMachineConfig(t *testing.T, r *testRepo, body string) {
	t.Helper()
	path := e2eMachineConfigPath(t, r.env)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

type cliConfigJSON struct {
	SchemaVersion        string `json:"schemaVersion"`
	RepoConfigPath       string `json:"repoConfigPath"`
	RepoConfigPresent    bool   `json:"repoConfigPresent"`
	MachineConfigPath    string `json:"machineConfigPath"`
	MachineConfigPresent bool   `json:"machineConfigPresent"`
	Settings             []struct {
		Key              string `json:"key"`
		Type             string `json:"type"`
		Value            any    `json:"value"`
		Source           string `json:"source"`
		PolicyConstraint string `json:"policyConstraint"`
		PolicyLocked     bool   `json:"policyLocked"`
		PolicyBounds     struct {
			Min        *int    `json:"min"`
			Max        *int    `json:"max"`
			Allowed    []bool  `json:"allowed"`
			Locked     bool    `json:"locked"`
			Required   *string `json:"required"`
			MinVersion *string `json:"minVersion"`
		} `json:"policyBounds"`
	} `json:"settings"`
	OrgPolicy struct {
		Configured bool   `json:"configured"`
		InForce    bool   `json:"inForce"`
		Reason     string `json:"reason"`
		Pointer    *struct {
			Source string `json:"source"`
			Path   string `json:"path"`
			Commit string `json:"commit"`
			SHA256 string `json:"sha256"`
		} `json:"pointer"`
		CachePath string `json:"cachePath"`
		MetaPath  string `json:"metaPath"`
	} `json:"orgPolicy"`
	RedactionFloor struct {
		Immutable bool   `json:"immutable"`
		Note      string `json:"note"`
	} `json:"redactionFloor"`
}

func (c cliConfigJSON) setting(t *testing.T, key string) (value any, source, constraint string, locked bool) {
	t.Helper()
	for _, s := range c.Settings {
		if s.Key == key {
			return s.Value, s.Source, s.PolicyConstraint, s.PolicyLocked
		}
	}
	t.Fatalf("setting %s not present in config JSON", key)
	return nil, "", "", false
}

func parseCliConfigJSON(t *testing.T, out string) cliConfigJSON {
	t.Helper()
	var rep cliConfigJSON
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("config --json output invalid: %v\n%s", err, out)
	}
	return rep
}

func TestE2EConfigDefaultsPlainAndJSONInspection(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)

	plain := r.cli("config")
	if plain.code != 0 || plain.stderr != "" {
		t.Fatalf("config plain = code %d stderr %q", plain.code, plain.stderr)
	}
	for _, want := range []string{
		"promptpacket config: effective configuration",
		"attachStaleWindowDays = 30 (source: default)",
		"hookTimeoutSeconds = 5 (source: default)",
		"reasoningTailLength = 2000 (source: default)",
		"orgRulesFetchTimeoutSeconds = 30 (source: default)",
		"visibilityCheckTimeoutSeconds = 5 (source: default)",
		"localLogRetentionDays = 30 (source: default)",
		"notesRetentionDays = 0 (source: default)",
		"reviewSkill = true (source: default)",
		"orchestratorPromptCapture = false (source: default)",
		`reviewCriteria = "" (source: default)`,
		"reasoningTailCapture = true (source: default)",
		`minPromptPacketVersion = "" (source: default)`,
		"Org policy: not configured",
		"Redaction floor:",
		"immutable",
		"repo config:",
		"machine config:",
	} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("config plain output missing %q:\n%s", want, plain.stdout)
		}
	}

	js := r.cli("config", "--json")
	if js.code != 0 || js.stderr != "" {
		t.Fatalf("config --json = code %d stderr %q", js.code, js.stderr)
	}
	rep := parseCliConfigJSON(t, js.stdout)
	if rep.SchemaVersion != "promptpacket-config/0.1" {
		t.Errorf("schemaVersion = %q", rep.SchemaVersion)
	}
	if len(rep.Settings) != 12 {
		t.Errorf("settings = %d, want 12", len(rep.Settings))
	}
	if rep.RepoConfigPath == "" || rep.MachineConfigPath == "" {
		t.Errorf("config paths missing: repo=%q machine=%q", rep.RepoConfigPath, rep.MachineConfigPath)
	}
	if rep.RepoConfigPresent || rep.MachineConfigPresent {
		t.Errorf("config present flags = %v/%v, want false/false", rep.RepoConfigPresent, rep.MachineConfigPresent)
	}
	for _, key := range []string{"attachStaleWindowDays", "hookTimeoutSeconds", "reasoningTailLength", "orgRulesFetchTimeoutSeconds", "visibilityCheckTimeoutSeconds", "localLogRetentionDays", "notesRetentionDays", "reviewSkill", "orchestratorPromptCapture", "reviewCriteria", "reasoningTailCapture", "minPromptPacketVersion"} {
		_, source, _, _ := rep.setting(t, key)
		if source != "default" {
			t.Errorf("%s source = %q, want default", key, source)
		}
	}
	if v, _, _, _ := rep.setting(t, "attachStaleWindowDays"); v != float64(30) {
		t.Errorf("attachStaleWindowDays = %v, want 30", v)
	}
	if v, _, _, _ := rep.setting(t, "reviewSkill"); v != true {
		t.Errorf("reviewSkill = %v, want true", v)
	}
	if v, _, _, _ := rep.setting(t, "notesRetentionDays"); v != float64(0) {
		t.Errorf("notesRetentionDays = %v, want 0 (keep forever)", v)
	}
	if v, _, _, _ := rep.setting(t, "reviewCriteria"); v != "" {
		t.Errorf("reviewCriteria = %v, want empty string", v)
	}
	if v, _, _, _ := rep.setting(t, "reasoningTailCapture"); v != true {
		t.Errorf("reasoningTailCapture = %v, want true", v)
	}
	if v, _, _, _ := rep.setting(t, "minPromptPacketVersion"); v != "" {
		t.Errorf("minPromptPacketVersion = %v, want empty string", v)
	}
	for _, want := range []struct{ key, typ string }{
		{"reviewCriteria", "string"},
		{"minPromptPacketVersion", "version"},
		{"reasoningTailCapture", "bool"},
	} {
		found := false
		for _, s := range rep.Settings {
			if s.Key == want.key {
				found = true
				if s.Type != want.typ {
					t.Errorf("%s type = %q, want %q", want.key, s.Type, want.typ)
				}
			}
		}
		if !found {
			t.Errorf("setting %q missing from config JSON", want.key)
		}
	}
	if rep.OrgPolicy.Configured || rep.OrgPolicy.InForce {
		t.Errorf("org policy = %+v, want not configured", rep.OrgPolicy)
	}
	if !rep.RedactionFloor.Immutable || !strings.Contains(rep.RedactionFloor.Note, "immutable") {
		t.Errorf("redaction floor = %+v", rep.RedactionFloor)
	}
	// Paths reported match the isolated machine config path used by the test env.
	if rep.MachineConfigPath != e2eMachineConfigPath(t, env) {
		t.Errorf("machine config path = %q, want %q", rep.MachineConfigPath, e2eMachineConfigPath(t, env))
	}
}

func TestE2EConfigRepoAndMachineOverrideSources(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.writeFile(".promptpacket.json", `{"settings":{"attachStaleWindowDays":14,"hookTimeoutSeconds":8,"notesRetentionDays":90,"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"source":"opencode","sessionId":"ses_sample"}]}`)
	writeE2EMachineConfig(t, r, `{"settings":{"hookTimeoutSeconds":11}}`)

	res := r.cli("config", "--json")
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("config --json = code %d stderr %q", res.code, res.stderr)
	}
	rep := parseCliConfigJSON(t, res.stdout)
	if v, src, _, _ := rep.setting(t, "attachStaleWindowDays"); v != float64(14) || src != "repo" {
		t.Errorf("attachStaleWindowDays = %v source %q, want 14 repo", v, src)
	}
	if v, src, _, _ := rep.setting(t, "hookTimeoutSeconds"); v != float64(11) || src != "machine" {
		t.Errorf("hookTimeoutSeconds = %v source %q, want 11 machine", v, src)
	}
	if v, src, _, _ := rep.setting(t, "notesRetentionDays"); v != float64(90) || src != "repo" {
		t.Errorf("notesRetentionDays = %v source %q, want 90 repo", v, src)
	}
	if v, src, _, _ := rep.setting(t, "orchestratorPromptCapture"); v != true || src != "repo" {
		t.Errorf("orchestratorPromptCapture = %v source %q, want true repo", v, src)
	}
	if !rep.RepoConfigPresent || !rep.MachineConfigPresent {
		t.Errorf("config present flags = %v/%v, want true/true", rep.RepoConfigPresent, rep.MachineConfigPresent)
	}
	// init flags still work and committed repo reviewSkill stays sourced repo.
	r2 := newTestRepo(t, env)
	r2.writeFile(".promptpacket.json", `{"reviewSkill":false}`)
	res2 := r2.cli("config", "--json")
	rep2 := parseCliConfigJSON(t, res2.stdout)
	if v, src, _, _ := rep2.setting(t, "reviewSkill"); v != false || src != "repo" {
		t.Errorf("reviewSkill = %v source %q, want false repo", v, src)
	}
}

func TestE2EConfigValidationErrorsFailLoudNamingSetting(t *testing.T) {
	t.Run("repo unknown setting and bad value", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"attachStaleWindowDay":14}}`)
		res := r.cli("config")
		if res.code != 1 || res.stdout != "" || !strings.Contains(res.stderr, "unknown setting") || !strings.Contains(res.stderr, "attachStaleWindowDay") {
			t.Errorf("config unknown setting = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "unknown setting") || !strings.Contains(initRes.stderr, "attachStaleWindowDay") {
			t.Errorf("init unknown setting = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
		if _, err := os.Stat(filepath.Join(r.hooksDir(), "commit-msg")); err == nil {
			t.Errorf("hook installed despite invalid settings")
		}
	})

	t.Run("repo out of range", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"attachStaleWindowDays":0}}`)
		res := r.cli("config", "--json")
		if res.code != 1 || res.stdout != "" || !strings.Contains(res.stderr, "attachStaleWindowDays") || !strings.Contains(res.stderr, "out of range") {
			t.Errorf("config out of range = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
	})

	t.Run("repo invalid orchestratorCaptureRules fail loud value-free", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"bogus":"MARKER_RAW_RULE_VALUE"}]}`)
		res := r.cli("config", "--json")
		if res.code != 1 || res.stdout != "" || !strings.Contains(res.stderr, "orchestratorCaptureRules") || !strings.Contains(res.stderr, "rule 1") || !strings.Contains(res.stderr, "unknown field") {
			t.Errorf("config invalid orchestrator rules = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		if strings.Contains(res.stderr, "MARKER_RAW_RULE_VALUE") {
			t.Errorf("config error echoed raw rule value: %q", res.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "orchestratorCaptureRules") || !strings.Contains(initRes.stderr, "rule 1") {
			t.Errorf("init invalid orchestrator rules = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
	})

	t.Run("repo notes retention out of range and wrong type", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"notesRetentionDays":-1}}`)
		res := r.cli("config", "--json")
		if res.code != 1 || res.stdout != "" || !strings.Contains(res.stderr, "notesRetentionDays") || !strings.Contains(res.stderr, "out of range") || !strings.Contains(res.stderr, "0..36500") {
			t.Errorf("config notesRetentionDays out of range = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		r.writeFile(".promptpacket.json", `{"settings":{"notesRetentionDays":36501}}`)
		resHigh := r.cli("config")
		if resHigh.code != 1 || !strings.Contains(resHigh.stderr, "notesRetentionDays") || !strings.Contains(resHigh.stderr, "out of range") {
			t.Errorf("config notesRetentionDays high = (%d, %q, %q)", resHigh.code, resHigh.stdout, resHigh.stderr)
		}
		r.writeFile(".promptpacket.json", `{"settings":{"notesRetentionDays":"90"}}`)
		resType := r.cli("config")
		if resType.code != 1 || !strings.Contains(resType.stderr, "notesRetentionDays") || !strings.Contains(resType.stderr, "must be an integer") {
			t.Errorf("config notesRetentionDays wrong type = (%d, %q, %q)", resType.code, resType.stdout, resType.stderr)
		}
	})

	t.Run("machine unknown setting and out of range", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		writeE2EMachineConfig(t, r, `{"settings":{"hookTimeoutSecond":9}}`)
		res := r.cli("config")
		if res.code != 1 || !strings.Contains(res.stderr, "machine config") || !strings.Contains(res.stderr, "unknown setting") || !strings.Contains(res.stderr, "hookTimeoutSecond") {
			t.Errorf("config machine unknown = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		writeE2EMachineConfig(t, r, `{"settings":{"hookTimeoutSeconds":0}}`)
		res2 := r.cli("config")
		if res2.code != 1 || !strings.Contains(res2.stderr, "machine config") || !strings.Contains(res2.stderr, "hookTimeoutSeconds") || !strings.Contains(res2.stderr, "out of range") {
			t.Errorf("config machine out-of-range = (%d, %q, %q)", res2.code, res2.stdout, res2.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "hookTimeoutSeconds") || !strings.Contains(initRes.stderr, "out of range") {
			t.Errorf("init machine invalid = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
	})

	t.Run("hook warns loud and uses safe fallback without blocking", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.initWired()
		// Invalid setting after init: hook warns naming it and falls back to
		// the built-in 30-day window, so a 10-day-old entry still attaches.
		r.writeFile(".promptpacket.json", `{"settings":{"attachStaleWindowDays":0}}`)
		stale10 := branchEntry("ten-days", "opencode", "ses_cfg_fallback", 1, "Synthetic ten day prompt", auditTimestamp(-10*24*time.Hour))
		fresh := branchEntry("fresh", "opencode", "ses_cfg_fallback", 2, "Synthetic fresh prompt", auditTimestamp(-time.Hour))
		r.writePending(stale10, fresh)
		sha, res := r.commitRes("invalid setting commit still succeeds", map[string]string{"cfg.txt": "c\n"})
		if res.code != 0 {
			t.Fatalf("commit failed with invalid setting: %s", res.stderr)
		}
		if !strings.Contains(res.stderr, "attachStaleWindowDays") || !strings.Contains(res.stderr, "out of range") {
			t.Errorf("hook warning missing setting/range:\n%s", res.stderr)
		}
		entries := parseNoteEntries(t, r, sha)
		if len(entries) != 2 {
			t.Errorf("safe fallback default window should keep both entries, got %d", len(entries))
		}
	})
}

func TestE2ERedactionFloorRefusedAcrossLayers(t *testing.T) {
	const syntheticKey = "sk-CORPUSfakekey000000000000000000000000"

	t.Run("repo settings refused config and init", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"disableBuiltInRedaction":true}}`)
		res := r.cli("config")
		if res.code != 1 || !strings.Contains(res.stderr, "built-in redaction is an immutable security floor") || !strings.Contains(res.stderr, "disableBuiltInRedaction") {
			t.Errorf("config floor refusal = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "built-in redaction is an immutable security floor") || !strings.Contains(initRes.stderr, "disableBuiltInRedaction") {
			t.Errorf("init floor refusal = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
	})

	t.Run("machine config refused", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		writeE2EMachineConfig(t, r, `{"settings":{"redaction":{"enabled":false}}}`)
		res := r.cli("config")
		if res.code != 1 || !strings.Contains(res.stderr, "machine config") || !strings.Contains(res.stderr, "built-in redaction is an immutable security floor") || !strings.Contains(res.stderr, "redaction") {
			t.Errorf("config machine floor refusal = (%d, %q, %q)", res.code, res.stdout, res.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "built-in redaction is an immutable security floor") {
			t.Errorf("init machine floor refusal = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
	})

	t.Run("org policy file refused loudly and not cached", func(t *testing.T) {
		env := newE2EEnv(t)
		invalidPolicy := `{"settings":{"disableBuiltInRedaction":false}}`
		source, rel, commit, sha := cliPolicyFixture(t, env, invalidPolicy)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.writeFile(".promptpacket.json", cliPolicyConfig(source, rel, commit, sha))
		initRes := r.cliInit()
		if initRes.code != 0 {
			t.Fatalf("init with invalid policy must stay warn-only (exit 0), got %d:\n%s\n%s", initRes.code, initRes.stdout, initRes.stderr)
		}
		for _, want := range []string{"ORG POLICY IS NOT IN FORCE", "built-in redaction is an immutable security floor", "disableBuiltInRedaction"} {
			if !strings.Contains(initRes.stderr, want) {
				t.Errorf("invalid policy floor warning missing %q:\n%s", want, initRes.stderr)
			}
		}
		policyPath, metaPath := rulelayers.PolicyCachePaths(r.gitDir())
		for _, p := range []string{policyPath, metaPath} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("invalid policy cached at %s (err=%v)", p, err)
			}
		}
		// Seed a matching cache with the invalid policy to exercise config
		// inspection warning + hook evidence withholding on commit (no note is
		// written because the configured org policy is not in force).
		pointer := rulelayers.OrgPolicyPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgPolicyCache(r.gitDir(), pointer, []byte(invalidPolicy)); err != nil {
			t.Fatalf("seed invalid policy cache: %v", err)
		}
		cfgRes := r.cli("config", "--json")
		if cfgRes.code != 0 || !strings.Contains(cfgRes.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(cfgRes.stderr, "built-in redaction is an immutable security floor") {
			t.Errorf("config invalid policy = (%d, %q, %q)", cfgRes.code, cfgRes.stdout, cfgRes.stderr)
		}
		rep := parseCliConfigJSON(t, cfgRes.stdout)
		if !rep.OrgPolicy.Configured || rep.OrgPolicy.InForce {
			t.Errorf("invalid cached policy reported %+v", rep.OrgPolicy)
		}
		r.initWiredNoPolicyFetch()
		r.writePending(e2eEntry("floor-e2e", "opencode", "ses_floor", 1, "Use "+syntheticKey+" for the call", "GPT-4o", "", "gpt-4o"))
		sha, commitRes := r.commitRes("floor attempt hook", map[string]string{"floor.txt": "f\n"})
		if commitRes.code != 0 {
			t.Fatalf("commit failed: %s", commitRes.stderr)
		}
		if !strings.Contains(commitRes.stderr, "built-in redaction is an immutable security floor") {
			t.Errorf("hook floor warning missing:\n%s", commitRes.stderr)
		}
		if !strings.Contains(commitRes.stderr, "prompt log withheld") {
			t.Errorf("hook withholding warning missing:\n%s", commitRes.stderr)
		}
		if _, ok := r.note(sha); ok {
			t.Fatal("invalid org policy attached a prompt note")
		}
		if _, err := os.Stat(r.pendingPath()); err != nil {
			t.Fatal("pending spool not retained:", err)
		}
	})
}

// initWiredNoPolicyFetch installs hooks/config while keeping an existing
// invalid policy cache in place (for hook/config floor-refusal tests).
func (r *testRepo) initWiredNoPolicyFetch() {
	r.t.Helper()
	// Remove the invalid policy temporarily so init wires hooks; restore cache
	// afterwards from the pointer in .promptpacket.json.
	common := r.gitDir()
	policyPath, metaPath := rulelayers.PolicyCachePaths(common)
	policyBytes, _ := os.ReadFile(policyPath)
	var metaBytes []byte
	if metaPath != "" {
		metaBytes, _ = os.ReadFile(metaPath)
	}
	cfgData, err := os.ReadFile(filepath.Join(r.dir, ".promptpacket.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	os.Remove(policyPath)
	os.Remove(metaPath)
	res := r.cliInit()
	if res.code != 0 {
		r.t.Fatalf("initWiredNoPolicyFetch init failed: %s\n%s", res.stdout, res.stderr)
	}
	// Restore the committed invalid policy pointer and its matching cache.
	r.writeFile(".promptpacket.json", string(cfgData))
	if len(policyBytes) > 0 {
		if err := os.MkdirAll(filepath.Dir(policyPath), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(policyPath, policyBytes, 0o600); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(metaPath, metaBytes, 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
}

func TestE2EOrgPolicyFetchCacheStaleWindowOverrideAndStalePin(t *testing.T) {
	env := newE2EEnv(t)
	policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":7},"hookTimeoutSeconds":{"min":1,"max":1},"notesRetentionDays":{"min":30,"max":365}}}`
	source, rel, commit, sha := cliPolicyFixture(t, env, policyContent)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.writeFile(".promptpacket.json", cliPolicyConfig(source, rel, commit, sha))

	initRes := r.initWired()
	if initRes.code != 0 {
		t.Fatalf("init failed: %s\n%s", initRes.stdout, initRes.stderr)
	}
	for _, want := range []string{"Org policy: in force", "fetch org policy"} {
		if !strings.Contains(initRes.stdout, want) {
			t.Errorf("init stdout missing %q:\n%s", want, initRes.stdout)
		}
	}
	if strings.Contains(initRes.stderr, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("successful policy fetch warned:\n%s", initRes.stderr)
	}
	policyPath, metaPath := rulelayers.PolicyCachePaths(r.gitDir())
	gotPolicy, err := os.ReadFile(policyPath)
	if err != nil || string(gotPolicy) != policyContent {
		t.Fatalf("policy cache bytes mismatch (err=%v): %q", err, gotPolicy)
	}
	if _, err := os.Stat(metaPath); err != nil {
		t.Fatalf("policy meta missing: %v", err)
	}
	cfgPlain := r.cli("config")
	if cfgPlain.code != 0 || cfgPlain.stderr != "" {
		t.Fatalf("config plain = (%d, %q, %q)", cfgPlain.code, cfgPlain.stdout, cfgPlain.stderr)
	}
	for _, want := range []string{"Org policy: in force", policyPath, metaPath} {
		if !strings.Contains(cfgPlain.stdout, want) {
			t.Errorf("config plain output missing %q:\n%s", want, cfgPlain.stdout)
		}
	}

	cfgRes := r.cli("config", "--json")
	if cfgRes.code != 0 || cfgRes.stderr != "" {
		t.Fatalf("config --json = (%d, %q, %q)", cfgRes.code, cfgRes.stdout, cfgRes.stderr)
	}
	rep := parseCliConfigJSON(t, cfgRes.stdout)
	if v, src, constraint, locked := rep.setting(t, "attachStaleWindowDays"); v != float64(7) || src != "org-policy" || !locked || !strings.Contains(constraint, "locked to 7") {
		t.Errorf("attachStaleWindowDays = %v source %q constraint %q locked %v, want 7 org-policy locked", v, src, constraint, locked)
	}
	if v, src, constraint, locked := rep.setting(t, "hookTimeoutSeconds"); v != float64(1) || src != "org-policy" || !locked || !strings.Contains(constraint, "locked to 1") {
		t.Errorf("hookTimeoutSeconds = %v source %q constraint %q locked %v, want 1 org-policy locked", v, src, constraint, locked)
	}
	if v, src, constraint, locked := rep.setting(t, "notesRetentionDays"); v != float64(365) || src != "org-policy" || locked || !strings.Contains(constraint, "clamped to org policy maximum 365") {
		t.Errorf("notesRetentionDays = %v source %q constraint %q locked %v, want 365 org-policy clamped max", v, src, constraint, locked)
	}
	if !rep.OrgPolicy.InForce || !rep.OrgPolicy.Configured || rep.OrgPolicy.Pointer == nil || rep.OrgPolicy.Pointer.Commit != commit {
		t.Errorf("orgPolicy JSON = %+v", rep.OrgPolicy)
	}

	// End-to-end stale window override from org policy: 10-day entry dropped.
	stale10 := branchEntry("stale10", "opencode", "ses_policy", 1, "Synthetic ten day old prompt", auditTimestamp(-10*24*time.Hour))
	fresh := branchEntry("fresh", "opencode", "ses_policy", 2, "Synthetic fresh prompt", auditTimestamp(-time.Hour))
	r.writePending(stale10, fresh)
	sha1, res1 := r.commitRes("policy stale window commit", map[string]string{"policy.txt": "p\n"})
	if res1.code != 0 {
		t.Fatalf("commit failed: %s", res1.stderr)
	}
	if !strings.Contains(res1.stderr, "1 stale pending entries older than the 7-day attach window were not attached and were dropped") {
		t.Errorf("stale window override warning missing:\n%s", res1.stderr)
	}
	entries := parseNoteEntries(t, r, sha1)
	if len(entries) != 1 || entries[0].EntryID != "fresh" {
		t.Errorf("note entries = %+v, want only fresh", entries)
	}

	// Idempotent rerun: valid cache, no policy fetch action.
	again := r.initWired()
	if !strings.Contains(again.stdout, "Already configured") {
		t.Errorf("rerun init not idempotent:\n%s", again.stdout)
	}
	if strings.Contains(again.stdout, "fetch org policy") {
		t.Errorf("rerun fetched policy despite valid cache:\n%s", again.stdout)
	}

	// Stale committed pin: cache meta does not match the pointer -> loud
	// warning in hook and config, policy not in force, commit succeeds.
	staleCommit := strings.Repeat("d", 40)
	r.writeFile(".promptpacket.json", cliPolicyConfig(source, rel, staleCommit, sha))
	cfgStale := r.cli("config", "--json")
	if cfgStale.code != 0 {
		t.Fatalf("config with stale policy cache must still inspect (exit 0), got %d: %s", cfgStale.code, cfgStale.stderr)
	}
	if !strings.Contains(cfgStale.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(cfgStale.stderr, "stale pin") {
		t.Errorf("config stale policy warning missing:\n%s", cfgStale.stderr)
	}
	repStale := parseCliConfigJSON(t, cfgStale.stdout)
	if repStale.OrgPolicy.InForce || !repStale.OrgPolicy.Configured {
		t.Errorf("stale policy status = %+v", repStale.OrgPolicy)
	}
	if v, src, _, _ := repStale.setting(t, "attachStaleWindowDays"); v != float64(30) || src != "default" {
		t.Errorf("stale policy setting = %v source %q, want default 30 (policy not applied)", v, src)
	}

	r.writePending(branchEntry("ten-days", "opencode", "ses_policy_stale", 1, "Synthetic ten day prompt", auditTimestamp(-10*24*time.Hour)))
	sha2, res2 := r.commitRes("stale policy commit still succeeds", map[string]string{"policy.txt": "p2\n"})
	if res2.code != 0 {
		t.Fatalf("commit with stale policy cache failed: %s", res2.stderr)
	}
	if !strings.Contains(res2.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(res2.stderr, "stale pin") {
		t.Errorf("hook stale policy warning missing:\n%s", res2.stderr)
	}
	if !strings.Contains(res2.stderr, "prompt log withheld") {
		t.Errorf("hook stale policy withholding warning missing:\n%s", res2.stderr)
	}
	if _, ok := r.note(sha2); ok {
		t.Fatal("stale policy commit attached a prompt note")
	}
	if _, err := os.Stat(r.pendingPath()); err != nil {
		t.Fatal("pending spool not retained:", err)
	}
}

func TestE2EMachineConfigStaleWindowOverrideAndMissingPolicyCacheWarnings(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	writeE2EMachineConfig(t, r, `{"settings":{"attachStaleWindowDays":7,"hookTimeoutSeconds":11}}`)

	stale10 := branchEntry("stale10", "opencode", "ses_machine", 1, "Synthetic ten day old prompt", auditTimestamp(-10*24*time.Hour))
	fresh := branchEntry("fresh", "opencode", "ses_machine", 2, "Synthetic fresh prompt", auditTimestamp(-time.Hour))
	r.writePending(stale10, fresh)
	sha1, res1 := r.commitRes("machine stale window commit", map[string]string{"machine.txt": "m\n"})
	if res1.code != 0 {
		t.Fatalf("commit failed: %s", res1.stderr)
	}
	if !strings.Contains(res1.stderr, "1 stale pending entries older than the 7-day attach window were not attached and were dropped") {
		t.Errorf("machine stale override warning missing:\n%s", res1.stderr)
	}
	entries := parseNoteEntries(t, r, sha1)
	if len(entries) != 1 || entries[0].EntryID != "fresh" {
		t.Errorf("note entries = %+v, want only fresh", entries)
	}
	cfgRes := r.cli("config", "--json")
	rep := parseCliConfigJSON(t, cfgRes.stdout)
	if v, src, _, _ := rep.setting(t, "attachStaleWindowDays"); v != float64(7) || src != "machine" {
		t.Errorf("machine attachStaleWindowDays = %v source %q", v, src)
	}
	if v, src, _, _ := rep.setting(t, "hookTimeoutSeconds"); v != float64(11) || src != "machine" {
		t.Errorf("machine hookTimeoutSeconds = %v source %q", v, src)
	}

	// Missing org policy cache with an unreachable source: hooks warn loudly
	// and never fetch; config shows policy not in force with a loud warning.
	unreachable := `{"source":"https://127.0.0.1:1/synthetic-policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}`
	r.writeFile(".promptpacket.json", `{"orgPolicy":`+unreachable+`}`)
	r.writePending(e2eEntry("nocache", "opencode", "ses_nocache", 1, "Synthetic no cache prompt", "GPT-4o", "", "gpt-4o"))
	sha2, res2 := r.commitRes("missing policy cache commit", map[string]string{"nocache.txt": "n\n"})
	if res2.code != 0 {
		t.Fatalf("commit with missing policy cache failed: %s", res2.stderr)
	}
	if !strings.Contains(res2.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(res2.stderr, "cached org policy is missing") {
		t.Errorf("hook missing policy cache warning missing:\n%s", res2.stderr)
	}
	for _, forbidden := range []string{"download failed", "timed out", "git fetch"} {
		if strings.Contains(strings.ToLower(res2.stderr), forbidden) {
			t.Errorf("hook attempted a policy fetch (%q):\n%s", forbidden, res2.stderr)
		}
	}
	if !strings.Contains(res2.stderr, "prompt log withheld") {
		t.Errorf("hook missing policy cache withholding warning missing:\n%s", res2.stderr)
	}
	if _, ok := r.note(sha2); ok {
		t.Fatal("missing policy cache attached a prompt note")
	}
	if _, err := os.Stat(r.pendingPath()); err != nil {
		t.Fatal("pending spool not retained:", err)
	}
	cfgMissing := r.cli("config", "--json")
	if cfgMissing.code != 0 || !strings.Contains(cfgMissing.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(cfgMissing.stderr, "cached org policy is missing") {
		t.Errorf("config missing cache = (%d, %q, %q)", cfgMissing.code, cfgMissing.stdout, cfgMissing.stderr)
	}
	repMissing := parseCliConfigJSON(t, cfgMissing.stdout)
	if !repMissing.OrgPolicy.Configured || repMissing.OrgPolicy.InForce || !strings.Contains(repMissing.OrgPolicy.Reason, "cached org policy is missing") {
		t.Errorf("missing cache policy status = %+v", repMissing.OrgPolicy)
	}
	// Plain output shows the configured policy's cache/meta paths in the
	// not-in-force state too (aligned with JSON and docs).
	missingPolicyPath, missingMetaPath := rulelayers.PolicyCachePaths(r.gitDir())
	cfgMissingPlain := r.cli("config")
	if cfgMissingPlain.code != 0 || !strings.Contains(cfgMissingPlain.stderr, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("config plain missing cache = (%d, %q, %q)", cfgMissingPlain.code, cfgMissingPlain.stdout, cfgMissingPlain.stderr)
	}
	for _, want := range []string{"Org policy: configured but NOT IN FORCE", missingPolicyPath, missingMetaPath} {
		if !strings.Contains(cfgMissingPlain.stdout, want) {
			t.Errorf("config plain not-in-force output missing %q:\n%s", want, cfgMissingPlain.stdout)
		}
	}
}

func TestE2EOrgPolicyDryRunPlansWithoutFetchAndMalformedPointer(t *testing.T) {
	env := newE2EEnv(t)
	unreachable := `{"source":"https://127.0.0.1:1/synthetic-policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}`

	t.Run("dry-run plans policy fetch without fetching or writing", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.writeFile(".promptpacket.json", `{"orgPolicy":`+unreachable+`}`)
		res := r.cliInit("--dry-run")
		if res.code != 0 {
			t.Fatalf("dry-run init failed: %s\n%s", res.stdout, res.stderr)
		}
		if !strings.Contains(res.stdout, "fetch org policy") {
			t.Errorf("dry-run stdout missing policy fetch plan:\n%s", res.stdout)
		}
		if !strings.Contains(res.stdout, "Org policy: configured; cache fetch/pin planned") {
			t.Errorf("dry-run stdout missing planned policy status:\n%s", res.stdout)
		}
		if strings.Contains(res.stderr, "ORG POLICY IS NOT IN FORCE") {
			t.Errorf("dry-run should not warn policy not in force when fetch planned:\n%s", res.stderr)
		}
		policyPath, metaPath := rulelayers.PolicyCachePaths(r.gitDir())
		for _, p := range []string{policyPath, metaPath} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("dry-run wrote policy cache %s (err=%v)", p, err)
			}
		}
		cfgRes := r.cli("config", "--json")
		if cfgRes.code != 0 || !strings.Contains(cfgRes.stderr, "cached org policy is missing") {
			t.Errorf("config after dry-run = (%d, %q, %q)", cfgRes.code, cfgRes.stdout, cfgRes.stderr)
		}
		rep := parseCliConfigJSON(t, cfgRes.stdout)
		if !rep.OrgPolicy.Configured || rep.OrgPolicy.InForce {
			t.Errorf("config after dry-run policy status = %+v", rep.OrgPolicy)
		}
	})

	t.Run("malformed committed pointer fails init/config and hook warns value-free", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.initWired()
		badPointer := `{"source":"https://user:pass@github.com/acme/policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}`
		r.writeFile(".promptpacket.json", `{"orgPolicy":`+badPointer+`}`)
		cfgRes := r.cli("config")
		if cfgRes.code != 1 || !strings.Contains(cfgRes.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(cfgRes.stderr, "orgPolicy pointer is malformed") {
			t.Errorf("config malformed pointer = (%d, %q, %q)", cfgRes.code, cfgRes.stdout, cfgRes.stderr)
		}
		if strings.Contains(cfgRes.stderr, "user:pass") {
			t.Errorf("config error echoed credential: %s", cfgRes.stderr)
		}
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "orgPolicy") || !strings.Contains(initRes.stderr, "must not embed credentials") {
			t.Errorf("init malformed pointer = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
		if strings.Contains(initRes.stderr, "user:pass") {
			t.Errorf("init error echoed credential: %s", initRes.stderr)
		}
		r.writePending(e2eEntry("malformed", "opencode", "ses_malformed", 1, "Synthetic malformed pointer prompt", "GPT-4o", "", "gpt-4o"))
		sha, res := r.commitRes("malformed pointer commit still succeeds", map[string]string{"bad.txt": "b\n"})
		if res.code != 0 {
			t.Fatalf("commit with malformed pointer failed: %s", res.stderr)
		}
		if !strings.Contains(res.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(res.stderr, "orgPolicy pointer is malformed") {
			t.Errorf("hook malformed pointer warning missing:\n%s", res.stderr)
		}
		if strings.Contains(res.stderr, "user:pass") {
			t.Errorf("hook warning echoed credential: %s", res.stderr)
		}
		if !strings.Contains(res.stderr, "prompt log withheld") {
			t.Errorf("hook malformed pointer withholding warning missing:\n%s", res.stderr)
		}
		if _, ok := r.note(sha); ok {
			t.Fatal("malformed policy pointer attached a prompt note")
		}
		if _, err := os.Stat(r.pendingPath()); err != nil {
			t.Fatal("pending spool not retained:", err)
		}
	})
}

func TestE2EOutOfPolicyExplicitOverridesFailLoudAtInitConfigAndHook(t *testing.T) {
	env := newE2EEnv(t)
	policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`
	source, rel, commit, sha := cliPolicyFixture(t, env, policyContent)

	t.Run("init fails before changes naming setting and policy", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.writeFile(".promptpacket.json", cliPolicyConfigWithSettings(source, rel, commit, sha, `{"attachStaleWindowDays":3}`))
		before, _ := os.ReadFile(filepath.Join(r.dir, ".promptpacket.json"))
		res := r.cliInit()
		if res.code != 1 {
			t.Fatalf("out-of-policy init = code %d stdout %q stderr %q", res.code, res.stdout, res.stderr)
		}
		for _, want := range []string{"attachStaleWindowDays", "below the org policy minimum 7", "refused, never clamped"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("init error missing %q:\n%s", want, res.stderr)
			}
		}
		after, _ := os.ReadFile(filepath.Join(r.dir, ".promptpacket.json"))
		if string(after) != string(before) {
			t.Errorf("config changed despite out-of-policy error")
		}
		if _, err := os.Stat(filepath.Join(r.hooksDir(), "commit-msg")); err == nil {
			t.Errorf("hook installed despite out-of-policy error")
		}
	})

	t.Run("config fails and hook warns falls back safely", func(t *testing.T) {
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.writeFile(".promptpacket.json", cliPolicyConfig(source, rel, commit, sha))
		r.initWired()
		// Now introduce an out-of-policy repo override.
		r.writeFile(".promptpacket.json", cliPolicyConfigWithSettings(source, rel, commit, sha, `{"attachStaleWindowDays":3}`))
		cfgRes := r.cli("config", "--json")
		if cfgRes.code != 1 || cfgRes.stdout != "" || !strings.Contains(cfgRes.stderr, "attachStaleWindowDays") || !strings.Contains(cfgRes.stderr, "below the org policy minimum 7") {
			t.Errorf("config out-of-policy = (%d, %q, %q)", cfgRes.code, cfgRes.stdout, cfgRes.stderr)
		}
		// Hook warns loudly, never blocks, and falls back to the built-in
		// default 30 (valid within policy bounds): 10-day entry attaches.
		r.writePending(branchEntry("ten-days", "opencode", "ses_oop", 1, "Synthetic ten day prompt", auditTimestamp(-10*24*time.Hour)))
		sha1, res := r.commitRes("out-of-policy hook commit", map[string]string{"oop.txt": "o\n"})
		if res.code != 0 {
			t.Fatalf("commit with out-of-policy override blocked: %s", res.stderr)
		}
		for _, want := range []string{"setting \"attachStaleWindowDays\"", "below the org policy minimum 7", "refused, never clamped"} {
			if !strings.Contains(res.stderr, want) {
				t.Errorf("hook out-of-policy warning missing %q:\n%s", want, res.stderr)
			}
		}
		entries := parseNoteEntries(t, r, sha1)
		if len(entries) != 1 || entries[0].EntryID != "ten-days" {
			t.Errorf("safe fallback did not use default 30 window (entries=%+v)", entries)
		}
		// Re-running init fails loud naming setting/policy.
		initRes := r.cliInit()
		if initRes.code != 1 || !strings.Contains(initRes.stderr, "attachStaleWindowDays") || !strings.Contains(initRes.stderr, "below the org policy minimum 7") {
			t.Errorf("init out-of-policy after cache = (%d, %q, %q)", initRes.code, initRes.stdout, initRes.stderr)
		}
	})
}

func TestE2EReviewSkillPolicyLockAndFlagRefusal(t *testing.T) {
	env := newE2EEnv(t)
	policyContent := `{"settings":{"reviewSkill":{"forced":false}}}`
	source, rel, commit, sha := cliPolicyFixture(t, env, policyContent)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.writeFile(".promptpacket.json", cliPolicyConfig(source, rel, commit, sha))

	initRes := r.initWired()
	if initRes.code != 0 {
		t.Fatalf("init with forced reviewSkill=false failed: %s\n%s", initRes.stdout, initRes.stderr)
	}
	if !strings.Contains(initRes.stdout, "PromptPacket skills: opted out") {
		t.Errorf("init stdout missing opted-out skill family:\n%s", initRes.stdout)
	}
	for _, relPath := range skill.TargetPaths() {
		if _, err := os.Stat(filepath.Join(r.dir, filepath.FromSlash(relPath))); !os.IsNotExist(err) {
			t.Errorf("skill installed despite forced false policy: %s", relPath)
		}
	}
	cfgRes := r.cli("config", "--json")
	rep := parseCliConfigJSON(t, cfgRes.stdout)
	if v, src, constraint, locked := rep.setting(t, "reviewSkill"); v != false || src != "repo" || !locked || !strings.Contains(constraint, "locked to false") {
		t.Errorf("reviewSkill = %v source %q constraint %q locked %v, want false repo locked by policy", v, src, constraint, locked)
	}
	flagRes := r.cliInit("--review-skill")
	if flagRes.code != 1 || !strings.Contains(flagRes.stderr, "reviewSkill") || !strings.Contains(flagRes.stderr, "forced to false") {
		t.Errorf("init --review-skill outside policy = (%d, %q, %q)", flagRes.code, flagRes.stdout, flagRes.stderr)
	}
}

func TestE2EConfigHelpAndUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"config", "--help"}, {"help", "config"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Errorf("args %v: code=%d stderr=%q", args, code, stderr)
			continue
		}
		for _, want := range []string{"promptpacket config —", "Usage:", "docs/configuration.md", "built-in redaction", "ORG POLICY IS NOT IN FORCE"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v help missing %q:\n%s", args, want, stdout)
			}
		}
	}
	code, _, stderr := run(t, "config", "--nope")
	if code != 2 || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("config --nope = (%d, %q), want exit 2 unknown flag", code, stderr)
	}
	code, _, stderr = run(t, "config", "extra")
	if code != 2 || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("config extra = (%d, %q), want exit 2 unexpected argument", code, stderr)
	}
}
