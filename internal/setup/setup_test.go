package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/skill"
)

func acceptFor(repo gitutil.Repo) string {
	return filepath.Base(filepath.Clean(repo.Root))
}

func newTempRepo(t *testing.T) gitutil.Repo {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")
	configDir := filepath.Join(t.TempDir(), "userconfig")
	t.Setenv("AppData", configDir)
	t.Setenv("XDG_CONFIG_HOME", configDir)
	// Isolate capture/provider discovery from ambient host session stores.
	homeDir := filepath.Join(t.TempDir(), "home")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(t.TempDir(), "userdata"))
	t.Setenv("OPENCODE_DB", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("REMOTE_CONTAINERS", "")
	t.Setenv("DEVCONTAINER", "")
	t.Setenv("VSCODE_REMOTE_NAME", "")
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	repo, err := gitutil.Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return repo
}

func readSkill(t *testing.T, root, rel string) ([]byte, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false
		}
		t.Fatal(err)
	}
	return data, true
}

func TestInitInstallsReviewSkillAndUpdatesVersion(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init v0.1.0: %v", err)
	}
	if !res.ReviewSkillEnabled || res.ReviewSkillVersion != "v0.1.0" {
		t.Fatalf("result skill = enabled %v version %q", res.ReviewSkillEnabled, res.ReviewSkillVersion)
	}
	if len(res.ReviewSkillPaths) != len(skill.Targets()) {
		t.Errorf("ReviewSkillPaths = %v, want %d paths", res.ReviewSkillPaths, len(skill.Targets()))
	}
	if len(res.ReviewSkillPaths) != len(skill.TargetPaths()) {
		t.Errorf("ReviewSkillPaths = %v, want all embedded skill target paths", res.ReviewSkillPaths)
	}
	for i, rel := range skill.TargetPaths() {
		if i < len(res.ReviewSkillPaths) && res.ReviewSkillPaths[i] != rel {
			t.Errorf("ReviewSkillPaths[%d] = %q, want %q", i, res.ReviewSkillPaths[i], rel)
		}
	}
	for _, h := range skill.Targets() {
		data, ok := readSkill(t, repo.Root, h.RelativePath)
		if !ok {
			t.Fatalf("skill not installed at %s", h.RelativePath)
		}
		inst := skill.Inspect(data)
		if !inst.Managed || !inst.ValidHeader || !inst.BodyMatches || inst.Version != "v0.1.0" {
			t.Errorf("%s inspection = %+v, want unmodified v0.1.0", h.RelativePath, inst)
		}
		if !skill.ContentMatchesSkill(h.Skill, data, "v0.1.0") {
			t.Errorf("%s content does not match rendered %s v0.1.0", h.RelativePath, h.Skill)
		}
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	cfgData, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, cfgData)
	}
	if cfg["reviewSkill"] != true {
		t.Errorf("config reviewSkill = %v, want true", cfg["reviewSkill"])
	}

	// Idempotent rerun at same version: no actions.
	again, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init rerun: %v", err)
	}
	if len(again.Actions) != 0 {
		t.Errorf("idempotent rerun actions = %v, want none", again.Actions)
	}
	for _, w := range again.Warnings {
		if strings.Contains(w, "skill") {
			t.Errorf("idempotent rerun skill warning = %q, want none", w)
		}
	}

	// Version bump updates all unmodified installed skills.
	up, err := Init(repo, Options{Executable: exe, Version: "v0.2.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init v0.2.0: %v", err)
	}
	updates := 0
	for _, a := range up.Actions {
		if strings.Contains(a, "update skill ") && strings.Contains(a, "(v0.1.0 -> v0.2.0)") {
			updates++
		}
	}
	if updates != len(skill.Targets()) {
		t.Errorf("version update actions = %d, want %d (%v)", updates, len(skill.Targets()), up.Actions)
	}
	for _, h := range skill.Targets() {
		data, _ := readSkill(t, repo.Root, h.RelativePath)
		inst := skill.Inspect(data)
		if inst.Version != "v0.2.0" || !inst.BodyMatches || !skill.ContentMatchesSkill(h.Skill, data, "v0.2.0") {
			t.Errorf("%s after update = %+v", h.RelativePath, inst)
		}
	}
}

