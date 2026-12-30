package setup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/skill"
)

func newUninstallFixture(t *testing.T) (repo gitutil.Repo, exe string, hooksDir string) {
	t.Helper()
	repo = newTempRepo(t)
	setupGitRun(t, repo.Root, "config", "user.name", "Test User")
	setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
	setupGitRun(t, repo.Root, "config", "commit.gpgsign", "false")
	bare := filepath.Join(t.TempDir(), "origin.git")
	setupGitRun(t, filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
	setupGitRun(t, repo.Root, "remote", "add", "origin", filepath.ToSlash(bare))
	exe = setupTestExe(t)
	hooksDir, err := repo.HooksDir()
	if err != nil {
		t.Fatalf("HooksDir: %v", err)
	}
	return repo, exe, hooksDir
}

func initUninstallFixture(t *testing.T, repo gitutil.Repo, exe string) {
	t.Helper()
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)}); err != nil {
		t.Fatalf("Init: %v", err)
	}
}

func joinedUninstallActions(res UninstallResult) string {
	return strings.Join(res.Actions, "\n")
}

func joinedUninstallWarnings(res UninstallResult) string {
	return strings.Join(res.Warnings, "\n")
}

func TestUninstallFullRestoreReportsAndPreservesNotes(t *testing.T) {
	repo, exe, hooksDir := newUninstallFixture(t)
	userCommitMsg := "#!/bin/sh\necho user commit-msg\n"
	userPostCommit := "#!/bin/sh\necho user post-commit\n"
	commitMsgPath := filepath.Join(hooksDir, "commit-msg")
	postCommitPath := filepath.Join(hooksDir, "post-commit")
	if err := os.WriteFile(commitMsgPath, []byte(userCommitMsg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(commitMsgPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(postCommitPath, []byte(userPostCommit), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(postCommitPath, 0o750); err != nil {
		t.Fatal(err)
	}
	beforeCommitMsgMode := 0o755
	beforePostCommitMode := os.FileMode(0o750)
	if runtime.GOOS == "windows" {
		beforeCommitMsgMode = 0
		beforePostCommitMode = 0
	} else {
		info, err := os.Stat(commitMsgPath)
		if err != nil {
			t.Fatal(err)
		}
		beforeCommitMsgMode = int(info.Mode().Perm())
		info, err = os.Stat(postCommitPath)
		if err != nil {
			t.Fatal(err)
		}
		beforePostCommitMode = info.Mode().Perm()
	}

	setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "Base before init")
	initUninstallFixture(t, repo, exe)
	head := setupGitRun(t, repo.Root, "rev-parse", "HEAD")
	noteBody := []byte(`{"entries":[]}` + "\n")
	if err := repo.WriteNote(notesRef, head, noteBody); err != nil {
		t.Fatalf("WriteNote: %v", err)
	}
	if ok, err := repo.NotesRefExists(notesRef); err != nil || !ok {
		t.Fatalf("notes ref not created: ok=%v err=%v", ok, err)
	}

	res, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	if res.NotesRefPreserved != true || res.NotesRefDeleted {
		t.Errorf("notes fields = preserved %v deleted %v, want preserved true deleted false", res.NotesRefPreserved, res.NotesRefDeleted)
	}
	actions := joinedUninstallActions(res)
	for _, want := range []string{
		"remove managed commit-msg hook shim",
		"restore preserved pre-existing commit-msg hook",
		"remove managed post-commit hook shim",
		"restore preserved pre-existing post-commit hook",
		"remove managed pre-push hook shim",
		"remove managed skill at .opencode/skills/promptpacket-review/SKILL.md",
		"remove empty skill directory at .opencode/skills/promptpacket-review",
		"remove managed skill at .opencode/skills/promptpacket-skill-miner/SKILL.md",
		"remove empty skill directory at .opencode/skills/promptpacket-skill-miner",
		"remove managed skill at .opencode/skills/promptpacket-decision-miner/SKILL.md",
		"remove empty skill directory at .opencode/skills/promptpacket-decision-miner",
		"remove managed skill at .opencode/skills/promptpacket-friction-map/SKILL.md",
		"remove empty skill directory at .opencode/skills/promptpacket-friction-map",
		"remove managed skill at .opencode/skills/promptpacket-onboarding-tour/SKILL.md",
		"remove empty skill directory at .opencode/skills/promptpacket-onboarding-tour",
		"remove committed .promptpacket.json",
		"remove canonical notes fetch refspec from remote.origin.fetch",
		"remove refs/notes/promptpacket from notes.rewriteRef",
		"remove notes.rewriteMode concatenate",
	} {
		if !strings.Contains(actions, want) {
			t.Errorf("uninstall actions missing %q:\n%s", want, actions)
		}
	}

	// Hook slot restored to original bytes and executable mode; backup moved.
	restoredCommitMsg, err := os.ReadFile(commitMsgPath)
	if err != nil || string(restoredCommitMsg) != userCommitMsg {
		t.Errorf("restored commit-msg = %q (err=%v), want original user hook", restoredCommitMsg, err)
	}
	restoredPostCommit, err := os.ReadFile(postCommitPath)
	if err != nil || string(restoredPostCommit) != userPostCommit {
		t.Errorf("restored post-commit = %q (err=%v), want original user hook", restoredPostCommit, err)
	}
	if info, err := os.Stat(commitMsgPath); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && int(info.Mode().Perm()) != beforeCommitMsgMode {
		t.Errorf("commit-msg mode = %o, want %o", info.Mode().Perm(), beforeCommitMsgMode)
	}
	if info, err := os.Stat(postCommitPath); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != beforePostCommitMode {
		t.Errorf("post-commit mode = %o, want %o", info.Mode().Perm(), beforePostCommitMode)
	}
	for _, name := range []string{"commit-msg.pre-promptpacket", "post-commit.pre-promptpacket", "pre-push"} {
		if _, err := os.Stat(filepath.Join(hooksDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should not exist after uninstall (err=%v)", name, err)
		}
	}

	// Skill files and their now-empty managed directories are removed.
	for _, h := range skill.Targets() {
		target := filepath.Join(repo.Root, filepath.FromSlash(h.RelativePath))
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("review skill %s still present after uninstall (err=%v)", h.RelativePath, err)
		}
		if _, err := os.Stat(filepath.Dir(target)); !os.IsNotExist(err) {
			t.Errorf("empty review skill directory %s still present after uninstall (err=%v)", filepath.Dir(target), err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(err) {
		t.Errorf(".promptpacket.json should be removed when only init-managed fields existed (err=%v)", err)
	}

	// Per-clone notes wiring removed; other fetch refspecs preserved.
	fetchValues, err := repo.ConfigGetAll("remote.origin.fetch")
	if err != nil {
		t.Fatal(err)
	}
	hasHeads := false
	for _, v := range fetchValues {
		if strings.TrimSpace(v) == notesFetchRefspec {
			t.Errorf("canonical notes refspec still configured: %v", fetchValues)
		}
		if strings.TrimSpace(v) == "+refs/heads/*:refs/remotes/origin/*" {
			hasHeads = true
		}
	}
	if !hasHeads {
		t.Errorf("default heads fetch refspec lost: %v", fetchValues)
	}
	if vals, err := repo.ConfigGetAll("notes.rewriteRef"); err != nil || len(vals) != 0 {
		t.Errorf("notes.rewriteRef after uninstall = %v (err=%v), want unset", vals, err)
	}
	if mode := repo.ConfigGet("notes.rewriteMode"); mode != "" {
		t.Errorf("notes.rewriteMode after uninstall = %q, want unset", mode)
	}

	// Notes are never deleted by default.
	exists, err := repo.NotesRefExists(notesRef)
	if err != nil || !exists {
		t.Fatalf("notes ref deleted by default uninstall: exists=%v err=%v", exists, err)
	}
	gotNote, noteExists, err := repo.ReadNote(notesRef, head)
	if err != nil || !noteExists || string(gotNote) != string(noteBody) {
		t.Errorf("note changed/deleted by default uninstall: exists=%v err=%v body=%q", noteExists, err, gotNote)
	}

	// Idempotent already-clean rerun.
	again, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("second Uninstall: %v", err)
	}
	if len(again.Actions) != 0 || len(again.Warnings) != 0 {
		t.Errorf("second uninstall = actions %v warnings %v, want clean", again.Actions, again.Warnings)
	}
}

func TestUninstallPreservesForeignUnrecognizedAndConflictingHooks(t *testing.T) {
	t.Run("backup only restores when hook missing", func(t *testing.T) {
		repo, _, hooksDir := newUninstallFixture(t)
		original := "#!/bin/sh\necho restored from backup\n"
		backupPath := filepath.Join(hooksDir, "post-commit.pre-promptpacket")
		hookPath := filepath.Join(hooksDir, "post-commit")
		if err := os.WriteFile(backupPath, []byte(original), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(backupPath, 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, err := os.ReadFile(hookPath); err != nil || string(got) != original {
			t.Errorf("hook not restored from backup: %q err=%v", got, err)
		}
		if _, err := os.Stat(backupPath); !os.IsNotExist(err) {
			t.Errorf("backup still present after restore (err=%v)", err)
		}
		if !strings.Contains(joinedUninstallActions(res), "restore preserved pre-existing post-commit hook") {
			t.Errorf("restore action missing: %v", res.Actions)
		}
	})

	t.Run("foreign hook without backups left untouched", func(t *testing.T) {
		repo, _, hooksDir := newUninstallFixture(t)
		foreign := "#!/bin/sh\necho foreign hook\n"
		hooksDirPath := filepath.Join(hooksDir, "commit-msg")
		if err := os.WriteFile(hooksDirPath, []byte(foreign), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, _ := os.ReadFile(hooksDirPath); string(got) != foreign {
			t.Errorf("foreign hook modified: %q", got)
		}
		if len(res.Actions) != 0 || len(res.Warnings) != 0 {
			t.Errorf("foreign hook uninstall = actions %v warnings %v", res.Actions, res.Warnings)
		}
	})

	t.Run("foreign hook slot blocks restore and preserves backup with warning", func(t *testing.T) {
		repo, _, hooksDir := newUninstallFixture(t)
		foreign := "#!/bin/sh\necho custom hook\n"
		backup := "#!/bin/sh\necho original preserved hook\n"
		hookPath := filepath.Join(hooksDir, "post-commit")
		backupPath := filepath.Join(hooksDir, "post-commit.pre-promptpacket")
		if err := os.WriteFile(hookPath, []byte(foreign), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(backupPath, []byte(backup), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, _ := os.ReadFile(hookPath); string(got) != foreign {
			t.Errorf("occupied hook overwritten: %q", got)
		}
		if got, err := os.ReadFile(backupPath); err != nil || string(got) != backup {
			t.Errorf("backup changed: %q err=%v", got, err)
		}
		warn := joinedUninstallWarnings(res)
		if !strings.Contains(warn, "not a promptpacket-managed shim") || !strings.Contains(warn, "not restored") {
			t.Errorf("warning does not explain occupied slot/backup preservation: %q", warn)
		}
		if len(res.Actions) != 0 {
			t.Errorf("actions = %v, want none", res.Actions)
		}
	})

	t.Run("unrecognized sentinel hook content preserved with warning", func(t *testing.T) {
		repo, exe, hooksDir := newUninstallFixture(t)
		initUninstallFixture(t, repo, exe)
		hookPath := filepath.Join(hooksDir, "commit-msg")
		original, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(string(original), "#!/bin/sh", "#!/bin/bash", 1)
		if err := os.WriteFile(hookPath, []byte(edited), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, _ := os.ReadFile(hookPath); string(got) != edited {
			t.Errorf("unrecognized hook content modified")
		}
		if !strings.Contains(joinedUninstallWarnings(res), "looks promptpacket-related but is not a structurally recognized managed shim") {
			t.Errorf("missing unrecognized-hook warning: %v", res.Warnings)
		}
	})

	t.Run("restored user hook mentioning sentinel prose is clean on rerun", func(t *testing.T) {
		repo, exe, hooksDir := newUninstallFixture(t)
		userHook := "#!/bin/sh\n# A user hook mentioning # promptpacket-managed-hook in prose.\nexit 0\n"
		hookPath := filepath.Join(hooksDir, "commit-msg")
		if err := os.WriteFile(hookPath, []byte(userHook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(hookPath, 0o755); err != nil {
			t.Fatal(err)
		}
		initUninstallFixture(t, repo, exe)
		if _, err := Uninstall(repo, UninstallOptions{}); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, _ := os.ReadFile(hookPath); string(got) != userHook {
			t.Fatalf("restored hook = %q, want prose user hook", got)
		}
		again, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("second Uninstall: %v", err)
		}
		if len(again.Actions) != 0 || len(again.Warnings) != 0 {
			t.Errorf("rerun after restoring prose user hook = actions %v warnings %v, want clean", again.Actions, again.Warnings)
		}
	})

	t.Run("multiple backups restore canonical and warn about extras", func(t *testing.T) {
		repo, exe, hooksDir := newUninstallFixture(t)
		userHook := "#!/bin/sh\necho original pre-existing hook\n"
		hookPath := filepath.Join(hooksDir, "commit-msg")
		if err := os.WriteFile(hookPath, []byte(userHook), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(hookPath, 0o755); err != nil {
			t.Fatal(err)
		}
		initUninstallFixture(t, repo, exe)
		extraBackup := filepath.Join(hooksDir, "commit-msg.pre-promptpacket.2")
		if err := os.WriteFile(extraBackup, []byte("#!/bin/sh\necho extra\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if got, _ := os.ReadFile(hookPath); string(got) != userHook {
			t.Errorf("canonical backup not restored: %q", got)
		}
		if _, err := os.Stat(extraBackup); err != nil {
			t.Errorf("extra backup was removed: %v", err)
		}
		if !strings.Contains(joinedUninstallWarnings(res), "multiple preserved pre-existing hook backups") {
			t.Errorf("missing multiple-backup warning: %v", res.Warnings)
		}
	})
}

func TestUninstallPreservesModifiedAndUnmanagedSkills(t *testing.T) {
	repo, exe, _ := newUninstallFixture(t)
	initUninstallFixture(t, repo, exe)
	modifiedPath := filepath.Join(repo.Root, filepath.FromSlash(skill.Targets()[0].RelativePath))
	modified, err := os.ReadFile(modifiedPath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(modified), "## Prompt/model table", "## My local notes", 1)
	if err := os.WriteFile(modifiedPath, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	unmanagedPath := filepath.Join(repo.Root, filepath.FromSlash(skill.Targets()[1].RelativePath))
	unmanaged := "hand-written skill\n"
	if err := os.WriteFile(unmanagedPath, []byte(unmanaged), 0o644); err != nil {
		t.Fatal(err)
	}
	unmodifiedTarget := filepath.Join(repo.Root, filepath.FromSlash(skill.Targets()[2].RelativePath))

	res, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if got, _ := os.ReadFile(modifiedPath); string(got) != edited {
		t.Errorf("locally modified managed skill was altered/removed")
	}
	if got, _ := os.ReadFile(unmanagedPath); string(got) != unmanaged {
		t.Errorf("unmanaged skill was altered/removed")
	}
	if _, err := os.Stat(unmodifiedTarget); !os.IsNotExist(err) {
		t.Errorf("unmodified managed skill was not removed (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Dir(unmodifiedTarget)); !os.IsNotExist(err) {
		t.Errorf("empty managed skill directory was not removed (err=%v)", err)
	}
	warn := joinedUninstallWarnings(res)
	for _, want := range []string{"has local modifications or an invalid managed header; left untouched", "is not a promptpacket-managed skill; left untouched"} {
		if !strings.Contains(warn, want) {
			t.Errorf("skill warnings missing %q: %v", want, res.Warnings)
		}
	}
	actions := joinedUninstallActions(res)
	if !strings.Contains(actions, "remove managed skill at "+skill.Targets()[2].RelativePath) {
		t.Errorf("action missing unmodified skill removal: %v", res.Actions)
	}
	if strings.Contains(actions, skill.Targets()[0].RelativePath) || strings.Contains(actions, skill.Targets()[1].RelativePath) {
		t.Errorf("actions claim removal of preserved skills: %v", res.Actions)
	}
}

func TestRepoLooksInstalledDetectsRemainingMiningSkillAndUninstallCleans(t *testing.T) {
	repo, _, _ := newUninstallFixture(t)
	var minerTarget skill.Target
	for _, target := range skill.Targets() {
		if target.Skill == skill.SkillMinerName && target.Harness == "opencode" {
			minerTarget = target
			break
		}
	}
	if minerTarget.RelativePath == "" {
		t.Fatal("missing skill-miner opencode target")
	}
	targetPath := filepath.Join(repo.Root, filepath.FromSlash(minerTarget.RelativePath))
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetPath, skill.RenderSkill(skill.SkillMinerName, "v0.1.0"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !repoLooksInstalled(repo) {
		t.Errorf("single unmodified managed mining skill file was not treated as an installed artifact")
	}
	res, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings for unmodified managed mining skill: %v", res.Warnings)
	}
	actions := joinedUninstallActions(res)
	if !strings.Contains(actions, "remove managed skill at "+minerTarget.RelativePath) {
		t.Errorf("actions missing mining skill removal: %v", res.Actions)
	}
	if !strings.Contains(actions, "remove empty skill directory at "+filepath.ToSlash(filepath.Dir(filepath.FromSlash(minerTarget.RelativePath)))) {
		t.Errorf("actions missing empty mining skill directory removal: %v", res.Actions)
	}
	if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
		t.Errorf("mining skill still present (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Dir(targetPath)); !os.IsNotExist(err) {
		t.Errorf("empty mining skill directory still present (err=%v)", err)
	}
	if repoLooksInstalled(repo) {
		t.Errorf("repo still reports installed after removing the only managed mining skill")
	}
}

func TestUninstallRepoConfigPreservesUnrelatedFieldsAndHandlesMalformed(t *testing.T) {
	t.Run("preserves unrelated fields", func(t *testing.T) {
		repo, _, _ := newUninstallFixture(t)
		cfgPath := filepath.Join(repo.Root, repoConfigFile)
		ackRisk, _ := json.Marshal(PublicRepoRiskStatement)
		body := `{
  "version": "0.2.0",
  "ecosystem": "config",
  "harnesses": ["opencode", "copilot"],
  "reviewSkill": true,
  "publicRepoAcknowledgment": {"acknowledged": true, "repository": "` + filepath.Base(repo.Root) + `", "risk": ` + string(ackRisk) + `},
  "orgRules": {"source": "https://example.invalid/rules.git", "path": "rules.json", "commit": "` + strings.Repeat("a", 40) + `", "sha256": "sha256:` + strings.Repeat("b", 64) + `"},
  "orgPolicy": {"source": "https://example.invalid/policy.git", "path": "policy.json", "commit": "` + strings.Repeat("c", 40) + `", "sha256": "sha256:` + strings.Repeat("d", 64) + `"},
  "settings": {"hookTimeoutSeconds": 8},
  "customField": {"nested": [1, 2, 3]}
}`
		if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("unexpected warnings: %v", res.Warnings)
		}
		data, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("config removed despite unrelated fields: %v", err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("rewritten config invalid: %v\n%s", err, data)
		}
		if _, ok := got["reviewSkill"]; ok {
			t.Error("reviewSkill not removed")
		}
		if _, ok := got[publicRepoAckField]; ok {
			t.Error("publicRepoAcknowledgment not removed")
		}
		for _, keep := range []string{"version", "ecosystem", "harnesses", "orgRules", "orgPolicy", "settings", "customField"} {
			if _, ok := got[keep]; !ok {
				t.Errorf("unrelated field %q lost:\n%s", keep, data)
			}
		}
		var generic map[string]any
		if err := json.Unmarshal(data, &generic); err != nil {
			t.Fatal(err)
		}
		if generic["version"] != "0.2.0" || generic["ecosystem"] != "config" {
			t.Errorf("unrelated values changed: %s", data)
		}
		if settings, ok := generic["settings"].(map[string]any); !ok || settings["hookTimeoutSeconds"] != float64(8) {
			t.Errorf("settings changed/lost: %s", data)
		}
		if !strings.Contains(joinedUninstallActions(res), "remove init-managed field(s) reviewSkill, publicRepoAcknowledgment from committed .promptpacket.json (preserving other fields)") {
			t.Errorf("action does not report managed field removal: %v", res.Actions)
		}
	})

	t.Run("malformed config and managed fields are left untouched with value-free warnings", func(t *testing.T) {
		cases := []struct {
			name     string
			body     string
			warnPart string
		}{
			{name: "invalid json", body: `{"secret":"SENTINEL-UNINSTALL-SECRET",`, warnPart: "not a valid JSON object"},
			{name: "non-object", body: `["SENTINEL-UNINSTALL-SECRET"]`, warnPart: "not a valid JSON object"},
			{name: "malformed reviewSkill", body: `{"reviewSkill":"yes"}`, warnPart: "malformed reviewSkill"},
			{name: "malformed acknowledgment", body: `{"publicRepoAcknowledgment":{"acknowledged":false}}`, warnPart: "malformed publicRepoAcknowledgment"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo, _, _ := newUninstallFixture(t)
				cfgPath := filepath.Join(repo.Root, repoConfigFile)
				if err := os.WriteFile(cfgPath, []byte(tc.body), 0o644); err != nil {
					t.Fatal(err)
				}
				res, err := Uninstall(repo, UninstallOptions{})
				if err != nil {
					t.Fatalf("Uninstall: %v", err)
				}
				if len(res.Actions) != 0 {
					t.Errorf("malformed config still produced actions: %v", res.Actions)
				}
				warn := joinedUninstallWarnings(res)
				if !strings.Contains(warn, tc.warnPart) {
					t.Errorf("warning missing %q: %v", tc.warnPart, res.Warnings)
				}
				if strings.Contains(warn, "SENTINEL-UNINSTALL-SECRET") {
					t.Errorf("warning echoed untrusted config content: %v", res.Warnings)
				}
				if got, err := os.ReadFile(cfgPath); err != nil || string(got) != tc.body {
					t.Errorf("malformed config was modified/removed: %q err=%v", got, err)
				}
			})
		}
	})

	t.Run("empty object without managed fields left untouched", func(t *testing.T) {
		repo, _, _ := newUninstallFixture(t)
		cfgPath := filepath.Join(repo.Root, repoConfigFile)
		if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := Uninstall(repo, UninstallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Actions) != 0 || len(res.Warnings) != 0 {
			t.Errorf("empty object produced actions/warnings: %v %v", res.Actions, res.Warnings)
		}
		if got, err := os.ReadFile(cfgPath); err != nil || string(got) != "{}\n" {
			t.Errorf("empty config changed: %q err=%v", got, err)
		}
	})
}

func TestUninstallDryRunMakesNoWrites(t *testing.T) {
	repo, exe, hooksDir := newUninstallFixture(t)
	userHook := "#!/bin/sh\necho pre-existing\n"
	hookPath := filepath.Join(hooksDir, "post-commit")
	if err := os.WriteFile(hookPath, []byte(userHook), 0o755); err != nil {
		t.Fatal(err)
	}
	setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "Base")
	initUninstallFixture(t, repo, exe)
	head := setupGitRun(t, repo.Root, "rev-parse", "HEAD")
	if err := repo.WriteNote(notesRef, head, []byte(`{"entries":[]}`+"\n")); err != nil {
		t.Fatal(err)
	}

	snapshotConfig := setupGitRun(t, repo.Root, "config", "--local", "--list")
	snapshotHooks := setupGitRun(t, repo.Root, "for-each-ref", "refs/notes")
	type fileSnap struct {
		content string
		exists  bool
		mode    os.FileMode
	}
	paths := []string{
		hookPath,
		filepath.Join(hooksDir, "post-commit.pre-promptpacket"),
		filepath.Join(hooksDir, "commit-msg"),
		filepath.Join(repo.Root, repoConfigFile),
	}
	for _, h := range skill.Targets() {
		paths = append(paths, filepath.Join(repo.Root, filepath.FromSlash(h.RelativePath)))
	}
	snap := map[string]fileSnap{}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				snap[p] = fileSnap{}
				continue
			}
			t.Fatal(err)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		snap[p] = fileSnap{content: string(data), exists: true, mode: info.Mode().Perm()}
	}

	res, err := Uninstall(repo, UninstallOptions{DryRun: true, DeleteNotes: true})
	if err != nil {
		t.Fatalf("dry-run Uninstall: %v", err)
	}
	if len(res.Actions) == 0 {
		t.Fatal("dry-run planned no actions")
	}
	if res.NotesRefDeleted || !res.NotesRefPreserved {
		t.Errorf("dry-run notes fields = deleted %v preserved %v", res.NotesRefDeleted, res.NotesRefPreserved)
	}
	if !strings.Contains(joinedUninstallActions(res), "delete local notes ref refs/notes/promptpacket") {
		t.Errorf("dry-run --delete-notes missing planned deletion: %v", res.Actions)
	}
	if len(res.Warnings) == 0 || !strings.Contains(joinedUninstallWarnings(res), "resurrect") {
		t.Errorf("dry-run --delete-notes missing caveat warning: %v", res.Warnings)
	}
	for _, want := range []string{"dry run", "would be deleted locally only", "no deletion is performed in a dry run"} {
		if !strings.Contains(joinedUninstallWarnings(res), want) {
			t.Errorf("dry-run --delete-notes warning missing %q: %v", want, res.Warnings)
		}
	}
	if strings.Contains(joinedUninstallWarnings(res), "is deleted locally") {
		t.Errorf("dry-run --delete-notes warning uses live deletion tense: %v", res.Warnings)
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if !snap[p].exists {
			if !os.IsNotExist(err) {
				t.Errorf("dry-run created %s", p)
			}
			continue
		}
		if err != nil {
			t.Errorf("dry-run removed %s: %v", p, err)
			continue
		}
		data, _ := os.ReadFile(p)
		if string(data) != snap[p].content || info.Mode().Perm() != snap[p].mode {
			t.Errorf("dry-run changed %s", p)
		}
	}
	if got := setupGitRun(t, repo.Root, "config", "--local", "--list"); got != snapshotConfig {
		t.Errorf("dry-run changed git config:\nbefore:\n%s\nafter:\n%s", snapshotConfig, got)
	}
	if got := setupGitRun(t, repo.Root, "for-each-ref", "refs/notes"); got != snapshotHooks {
		t.Errorf("dry-run changed notes refs: before=%q after=%q", snapshotHooks, got)
	}

	// Actual run applies and deletes the local notes ref only when requested.
	actual, err := Uninstall(repo, UninstallOptions{DeleteNotes: true})
	if err != nil {
		t.Fatalf("actual Uninstall: %v", err)
	}
	if !actual.NotesRefDeleted || actual.NotesRefPreserved {
		t.Errorf("actual --delete-notes fields = deleted %v preserved %v", actual.NotesRefDeleted, actual.NotesRefPreserved)
	}
	if exists, err := repo.NotesRefExists(notesRef); err != nil || exists {
		t.Errorf("notes ref not deleted with explicit opt-in: exists=%v err=%v", exists, err)
	}
}

func TestUninstallNotesPreservedByDefaultDeletedOnlyWithExplicitOptIn(t *testing.T) {
	repo, exe, _ := newUninstallFixture(t)
	setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "Base")
	initUninstallFixture(t, repo, exe)
	head := setupGitRun(t, repo.Root, "rev-parse", "HEAD")
	noteBody := []byte(`{"entries":[]}` + "\n")
	if err := repo.WriteNote(notesRef, head, noteBody); err != nil {
		t.Fatal(err)
	}
	if _, err := Uninstall(repo, UninstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if exists, _ := repo.NotesRefExists(notesRef); !exists {
		t.Fatal("default uninstall deleted notes ref")
	}

	// Explicit opt-in plans/deletes only the local ref with loud caveats.
	dry, err := Uninstall(repo, UninstallOptions{DryRun: true, DeleteNotes: true})
	if err != nil {
		t.Fatalf("dry-run delete notes: %v", err)
	}
	if exists, _ := repo.NotesRefExists(notesRef); !exists {
		t.Fatal("dry-run --delete-notes deleted notes ref")
	}
	if !strings.Contains(joinedUninstallActions(dry), "delete local notes ref") {
		t.Errorf("dry-run missing planned delete action: %v", dry.Actions)
	}
	caveat := joinedUninstallWarnings(dry)
	for _, want := range []string{"no network", "Other clones and remotes may retain notes", "resurrect", "without PromptPacket trailers", "manual and out of scope", "dry run", "would be deleted locally only", "no deletion is performed in a dry run"} {
		if !strings.Contains(caveat, want) {
			t.Errorf("delete-notes caveat missing %q: %v", want, dry.Warnings)
		}
	}
	if strings.Contains(caveat, "is deleted locally") {
		t.Errorf("dry-run caveat uses live deletion tense: %v", dry.Warnings)
	}

	del, err := Uninstall(repo, UninstallOptions{DeleteNotes: true})
	if err != nil {
		t.Fatalf("delete notes: %v", err)
	}
	if !del.NotesRefExists || !del.NotesRefDeleted || del.NotesRefPreserved {
		t.Errorf("delete notes fields = exists %v deleted %v preserved %v", del.NotesRefExists, del.NotesRefDeleted, del.NotesRefPreserved)
	}
	if exists, _ := repo.NotesRefExists(notesRef); exists {
		t.Error("notes ref still exists after explicit --delete-notes")
	}
	if !strings.Contains(joinedUninstallWarnings(del), "resurrect") || !strings.Contains(joinedUninstallWarnings(del), "is deleted locally") {
		t.Errorf("delete-note warning missing live caveat wording: %v", del.Warnings)
	}

	// Deleting again is idempotent (nothing to delete).
	again, err := Uninstall(repo, UninstallOptions{DeleteNotes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Actions) != 0 {
		t.Errorf("second --delete-notes actions = %v, want none", again.Actions)
	}
	if again.NotesRefExists || again.NotesRefDeleted {
		t.Errorf("second --delete-notes fields = exists %v deleted %v", again.NotesRefExists, again.NotesRefDeleted)
	}
	againWarn := joinedUninstallWarnings(again)
	for _, want := range []string{"not present", "nothing is deleted"} {
		if !strings.Contains(againWarn, want) {
			t.Errorf("repeat live --delete-notes warning missing %q: %v", want, again.Warnings)
		}
	}
	if strings.Contains(againWarn, "is deleted locally") {
		t.Errorf("repeat live --delete-notes warning falsely says ref is deleted: %v", again.Warnings)
	}

	// Dry-run after deletion must say nothing would be deleted, with no action.
	dryAbsent, err := Uninstall(repo, UninstallOptions{DryRun: true, DeleteNotes: true})
	if err != nil {
		t.Fatal(err)
	}
	if dryAbsent.NotesRefExists || len(dryAbsent.Actions) != 0 {
		t.Errorf("dry-run absent notes ref = exists %v actions %v, want absent no actions", dryAbsent.NotesRefExists, dryAbsent.Actions)
	}
	dryAbsentWarn := joinedUninstallWarnings(dryAbsent)
	for _, want := range []string{"dry run", "not present", "nothing that would be deleted", "no deletion is performed in a dry run"} {
		if !strings.Contains(dryAbsentWarn, want) {
			t.Errorf("dry-run absent notes warning missing %q: %v", want, dryAbsent.Warnings)
		}
	}
	if strings.Contains(dryAbsentWarn, "is deleted locally") {
		t.Errorf("dry-run absent warning uses live deletion tense: %v", dryAbsent.Warnings)
	}
}

func TestUninstallUnrelatedGitConfigAndRewriteCustomValuesPreserved(t *testing.T) {
	repo, _, _ := newUninstallFixture(t)
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.origin.fetch", notesFetchRefspec)
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")
	setupGitRun(t, repo.Root, "config", "--local", "--add", "notes.rewriteRef", notesRef)
	setupGitRun(t, repo.Root, "config", "--local", "--add", "notes.rewriteRef", "refs/notes/custom")
	setupGitRun(t, repo.Root, "config", "--local", "notes.rewriteMode", "overwrite")
	setupGitRun(t, repo.Root, "config", "--local", "promptpacket.excludeConversation", "opencode/ses_keep")
	setupGitRun(t, repo.Root, "config", "--local", "custom.section.key", "keep-me")

	// A second remote with the canonical refspec also gets cleaned.
	bare2 := filepath.Join(t.TempDir(), "upstream.git")
	setupGitRun(t, filepath.Dir(bare2), "init", "-q", "--bare", "-b", "main", bare2)
	setupGitRun(t, repo.Root, "remote", "add", "upstream", filepath.ToSlash(bare2))
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.upstream.fetch", notesFetchRefspec)
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.upstream.fetch", "+refs/heads/*:refs/remotes/upstream/*")

	res, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", res.Warnings)
	}
	values, _ := repo.ConfigGetAll("remote.origin.fetch")
	foundWildcard := false
	for _, v := range values {
		if strings.TrimSpace(v) == notesFetchRefspec {
			t.Errorf("canonical refspec remains on origin: %v", values)
		}
		if strings.TrimSpace(v) == "+refs/notes/*:refs/notes/*" {
			foundWildcard = true
		}
	}
	if !foundWildcard {
		t.Errorf("wildcard notes fetch refspec lost: %v", values)
	}
	upstreamValues, _ := repo.ConfigGetAll("remote.upstream.fetch")
	for _, v := range upstreamValues {
		if strings.TrimSpace(v) == notesFetchRefspec {
			t.Errorf("canonical refspec remains on upstream: %v", upstreamValues)
		}
	}
	if len(upstreamValues) == 0 {
		t.Errorf("unrelated upstream refspec lost")
	}
	rewriteRefs, _ := repo.ConfigGetAll("notes.rewriteRef")
	if len(rewriteRefs) != 1 || strings.TrimSpace(rewriteRefs[0]) != "refs/notes/custom" {
		t.Errorf("custom notes.rewriteRef lost or ours retained: %v", rewriteRefs)
	}
	if mode := repo.ConfigGet("notes.rewriteMode"); mode != "overwrite" {
		t.Errorf("custom notes.rewriteMode clobbered: %q, want overwrite", mode)
	}
	if got := repo.ConfigGet("promptpacket.excludeConversation"); got != "opencode/ses_keep" {
		t.Errorf("unrelated promptpacket config lost: %q", got)
	}
	if got := repo.ConfigGet("custom.section.key"); got != "keep-me" {
		t.Errorf("unrelated custom config lost: %q", got)
	}
	actions := joinedUninstallActions(res)
	if strings.Contains(actions, "notes.rewriteMode") {
		t.Errorf("uninstall reported changing custom rewriteMode: %v", res.Actions)
	}
	if !strings.Contains(actions, "notes.rewriteRef") {
		t.Errorf("uninstall did not report rewriteRef cleanup: %v", res.Actions)
	}

	// A conflicting non-canonical notes mapping is left untouched with a warning.
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.origin.fetch", "refs/notes/promptpacket:refs/notes/alias")
	res2, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(joinedUninstallWarnings(res2), "non-canonical fetch refspec naming refs/notes/promptpacket") {
		t.Errorf("missing non-canonical notes refspec warning: %v", res2.Warnings)
	}
	values, _ = repo.ConfigGetAll("remote.origin.fetch")
	seenConflict := false
	for _, v := range values {
		if strings.TrimSpace(v) == "refs/notes/promptpacket:refs/notes/alias" {
			seenConflict = true
		}
	}
	if !seenConflict {
		t.Errorf("non-canonical notes mapping was removed (must only remove init canonical): %v", values)
	}
}

func TestUninstallRespectsCoreHooksPath(t *testing.T) {
	repo, exe, _ := newUninstallFixture(t)
	customDir := filepath.Join(t.TempDir(), "custom-hooks")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	setupGitRun(t, repo.Root, "config", "--local", "core.hooksPath", filepath.ToSlash(customDir))
	userHook := "#!/bin/sh\necho custom hooksPath pre-existing\n"
	hookPath := filepath.Join(customDir, "commit-msg")
	if err := os.WriteFile(hookPath, []byte(userHook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hookPath, 0o755); err != nil {
		t.Fatal(err)
	}
	initUninstallFixture(t, repo, exe)
	if _, err := os.Stat(filepath.Join(customDir, "post-commit")); err != nil {
		t.Fatalf("init did not install hook under core.hooksPath: %v", err)
	}
	defaultHooksDir, err := repo.HooksDir()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(defaultHooksDir) {
		t.Fatalf("HooksDir = %s, want an absolute resolved path", defaultHooksDir)
	}
	// Compare directory identity rather than raw path strings: Windows CI temp
	// directories can be returned by t.TempDir as an 8.3 short path (for
	// example RUNNER~1) while Git resolves core.hooksPath to the long path;
	// symlinks and case-only differences are also path aliases of the same
	// directory. os.SameFile matches the resolved directory identity.
	defaultInfo, err := os.Stat(filepath.Clean(defaultHooksDir))
	if err != nil {
		t.Fatalf("stat HooksDir %s: %v", defaultHooksDir, err)
	}
	customInfo, err := os.Stat(filepath.Clean(customDir))
	if err != nil {
		t.Fatalf("stat core.hooksPath %s: %v", customDir, err)
	}
	if !os.SameFile(defaultInfo, customInfo) {
		t.Fatalf("HooksDir = %s resolves to a different directory than core.hooksPath %s", defaultHooksDir, customDir)
	}
	res, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if got, _ := os.ReadFile(hookPath); string(got) != userHook {
		t.Errorf("core.hooksPath pre-existing hook not restored: %q", got)
	}
	for _, name := range []string{"post-commit", "pre-push"} {
		if _, err := os.Stat(filepath.Join(customDir, name)); !os.IsNotExist(err) {
			t.Errorf("hook %s not removed from core.hooksPath dir (err=%v)", name, err)
		}
	}
	if !strings.Contains(joinedUninstallActions(res), "remove managed skill") {
		t.Errorf("skill removal missing from actions: %v", res.Actions)
	}
}

func TestUninstallInLinkedWorktreeCleansSharedHooksAndConfig(t *testing.T) {
	repo, exe, hooksDir := newUninstallFixture(t)
	setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "Base")
	initUninstallFixture(t, repo, exe)
	wtDir := filepath.Join(t.TempDir(), "linked-wt")
	setupGitRun(t, repo.Root, "worktree", "add", "-q", wtDir, "-b", "wt-branch")
	wtRepo, err := gitutil.Discover(wtDir)
	if err != nil {
		t.Fatalf("Discover worktree: %v", err)
	}
	res, err := Uninstall(wtRepo, UninstallOptions{})
	if err != nil {
		t.Fatalf("Uninstall from linked worktree: %v", err)
	}
	for _, name := range []string{"commit-msg", "post-commit", "pre-push"} {
		if _, err := os.Stat(filepath.Join(hooksDir, name)); !os.IsNotExist(err) {
			t.Errorf("shared hook %s not removed when uninstalling from linked worktree (err=%v)", name, err)
		}
	}
	values, _ := repo.ConfigGetAll("remote.origin.fetch")
	for _, v := range values {
		if strings.TrimSpace(v) == notesFetchRefspec {
			t.Errorf("shared notes refspec not removed from linked worktree: %v", values)
		}
	}
	if mode := repo.ConfigGet("notes.rewriteMode"); mode != "" {
		t.Errorf("shared notes.rewriteMode not removed: %q", mode)
	}
	if !strings.Contains(joinedUninstallActions(res), "remove managed commit-msg hook shim") {
		t.Errorf("worktree actions missing hook removal: %v", res.Actions)
	}
}

func TestDoctorCleanUninstalledStateAndStillDiagnosesBrokenInstalled(t *testing.T) {
	t.Run("healthy clean uninstalled state (private)", func(t *testing.T) {
		repo, exe, _ := newUninstallFixture(t)
		initUninstallFixture(t, repo, exe)
		if _, err := Uninstall(repo, UninstallOptions{}); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallHealthy || report.ExitCode != DoctorExitHealthy {
			t.Fatalf("doctor after clean uninstall = %q/%d, want healthy/0; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		hooks := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooks.Status != DoctorStatusOK || !strings.Contains(hooks.Summary, "not installed") || hooks.Fix != "" || hooks.AutoFixable {
			t.Errorf("clean hooks check = %+v", hooks)
		}
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusOK || !strings.Contains(notes.Summary, "not wired") || notes.Fix != "" || notes.AutoFixable {
			t.Errorf("clean notes check = %+v", notes)
		}
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusOK || !strings.Contains(last.Summary, "not installed") || last.Fix != "" {
			t.Errorf("clean last-commit check = %+v", last)
		}
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusOK || !strings.Contains(vis.Summary, "no public-repo acknowledgment is required") {
			t.Errorf("clean visibility check = %+v", vis)
		}
		if len(report.Fixes) != 0 {
			t.Errorf("read-only clean doctor fixes = %v", report.Fixes)
		}

		// doctor --fix is unchanged and performs no repairs/writes in clean state.
		snapshotConfig := setupGitRun(t, repo.Root, "config", "--local", "--list")
		fixOpts := doctorPrivateOptions()
		fixOpts.Fix = true
		fixOpts.Executable = exe
		fixed := Doctor(repo, fixOpts)
		if len(fixed.Fixes) != 0 {
			t.Errorf("doctor --fix on clean uninstalled repo applied repairs: %+v", fixed.Fixes)
		}
		if fixed.Status != DoctorOverallHealthy {
			t.Errorf("doctor --fix clean state = %q, want healthy", fixed.Status)
		}
		if got := setupGitRun(t, repo.Root, "config", "--local", "--list"); got != snapshotConfig {
			t.Errorf("doctor --fix changed git config in clean state")
		}
	})

	t.Run("healthy clean uninstalled state on public/unknown visibility without ack", func(t *testing.T) {
		repo, exe, _ := newUninstallFixture(t)
		if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityUnknown), AcceptPublicRepo: acceptFor(repo)}); err != nil {
			t.Fatalf("Init public: %v", err)
		}
		if _, err := Uninstall(repo, UninstallOptions{}); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(err) {
			t.Errorf("public config file with only managed fields should be removed (err=%v)", err)
		}
		opts := DoctorOptions{VisibilityDetector: staticVisibility(VisibilityUnknown), binaryProbe: doctorTestProbe}
		report := Doctor(repo, opts)
		if report.Status != DoctorOverallHealthy || report.ExitCode != DoctorExitHealthy {
			t.Fatalf("doctor after clean public uninstall = %q/%d, want healthy/0; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusOK || !strings.Contains(vis.Summary, "no public-repo acknowledgment is required while uninstalled") {
			t.Errorf("clean public visibility check = %+v", vis)
		}
	})

	t.Run("healthy clean uninstalled state with preserved notes", func(t *testing.T) {
		repo, exe, _ := newUninstallFixture(t)
		body, err := logschema.EncodeContainer([]logschema.Entry{doctorEntry("e1", "synthetic preserved note prompt", 0)})
		if err != nil {
			t.Fatal(err)
		}
		doctorCommitWithNote(t, repo, body, true, "")
		initUninstallFixture(t, repo, exe)
		if _, err := Uninstall(repo, UninstallOptions{}); err != nil {
			t.Fatalf("Uninstall: %v", err)
		}
		if exists, _ := repo.NotesRefExists(notesRef); !exists {
			t.Fatal("default uninstall deleted preserved notes")
		}
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallHealthy || report.ExitCode != DoctorExitHealthy {
			t.Fatalf("doctor after clean uninstall with preserved notes = %q/%d, want healthy/0; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusOK || !strings.Contains(last.Summary, "matching PromptPacket trailer") {
			t.Errorf("preserved note last-commit = %+v", last)
		}
	})

	t.Run("still diagnoses partial installed setup with hooks missing", func(t *testing.T) {
		repo, exe, hooksDir := newUninstallFixture(t)
		initUninstallFixture(t, repo, exe)
		for _, name := range []string{"commit-msg", "post-commit", "pre-push"} {
			if err := os.Remove(filepath.Join(hooksDir, name)); err != nil {
				t.Fatal(err)
			}
		}
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallBroken || report.ExitCode != DoctorExitBroken {
			t.Fatalf("broken installed fixture status = %q/%d, want broken/3; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		hooks := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooks.Status != DoctorStatusBroken || !strings.Contains(hooks.Summary, "missing") || !hooks.AutoFixable {
			t.Errorf("hooks check = %+v, want broken missing + auto-fixable", hooks)
		}
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusOK {
			t.Errorf("notes check = %+v, want ok (wiring still present)", notes)
		}
	})

	t.Run("still diagnoses partial installed setup with notes wiring missing", func(t *testing.T) {
		repo, exe, _ := newUninstallFixture(t)
		initUninstallFixture(t, repo, exe)
		setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "remote.origin.fetch")
		setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "notes.rewriteRef")
		setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "notes.rewriteMode")
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallBroken || report.ExitCode != DoctorExitBroken {
			t.Fatalf("broken notes wiring status = %q/%d, want broken/3; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		hooks := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooks.Status != DoctorStatusOK {
			t.Errorf("hooks check = %+v, want ok", hooks)
		}
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusBroken || !strings.Contains(notes.Summary, "missing notes fetch refspec") || !notes.AutoFixable {
			t.Errorf("notes check = %+v, want broken missing refspec + auto-fixable", notes)
		}
	})

	t.Run("still diagnoses managed config field without hooks or notes wiring", func(t *testing.T) {
		repo, _, _ := newUninstallFixture(t)
		cfgPath := filepath.Join(repo.Root, repoConfigFile)
		if err := os.WriteFile(cfgPath, []byte(`{"reviewSkill":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallBroken || report.ExitCode != DoctorExitBroken {
			t.Fatalf("managed config-only fixture status = %q/%d, want broken/3; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		hooks := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooks.Status != DoctorStatusBroken {
			t.Errorf("hooks check = %+v, want broken for partial installed config-only fixture", hooks)
		}
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusBroken {
			t.Errorf("notes check = %+v, want broken for partial installed config-only fixture", notes)
		}
	})

	t.Run("sentinel-prefixed non-managed hook is not clean and diagnosed honestly", func(t *testing.T) {
		repo, _, hooksDir := newUninstallFixture(t)
		hookPath := filepath.Join(hooksDir, "commit-msg")
		edited := "#!/bin/bash\n" + hooksSentinelLine + "\n# hand-edited shim that is no longer structurally managed\n"
		if err := os.WriteFile(hookPath, []byte(edited), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(hookPath, 0o755); err != nil {
			t.Fatal(err)
		}
		report := Doctor(repo, doctorPrivateOptions())
		if report.Status != DoctorOverallBroken || report.ExitCode != DoctorExitBroken {
			t.Fatalf("sentinel-prefixed hook fixture status = %q/%d, want broken/3; checks: %+v", report.Status, report.ExitCode, report.Checks)
		}
		hooks := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooks.Status != DoctorStatusBroken || !strings.Contains(hooks.Summary, "looks promptpacket-related") || !strings.Contains(hooks.Summary, "not a structurally recognized managed shim") {
			t.Errorf("sentinel-prefixed hook check = %+v, want broken promptpacket-related unrecognized", hooks)
		}
		if !strings.Contains(strings.Join(hooks.Details, "\n"), "promptpacket-related but unrecognized hook") {
			t.Errorf("sentinel-prefixed hook details = %v, want unrecognized detail", hooks.Details)
		}
		if !hooks.AutoFixable {
			t.Errorf("sentinel-prefixed hook not marked auto-fixable")
		}
	})
}

func TestUninstallConfigAddFailureValueFreePartialActionsAndRerun(t *testing.T) {
	repo, exe, _ := newUninstallFixture(t)
	initUninstallFixture(t, repo, exe)
	const sentinelRewrite = "refs/notes/SENTINEL-UNINSTALL-REWRITE-VALUE"
	setupGitRun(t, repo.Root, "config", "--local", "--add", "notes.rewriteRef", sentinelRewrite)
	realRun := func(args ...string) ([]byte, []byte, error) { return repo.Run(args...) }
	failedAdd := false
	opts := UninstallOptions{runGit: func(args ...string) ([]byte, []byte, error) {
		if len(args) >= 5 && args[0] == "config" && strings.Contains(strings.Join(args, " "), "--add notes.rewriteRef") && args[len(args)-1] == sentinelRewrite {
			failedAdd = true
			return nil, []byte("fatal: synthetic add failure " + sentinelRewrite + "\n"), &gitutil.CommandError{
				Args:   append([]string(nil), args...),
				Stderr: "fatal: synthetic add failure " + sentinelRewrite + "\n",
				Err:    errors.New("exit status 5"),
			}
		}
		return realRun(args...)
	}}
	res, err := Uninstall(repo, opts)
	if err == nil {
		t.Fatalf("Uninstall with failing config --add succeeded; failedAdd=%v", failedAdd)
	}
	if !failedAdd {
		t.Fatalf("seam did not observe failing --add: %v", err)
	}
	errMsg := err.Error()
	for _, want := range []string{"remove refs/notes/promptpacket from notes.rewriteRef", "git command failed"} {
		if !strings.Contains(errMsg, want) {
			t.Errorf("error missing %q: %q", want, errMsg)
		}
	}
	for _, leak := range []string{sentinelRewrite, "--add", "fatal:", "synthetic add failure"} {
		if strings.Contains(errMsg, leak) {
			t.Errorf("error leaked raw config/command detail %q: %q", leak, errMsg)
		}
	}
	actions := joinedUninstallActions(res)
	for _, want := range []string{"remove managed commit-msg hook shim", "remove managed skill at .opencode/skills/promptpacket-review/SKILL.md", "remove committed .promptpacket.json", "remove canonical notes fetch refspec from remote.origin.fetch"} {
		if !strings.Contains(actions, want) {
			t.Errorf("partial result missing applied action %q: %v", want, res.Actions)
		}
	}
	if strings.Contains(actions, "remove refs/notes/promptpacket from notes.rewriteRef") {
		t.Errorf("partial result reported failed action as applied: %v", res.Actions)
	}

	// Rerun without the seam completes idempotently (rewriteRef was unset by the
	// failed action; rewriteMode remains to be removed).
	rerun, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("rerun Uninstall: %v", err)
	}
	if !strings.Contains(joinedUninstallActions(rerun), "remove notes.rewriteMode concatenate") {
		t.Errorf("rerun actions = %v, want remaining rewriteMode removal", rerun.Actions)
	}
	if vals, _ := repo.ConfigGetAll("notes.rewriteRef"); len(vals) != 0 {
		t.Errorf("notes.rewriteRef after failed/rerun = %v, want unset", vals)
	}
	again, err := Uninstall(repo, UninstallOptions{})
	if err != nil {
		t.Fatalf("third Uninstall: %v", err)
	}
	if len(again.Actions) != 0 || len(again.Warnings) != 0 {
		t.Errorf("third Uninstall = actions %v warnings %v, want clean", again.Actions, again.Warnings)
	}

	// Direct sanitizer check with a command error carrying a preserved value.
	synth := &gitutil.CommandError{
		Args:   []string{"config", "--local", "--add", "notes.rewriteRef", sentinelRewrite},
		Stderr: "fatal: bad value " + sentinelRewrite,
		Err:    errors.New("exit status 5"),
	}
	msg := sanitizeUninstallError(synth)
	if msg != "git command failed" || strings.Contains(msg, sentinelRewrite) || strings.Contains(msg, "--add") {
		t.Errorf("sanitizeUninstallError = %q", msg)
	}
}