func TestInitReviewSkillOptOutAndReenable(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Default installation first, then opt out: existing files stay untouched.
	first, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !first.ReviewSkillEnabled {
		t.Fatal("default init did not enable review skill")
	}
	before := map[string][]byte{}
	for _, h := range skill.Targets() {
		data, _ := readSkill(t, repo.Root, h.RelativePath)
		before[h.RelativePath] = data
	}
	opted, err := Init(repo, Options{Executable: exe, Version: "v0.2.0", NoReviewSkill: true, AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init --no-review-skill: %v", err)
	}
	if opted.ReviewSkillEnabled {
		t.Errorf("opt-out reported review skill enabled")
	}
	var cfg map[string]any
	cfgData, _ := os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["reviewSkill"] != false {
		t.Errorf("opt-out config reviewSkill = %v, want false", cfg["reviewSkill"])
	}
	for _, h := range skill.Targets() {
		after, _ := readSkill(t, repo.Root, h.RelativePath)
		if string(after) != string(before[h.RelativePath]) {
			t.Errorf("%s changed while opted out (must stay untouched)", h.RelativePath)
		}
	}

	// Default rerun respects committed opt-out (no skill install/update).
	respect, err := Init(repo, Options{Executable: exe, Version: "v0.3.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init respecting opt-out: %v", err)
	}
	if respect.ReviewSkillEnabled {
		t.Errorf("committed reviewSkill=false was not respected")
	}
	for _, a := range respect.Actions {
		if strings.Contains(a, " skill ") {
			t.Errorf("opt-out action unexpectedly touched skill: %q", a)
		}
	}
	for _, h := range skill.Targets() {
		after, _ := readSkill(t, repo.Root, h.RelativePath)
		if string(after) != string(before[h.RelativePath]) {
			t.Errorf("%s changed despite committed opt-out", h.RelativePath)
		}
	}

	// --review-skill overrides the opt-out, installs, and records true.
	reenabled, err := Init(repo, Options{Executable: exe, Version: "v0.3.0", ReviewSkill: true, AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init --review-skill: %v", err)
	}
	if !reenabled.ReviewSkillEnabled {
		t.Errorf("--review-skill did not enable")
	}
	cfgData, _ = os.ReadFile(filepath.Join(repo.Root, repoConfigFile))
	cfg = nil
	if err := json.Unmarshal(cfgData, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["reviewSkill"] != true {
		t.Errorf("re-enabled config reviewSkill = %v, want true", cfg["reviewSkill"])
	}
	for _, h := range skill.Targets() {
		data, _ := readSkill(t, repo.Root, h.RelativePath)
		inst := skill.Inspect(data)
		if inst.Version != "v0.3.0" || !inst.BodyMatches {
			t.Errorf("%s after re-enable = %+v", h.RelativePath, inst)
		}
	}

	// Conflicting flags error.
	if _, err := Init(repo, Options{Executable: exe, NoReviewSkill: true, ReviewSkill: true}); err == nil {
		t.Errorf("combined opt-out/opt-in flags succeeded")
	}
}

func TestInitPreservesModifiedAndUnmanagedSkills(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo)}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	modifiedPath := filepath.Join(repo.Root, filepath.FromSlash(skill.Targets()[0].RelativePath))
	original, _ := os.ReadFile(modifiedPath)
	edited := strings.Replace(string(original), "## Prompt/model table", "## My local notes", 1)
	if err := os.WriteFile(modifiedPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}

	up, err := Init(repo, Options{Executable: exe, Version: "v0.2.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init after local edit: %v", err)
	}
	if len(up.Warnings) == 0 || !strings.Contains(strings.Join(up.Warnings, "\n"), "local modifications") {
		t.Errorf("local-modification warning missing: %v", up.Warnings)
	}
	after, _ := os.ReadFile(modifiedPath)
	if string(after) != edited {
		t.Errorf("locally modified skill was overwritten")
	}
	for _, h := range skill.Targets()[1:] {
		data, _ := readSkill(t, repo.Root, h.RelativePath)
		inst := skill.Inspect(data)
		if inst.Version != "v0.2.0" || !inst.BodyMatches {
			t.Errorf("unmodified skill %s not updated: %+v", h.RelativePath, inst)
		}
	}

	// An unrelated pre-existing file at a target path is never overwritten.
	repo2 := newTempRepo(t)
	target := filepath.Join(repo2.Root, filepath.FromSlash(skill.Targets()[1].RelativePath))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("hand-written skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := Init(repo2, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo2)})
	if err != nil {
		t.Fatalf("Init with unmanaged file: %v", err)
	}
	if !strings.Contains(strings.Join(res2.Warnings, "\n"), "not a promptpacket-managed skill") {
		t.Errorf("unmanaged-file warning missing: %v", res2.Warnings)
	}
	kept, _ := os.ReadFile(target)
	if string(kept) != "hand-written skill\n" {
		t.Errorf("unrelated user file overwritten: %q", kept)
	}
}

func TestInitPreservesModifiedMiningSkillPerFile(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", AcceptPublicRepo: acceptFor(repo)}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	// Pick two promptpacket-skill-miner targets: one locally modified managed
	// file and one unmanaged file; both must be preserved on a version update.
	targets := skill.Targets()
	minerTargets := make([]skill.Target, 0)
	for _, target := range targets {
		if target.Skill == skill.SkillMinerName {
			minerTargets = append(minerTargets, target)
		}
	}
	if len(minerTargets) != len(skill.Harnesses) {
		t.Fatalf("miner targets = %d, want %d", len(minerTargets), len(skill.Harnesses))
	}
	modifiedPath := filepath.Join(repo.Root, filepath.FromSlash(minerTargets[0].RelativePath))
	original, err := os.ReadFile(modifiedPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(original), "## Output (numbered candidates)", "## Locally edited miner notes", 1)
	if edited == string(original) {
		t.Fatalf("miner template missing expected edit anchor")
	}
	if err := os.WriteFile(modifiedPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	unmanagedPath := filepath.Join(repo.Root, filepath.FromSlash(minerTargets[1].RelativePath))
	if err := os.WriteFile(unmanagedPath, []byte("hand-written mining skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	up, err := Init(repo, Options{Executable: exe, Version: "v0.2.0", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init after mining edits: %v", err)
	}
	warn := strings.Join(up.Warnings, "\n")
	for _, want := range []string{minerTargets[0].RelativePath, "has local modifications or an invalid managed header", minerTargets[1].RelativePath, "not a promptpacket-managed skill"} {
		if !strings.Contains(warn, want) {
			t.Errorf("mining warning missing %q: %v", want, up.Warnings)
		}
	}
	if after, _ := os.ReadFile(modifiedPath); string(after) != edited {
		t.Errorf("locally modified mining skill was overwritten")
	}
	if after, _ := os.ReadFile(unmanagedPath); string(after) != "hand-written mining skill\n" {
		t.Errorf("unmanaged mining skill was overwritten")
	}
	// The remaining unmodified mining harness target updates normally.
	data, _ := readSkill(t, repo.Root, minerTargets[2].RelativePath)
	inst := skill.Inspect(data)
	if inst.Version != "v0.2.0" || !inst.BodyMatches || !skill.ContentMatchesSkill(skill.SkillMinerName, data, "v0.2.0") {
		t.Errorf("unmodified mining skill %s not updated: %+v", minerTargets[2].RelativePath, inst)
	}
}

func TestInitConfigPreservesOtherFieldsAndRequiresValidJSON(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	initial := fmt.Sprintf(`{"version":"0.1.0","reviewSkill":false,"ecosystem":"config","harnesses":["opencode"],"publicRepoAcknowledgment":{"acknowledged":true,"repository":%q,"risk":%q}}`, filepath.Base(repo.Root), PublicRepoRiskStatement)
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0"})
	if err != nil {
		t.Fatalf("Init with existing config: %v", err)
	}
	if res.ReviewSkillEnabled {
		t.Errorf("existing reviewSkill=false not respected")
	}
	// Already at desired opt-out: config should be untouched (no rewrite churn).
	if data, _ := os.ReadFile(cfgPath); string(data) != initial {
		t.Errorf("config rewritten even though reviewSkill already matched: %s", data)
	}
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", ReviewSkill: true}); err != nil {
		t.Fatalf("Init re-enable: %v", err)
	}
	rawCfg, _ := os.ReadFile(cfgPath)
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		t.Fatalf("config JSON after update: %v\n%s", err, rawCfg)
	}
	if string(cfg["reviewSkill"]) != "true" {
		t.Errorf("reviewSkill = %s, want true", cfg["reviewSkill"])
	}
	var generic map[string]any
	rawAfter, _ := os.ReadFile(cfgPath)
	if err := json.Unmarshal(rawAfter, &generic); err != nil {
		t.Fatalf("config generic JSON after update: %v\n%s", err, rawAfter)
	}
	if generic["version"] != "0.1.0" || generic["ecosystem"] != "config" {
		t.Errorf("other config fields lost: %s", rawAfter)
	}
	if subtle, ok := generic["publicRepoAcknowledgment"].(map[string]any); !ok || subtle["acknowledged"] != true || subtle["repository"] != filepath.Base(repo.Root) {
		t.Errorf("existing acknowledgment lost on update: %s", rawAfter)
	}
	if harnesses, ok := generic["harnesses"].([]any); !ok || len(harnesses) != 1 || harnesses[0] != "opencode" {
		t.Errorf("harnesses field lost: %s", rawAfter)
	}

	badRepo := newTempRepo(t)
	if err := os.WriteFile(filepath.Join(badRepo.Root, repoConfigFile), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(badRepo, Options{Executable: exe, Version: "v0.1.0"}); err == nil {
		t.Errorf("invalid .promptpacket.json did not fail init")
	}
	if err := os.WriteFile(filepath.Join(badRepo.Root, repoConfigFile), []byte(`{"reviewSkill":"yes"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(badRepo, Options{Executable: exe, Version: "v0.1.0"}); err == nil {
		t.Errorf("non-boolean reviewSkill did not fail init")
	}
}

func TestInitValidatesInjectedVersionBeforeWiring(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"1.2.3", "v01.2.3", "v0.1.0+build", "v0.1", "main"} {
		_, err := Init(repo, Options{Executable: exe, Version: bad})
		if err == nil {
			t.Errorf("Init with version %q = nil error, want invalid product version", bad)
			continue
		}
		if !strings.Contains(err.Error(), "invalid product version") {
			t.Errorf("Init with version %q error = %q, want invalid product version", bad, err)
		}
		if strings.Contains(err.Error(), bad) {
			t.Errorf("Init with version %q error echoes input: %q", bad, err)
		}
	}
	if _, ok := readSkill(t, repo.Root, skill.Targets()[0].RelativePath); ok {
		t.Error("invalid version still installed a review skill")
	}
	if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(err) {
		t.Errorf("invalid version still wrote .promptpacket.json (err=%v)", err)
	}

	res, err := Init(repo, Options{Executable: exe, Version: "dev", AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("Init with dev version: %v", err)
	}
	if !res.ReviewSkillEnabled || res.ReviewSkillVersion != "dev" {
		t.Errorf("dev init result = enabled %v version %q, want enabled dev", res.ReviewSkillEnabled, res.ReviewSkillVersion)
	}
	if data, ok := readSkill(t, repo.Root, skill.Targets()[0].RelativePath); !ok || !skill.ContentMatchesSkill(skill.Targets()[0].Skill, data, "dev") {
		t.Errorf("dev init did not install a dev-stamped skill (ok=%v)", ok)
	}
}

func TestInitDryRunPlansConfigAndSkillWithoutWriting(t *testing.T) {
	repo := newTempRepo(t)
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", DryRun: true, AcceptPublicRepo: acceptFor(repo)})
	if err != nil {
		t.Fatalf("dry-run Init: %v", err)
	}
	joined := strings.Join(res.Actions, "\n")
	if !strings.Contains(joined, "write .promptpacket.json (reviewSkill: true)") {
		t.Errorf("dry-run missing config action: %v", res.Actions)
	}
	if !strings.Contains(joined, "install skill promptpacket-review (version v0.1.0)") {
		t.Errorf("dry-run missing skill action: %v", res.Actions)
	}
	if !strings.Contains(joined, "install skill promptpacket-decision-miner (version v0.1.0)") {
		t.Errorf("dry-run missing decision miner install action: %v", res.Actions)
	}
	if !strings.Contains(joined, "install skill promptpacket-friction-map (version v0.1.0)") {
		t.Errorf("dry-run missing friction map install action: %v", res.Actions)
	}
	if !strings.Contains(joined, "install skill promptpacket-onboarding-tour (version v0.1.0)") {
		t.Errorf("dry-run missing onboarding tour install action: %v", res.Actions)
	}
	installActions := 0
	for _, action := range res.Actions {
		if strings.Contains(action, "install skill ") {
			installActions++
		}
	}
	if installActions != len(skill.Targets()) || installActions != 15 {
		t.Errorf("dry-run skill install actions = %d, want %d (5 skills x 3 harnesses)", installActions, len(skill.Targets()))
	}
	for _, s := range skill.Skills {
		if !strings.Contains(joined, "install skill "+s.Name+" (version v0.1.0)") {
			t.Errorf("dry-run missing %s install action: %v", s.Name, res.Actions)
		}
	}
	if _, ok := readSkill(t, repo.Root, skill.Targets()[0].RelativePath); ok {
		t.Errorf("dry-run wrote a skill file")
	}
	if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(err) {
		t.Errorf("dry-run wrote .promptpacket.json (err=%v)", err)
	}
}
