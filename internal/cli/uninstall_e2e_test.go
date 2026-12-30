package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/skill"
)

type cliUninstallJSON struct {
	SchemaVersion        string   `json:"schemaVersion"`
	DryRun               bool     `json:"dryRun"`
	OK                   bool     `json:"ok"`
	ExitCode             int      `json:"exitCode"`
	Error                string   `json:"error"`
	RepoRoot             string   `json:"repoRoot"`
	HooksDir             string   `json:"hooksDir"`
	Actions              []string `json:"actions"`
	Warnings             []string `json:"warnings"`
	NotesRef             string   `json:"notesRef"`
	NotesRefExists       bool     `json:"notesRefExists"`
	NotesRefDeleted      bool     `json:"notesRefDeleted"`
	NotesRefPreserved    bool     `json:"notesRefPreserved"`
	DeleteNotesRequested bool     `json:"deleteNotesRequested"`
}

func parseUninstallJSON(t *testing.T, out string) cliUninstallJSON {
	t.Helper()
	var rep cliUninstallJSON
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("uninstall --json output invalid: %v\n%s", err, out)
	}
	return rep
}

func TestE2EUninstallFullRestoreJSONDryRunAndDoctorClean(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	hooksDir := r.hooksDir()
	userCommitMsg := "#!/bin/sh\necho user commit-msg hook\n"
	userPostCommit := "#!/bin/sh\necho user post-commit hook\n"
	writeHook := func(name, body string) {
		t.Helper()
		path := filepath.Join(hooksDir, name)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeHook("commit-msg", userCommitMsg)
	writeHook("post-commit", userPostCommit)

	r.initWired()
	const sentinelPrompt = "Synthetic uninstall prompt SENTINEL-UNINSTALL-PROMPT with sk-CORPUSfakekey000000000000000000000000"
	r.writePending(e2eEntry("u-e1", "opencode", "ses_uninstall", 1, sentinelPrompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha, res := r.commitRes("Uninstall fixture commit", map[string]string{"uninstall.txt": "u\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if _, ok := r.note(sha); !ok {
		t.Fatalf("fixture note not attached")
	}

	// Dry-run plans without writing anything.
	before := snapshotDoctorRepo(t, r)
	dryRun := r.cli("uninstall", "--dry-run", "--json")
	if dryRun.code != 0 || dryRun.stderr != "" {
		t.Fatalf("uninstall --dry-run --json = code %d stderr %q\nstdout:\n%s", dryRun.code, dryRun.stderr, dryRun.stdout)
	}
	dryRep := parseUninstallJSON(t, dryRun.stdout)
	if dryRep.SchemaVersion != "promptpacket-uninstall/0.1" || !dryRep.DryRun || !dryRep.OK || dryRep.ExitCode != 0 || dryRep.Error != "" {
		t.Errorf("dry-run report metadata = %+v", dryRep)
	}
	if len(dryRep.Actions) == 0 || len(dryRep.Warnings) != 0 {
		t.Errorf("dry-run actions/warnings = %v / %v", dryRep.Actions, dryRep.Warnings)
	}
	if !dryRep.NotesRefPreserved || dryRep.NotesRefDeleted || !dryRep.NotesRefExists || dryRep.DeleteNotesRequested {
		t.Errorf("dry-run notes fields = %+v", dryRep)
	}
	assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "uninstall --dry-run")

	// Actual JSON uninstall reports exactly what it did and leaks no prompt text.
	actual := r.cli("uninstall", "--json")
	if actual.code != 0 || actual.stderr != "" {
		t.Fatalf("uninstall --json = code %d stderr %q\nstdout:\n%s", actual.code, actual.stderr, actual.stdout)
	}
	rep := parseUninstallJSON(t, actual.stdout)
	if rep.SchemaVersion != "promptpacket-uninstall/0.1" || rep.DryRun || !rep.OK || rep.ExitCode != 0 || rep.Error != "" {
		t.Errorf("uninstall report metadata = %+v", rep)
	}
	joined := strings.Join(rep.Actions, "\n")
	for _, want := range []string{
		"remove managed commit-msg hook shim",
		"restore preserved pre-existing commit-msg hook",
		"remove managed post-commit hook shim",
		"restore preserved pre-existing post-commit hook",
		"remove managed pre-push hook shim",
		"remove managed skill at .opencode/skills/promptpacket-review/SKILL.md",
		"remove managed skill at .opencode/skills/promptpacket-skill-miner/SKILL.md",
		"remove managed skill at .opencode/skills/promptpacket-decision-miner/SKILL.md",
		"remove managed skill at .opencode/skills/promptpacket-friction-map/SKILL.md",
		"remove managed skill at .opencode/skills/promptpacket-onboarding-tour/SKILL.md",
		"remove committed .promptpacket.json",
		"remove canonical notes fetch refspec from remote.origin.fetch",
		"remove refs/notes/promptpacket from notes.rewriteRef",
		"remove notes.rewriteMode concatenate",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("uninstall actions missing %q:\n%s", want, joined)
		}
	}
	if len(rep.Warnings) != 0 {
		t.Errorf("uninstall warnings = %v, want empty", rep.Warnings)
	}
	if rep.NotesRef != "refs/notes/promptpacket" || !rep.NotesRefExists || !rep.NotesRefPreserved || rep.NotesRefDeleted {
		t.Errorf("uninstall notes fields = %+v", rep)
	}
	for _, leak := range []string{"SENTINEL-UNINSTALL-PROMPT", "CORPUSfakekey", "sk-CORPUS"} {
		if strings.Contains(actual.stdout, leak) || strings.Contains(actual.stderr, leak) {
			t.Errorf("uninstall output leaked %q", leak)
		}
	}

	// Restored hook bytes, removed skills/config/wiring, notes preserved.
	if got, err := os.ReadFile(filepath.Join(hooksDir, "commit-msg")); err != nil || string(got) != userCommitMsg {
		t.Errorf("restored commit-msg = %q err=%v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(hooksDir, "post-commit")); err != nil || string(got) != userPostCommit {
		t.Errorf("restored post-commit = %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "pre-push")); !os.IsNotExist(err) {
		t.Errorf("pre-push hook still present (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, ".promptpacket.json")); !os.IsNotExist(err) {
		t.Errorf("config still present (err=%v)", err)
	}
	for _, h := range skill.Targets() {
		if _, err := os.Stat(filepath.Join(r.dir, filepath.FromSlash(h.RelativePath))); !os.IsNotExist(err) {
			t.Errorf("skill %s still present (err=%v)", h.RelativePath, err)
		}
	}
	fetch := r.git("config", "--local", "--get-all", "remote.origin.fetch")
	if strings.Contains(fetch, "refs/notes/promptpacket") {
		t.Errorf("notes refspec remains: %s", fetch)
	}
	if out := r.gitRes("config", "--local", "--get-all", "notes.rewriteRef"); out.code == 0 {
		t.Errorf("notes.rewriteRef remains: %s", out.stdout)
	}
	if out := r.gitRes("config", "--local", "--get", "notes.rewriteMode"); out.code == 0 {
		t.Errorf("notes.rewriteMode remains: %s", out.stdout)
	}
	if _, ok := r.note(sha); !ok {
		t.Errorf("default uninstall deleted the prompt note/ref")
	}

	// Idempotent already-clean rerun.
	again := r.cli("uninstall", "--json")
	if again.code != 0 || again.stderr != "" {
		t.Fatalf("second uninstall = code %d stderr %q", again.code, again.stderr)
	}
	againRep := parseUninstallJSON(t, again.stdout)
	if len(againRep.Actions) != 0 || len(againRep.Warnings) != 0 {
		t.Errorf("second uninstall = actions %v warnings %v, want clean", againRep.Actions, againRep.Warnings)
	}
	plainAgain := r.cli("uninstall")
	if plainAgain.code != 0 || plainAgain.stderr != "" || !strings.Contains(plainAgain.stdout, "Already clean; no changes made.") {
		t.Errorf("plain clean uninstall = code %d stderr %q stdout %q", plainAgain.code, plainAgain.stderr, plainAgain.stdout)
	}

	// Doctor verifies clean uninstalled state honestly.
	docPlain := r.cli("doctor")
	if docPlain.code != 0 || docPlain.stderr != "" {
		t.Fatalf("doctor after uninstall = code %d stderr %q\nstdout:\n%s", docPlain.code, docPlain.stderr, docPlain.stdout)
	}
	for _, want := range []string{"Overall: HEALTHY", "not installed", "not wired", "no public-repo acknowledgment is required"} {
		if !strings.Contains(docPlain.stdout, want) {
			t.Errorf("clean doctor output missing %q:\n%s", want, docPlain.stdout)
		}
	}
	for _, forbid := range []string{"Safe repairs are available", "fix: Reinstall"} {
		if strings.Contains(docPlain.stdout, forbid) {
			t.Errorf("clean doctor output nagged repair %q:\n%s", forbid, docPlain.stdout)
		}
	}
	docJSON := r.cli("doctor", "--json")
	if docJSON.code != 0 || docJSON.stderr != "" {
		t.Fatalf("doctor --json after uninstall = code %d stderr %q", docJSON.code, docJSON.stderr)
	}
	docRep := parseCliDoctorJSON(t, docJSON.stdout)
	if docRep.Status != "healthy" || docRep.ExitCode != 0 {
		t.Errorf("clean doctor JSON = %s/%d", docRep.Status, docRep.ExitCode)
	}
	hooksStatus, hooksSummary, hooksFix, hooksAuto, _ := docRep.check(t, "hooks")
	if hooksStatus != "ok" || !strings.Contains(hooksSummary, "not installed") || hooksFix != "" || hooksAuto {
		t.Errorf("clean hooks JSON = %q %q fix=%q auto=%v", hooksStatus, hooksSummary, hooksFix, hooksAuto)
	}
	notesStatus, notesSummary, notesFix, notesAuto, _ := docRep.check(t, "git-notes-config")
	if notesStatus != "ok" || !strings.Contains(notesSummary, "not wired") || notesFix != "" || notesAuto {
		t.Errorf("clean notes JSON = %q %q fix=%q auto=%v", notesStatus, notesSummary, notesFix, notesAuto)
	}
	lastStatus, lastSummary, lastFix, _, _ := docRep.check(t, "last-commit")
	if lastStatus != "ok" || !strings.Contains(lastSummary, "matching PromptPacket trailer") || lastFix != "" {
		t.Errorf("clean last-commit JSON = %q %q fix=%q", lastStatus, lastSummary, lastFix)
	}
	visStatus, visSummary, visFix, _, _ := docRep.check(t, "visibility-acknowledgment")
	if visStatus != "ok" || !strings.Contains(visSummary, "no public-repo acknowledgment is required") || visFix != "" {
		t.Errorf("clean visibility JSON = %q %q fix=%q", visStatus, visSummary, visFix)
	}

	// doctor --fix on the clean uninstalled repo is unchanged: no repairs, no writes.
	afterUninstall := snapshotDoctorRepo(t, r)
	fixClean := r.cli("doctor", "--fix")
	if fixClean.code != 0 || fixClean.stderr != "" || !strings.Contains(fixClean.stdout, "Applied safe repairs: none were needed.") {
		t.Errorf("doctor --fix clean = code %d stderr %q\n%s", fixClean.code, fixClean.stderr, fixClean.stdout)
	}
	assertDoctorSnapshotsEqual(t, afterUninstall, snapshotDoctorRepo(t, r), "doctor --fix on clean uninstalled repo")
	_ = env
}

func TestE2EUninstallDeleteNotesOptInAndUsageErrors(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.writePending(e2eEntry("d-e1", "opencode", "ses_delete_notes", 1, "Synthetic delete-notes prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	sha, res := r.commitRes("Delete notes fixture commit", map[string]string{"delete.txt": "d\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if _, ok := r.note(sha); !ok {
		t.Fatalf("fixture note not attached")
	}
	// Preserve user hooks/config defaults; first uninstall without opt-in.
	if out := r.cli("uninstall"); out.code != 0 || out.stderr != "" {
		t.Fatalf("uninstall = code %d stderr %q", out.code, out.stderr)
	} else if !strings.Contains(out.stdout, "Notes ref refs/notes/promptpacket: preserved") {
		t.Errorf("default output does not report notes preserved:\n%s", out.stdout)
	}
	if _, ok := r.note(sha); !ok {
		t.Fatalf("default uninstall deleted note")
	}

	// Dry-run explicit opt-in plans deletion only, with loud dry-run caveats in
	// plain output, stderr warnings and JSON.
	plainDry := r.cli("uninstall", "--delete-notes", "--dry-run")
	if plainDry.code != 0 {
		t.Fatalf("plain --delete-notes --dry-run = code %d stderr %q", plainDry.code, plainDry.stderr)
	}
	for _, want := range []string{"planned for local deletion only (dry run; no deletion performed; no network)", "[dry-run] delete local notes ref refs/notes/promptpacket"} {
		if !strings.Contains(plainDry.stdout, want) {
			t.Errorf("plain dry-run delete stdout missing %q:\n%s", want, plainDry.stdout)
		}
	}
	for _, want := range []string{"warning:", "dry run", "no deletion is performed in a dry run"} {
		if !strings.Contains(plainDry.stderr, want) {
			t.Errorf("plain dry-run delete stderr missing %q:\n%s", want, plainDry.stderr)
		}
	}
	if strings.Contains(plainDry.stdout+plainDry.stderr, "is deleted locally") {
		t.Errorf("plain dry-run delete output uses live deletion tense:\n%s\n%s", plainDry.stdout, plainDry.stderr)
	}
	dry := r.cli("uninstall", "--delete-notes", "--dry-run", "--json")
	if dry.code != 0 || !strings.Contains(dry.stderr, "warning:") || !strings.Contains(dry.stderr, "resurrect") {
		t.Fatalf("--delete-notes --dry-run = code %d stderr %q", dry.code, dry.stderr)
	}
	dryRep := parseUninstallJSON(t, dry.stdout)
	if !dryRep.DryRun || !dryRep.DeleteNotesRequested || dryRep.NotesRefDeleted || !dryRep.NotesRefPreserved || !dryRep.NotesRefExists {
		t.Errorf("dry-run delete-notes fields = %+v", dryRep)
	}
	dryWarnings := strings.Join(dryRep.Warnings, "\n")
	for _, want := range []string{"no network", "dry run", "would be deleted locally only", "no deletion is performed in a dry run", "resurrect"} {
		if !strings.Contains(dryWarnings, want) {
			t.Errorf("dry-run delete warnings missing %q: %v", want, dryRep.Warnings)
		}
	}
	if !strings.Contains(strings.Join(dryRep.Actions, "\n"), "delete local notes ref refs/notes/promptpacket") {
		t.Errorf("dry-run delete actions missing deletion: %v", dryRep.Actions)
	}
	if _, ok := r.note(sha); !ok {
		t.Fatalf("dry-run --delete-notes deleted the note")
	}

	// Actual explicit opt-in deletes only the local ref.
	actual := r.cli("uninstall", "--delete-notes", "--json")
	if actual.code != 0 || !strings.Contains(actual.stderr, "warning:") || !strings.Contains(actual.stderr, "resurrect") {
		t.Fatalf("--delete-notes --json = code %d stderr %q", actual.code, actual.stderr)
	}
	actualRep := parseUninstallJSON(t, actual.stdout)
	if !actualRep.DeleteNotesRequested || !actualRep.NotesRefDeleted || actualRep.NotesRefPreserved || !actualRep.NotesRefExists {
		t.Errorf("delete-notes fields = %+v", actualRep)
	}
	if out := r.gitRes("rev-parse", "--verify", "refs/notes/promptpacket"); out.code == 0 {
		t.Errorf("notes ref still exists after --delete-notes: %s", out.stdout)
	}
	// Repeating explicit opt-in is idempotent (nothing to delete) but keeps caveat.
	again := r.cli("uninstall", "--delete-notes", "--json")
	if again.code != 0 || !strings.Contains(again.stderr, "warning:") {
		t.Errorf("repeat --delete-notes = code %d stderr %q", again.code, again.stderr)
	}
	againRep := parseUninstallJSON(t, again.stdout)
	if len(againRep.Actions) != 0 || againRep.NotesRefExists || againRep.NotesRefDeleted {
		t.Errorf("repeat --delete-notes = %+v", againRep)
	}

	// Usage errors and outside-work-tree failure.
	if bad := r.cli("uninstall", "--nope"); bad.code != 2 || bad.stdout != "" || !strings.Contains(bad.stderr, "unknown flag") {
		t.Errorf("uninstall --nope = code %d stdout %q stderr %q", bad.code, bad.stdout, bad.stderr)
	}
	if bad := r.cli("uninstall", "extra"); bad.code != 2 || bad.stdout != "" || !strings.Contains(bad.stderr, "unexpected argument") {
		t.Errorf("uninstall extra = code %d stdout %q stderr %q", bad.code, bad.stdout, bad.stderr)
	}
	help := r.cli("uninstall", "--help")
	if help.code != 0 || help.stderr != "" {
		t.Fatalf("uninstall --help = code %d stderr %q", help.code, help.stderr)
	}
	for _, want := range []string{"promptpacket uninstall — ", "--dry-run", "--json", "--delete-notes", "NEVER deletes prompt notes", "promptpacket-uninstall/0.1", "docs/init-design.md"} {
		if !strings.Contains(help.stdout, want) {
			t.Errorf("uninstall help missing %q:\n%s", want, help.stdout)
		}
	}
	outside := runCmdE2E(t, e2eBinary, t.TempDir(), env, nil, "uninstall")
	if outside.code != 1 || outside.stdout != "" || !strings.Contains(outside.stderr, "not a git work tree") {
		t.Errorf("uninstall outside work tree = code %d stdout %q stderr %q", outside.code, outside.stdout, outside.stderr)
	}
}

func TestE2EUninstallPartialFailureReportsAppliedActionsValueFree(t *testing.T) {
	const sentinelRewrite = "refs/notes/SENTINEL-UNINSTALL-REWRITE-VALUE"
	setupPartialFailureRepo := func(t *testing.T) (*testRepo, string) {
		t.Helper()
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.initWired()
		r.git("config", "--local", "--add", "notes.rewriteRef", sentinelRewrite)
		lockPath := filepath.Join(r.gitDir(), "config.lock")
		if err := os.WriteFile(lockPath, []byte("held\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(lockPath) })
		return r, lockPath
	}

	t.Run("plain reports applied actions and sanitized error then rerun completes", func(t *testing.T) {
		r, lockPath := setupPartialFailureRepo(t)
		failed := r.cli("uninstall")
		_ = os.Remove(lockPath)
		if failed.code != 1 {
			t.Fatalf("partial uninstall code = %d, want 1\nstdout:\n%s\nstderr:\n%s", failed.code, failed.stdout, failed.stderr)
		}
		if !strings.Contains(failed.stdout, "remove managed commit-msg hook shim") || !strings.Contains(failed.stdout, "remove managed skill at .opencode/skills/promptpacket-review/SKILL.md") || !strings.Contains(failed.stdout, "remove committed .promptpacket.json") {
			t.Errorf("failure plain output did not report applied actions:\n%s", failed.stdout)
		}
		if strings.Contains(failed.stdout, "Already clean; no changes made.") {
			t.Errorf("failed uninstall falsely reported already clean:\n%s", failed.stdout)
		}
		for _, want := range []string{"promptpacket uninstall:", "git command failed (exit code ", "remove canonical notes fetch refspec from remote.origin.fetch"} {
			if !strings.Contains(failed.stderr, want) {
				t.Errorf("failure stderr missing %q:\n%s", want, failed.stderr)
			}
		}
		for _, leak := range []string{sentinelRewrite, "could not lock config file", "fatal:"} {
			if strings.Contains(failed.stdout, leak) || strings.Contains(failed.stderr, leak) {
				t.Errorf("failure output leaked raw config/command detail %q:\nstdout:\n%s\nstderr:\n%s", leak, failed.stdout, failed.stderr)
			}
		}
		// Remaining wiring is still present after the mid-run failure.
		if got := r.git("config", "--local", "--get-all", "notes.rewriteRef"); !strings.Contains(got, sentinelRewrite) || !strings.Contains(got, "refs/notes/promptpacket") {
			t.Errorf("notes.rewriteRef changed unexpectedly by failed run: %s", got)
		}
		if got := r.git("config", "--local", "--get-all", "remote.origin.fetch"); !strings.Contains(got, "+refs/notes/promptpacket:refs/notes/promptpacket") {
			t.Errorf("canonical refspec unexpectedly removed by failed run: %s", got)
		}

		// Rerun idempotently completes the remaining wiring cleanup.
		rerun := r.cli("uninstall", "--json")
		if rerun.code != 0 || rerun.stderr != "" {
			t.Fatalf("rerun uninstall = code %d stderr %q\nstdout:\n%s", rerun.code, rerun.stderr, rerun.stdout)
		}
		rep := parseUninstallJSON(t, rerun.stdout)
		if !rep.OK || rep.ExitCode != 0 || rep.Error != "" {
			t.Errorf("rerun report = %+v", rep)
		}
		joined := strings.Join(rep.Actions, "\n")
		if !strings.Contains(joined, "remove canonical notes fetch refspec") || !strings.Contains(joined, "remove refs/notes/promptpacket from notes.rewriteRef") || !strings.Contains(joined, "remove notes.rewriteMode concatenate") {
			t.Errorf("rerun actions = %v, want remaining notes wiring cleanup", rep.Actions)
		}
		if got := r.git("config", "--local", "--get-all", "notes.rewriteRef"); strings.TrimSpace(got) != sentinelRewrite {
			t.Errorf("rerun notes.rewriteRef = %q, want preserved custom value %q", got, sentinelRewrite)
		}
		finalRun := r.cli("uninstall", "--json")
		if finalRun.code != 0 {
			t.Fatalf("final clean uninstall = code %d stderr %q", finalRun.code, finalRun.stderr)
		}
		finalRep := parseUninstallJSON(t, finalRun.stdout)
		if !finalRep.OK || len(finalRep.Actions) != 0 {
			t.Errorf("final clean report = %+v", finalRep)
		}
	})

	t.Run("json reports applied actions and value-free error", func(t *testing.T) {
		r, lockPath := setupPartialFailureRepo(t)
		failed := r.cli("uninstall", "--json")
		_ = os.Remove(lockPath)
		if failed.code != 1 {
			t.Fatalf("partial uninstall --json code = %d, want 1\nstdout:\n%s\nstderr:\n%s", failed.code, failed.stdout, failed.stderr)
		}
		rep := parseUninstallJSON(t, failed.stdout)
		if rep.OK || rep.ExitCode != 1 || rep.Error == "" {
			t.Errorf("failure JSON status = ok=%v exit=%d error=%q", rep.OK, rep.ExitCode, rep.Error)
		}
		for _, want := range []string{"git command failed (exit code ", "remove canonical notes fetch refspec from remote.origin.fetch"} {
			if !strings.Contains(rep.Error, want) {
				t.Errorf("failure JSON error missing %q: %q", want, rep.Error)
			}
		}
		joinedActions := strings.Join(rep.Actions, "\n")
		if !strings.Contains(joinedActions, "remove managed commit-msg hook shim") || !strings.Contains(joinedActions, "remove managed skill at .opencode/skills/promptpacket-review/SKILL.md") || !strings.Contains(joinedActions, "remove committed .promptpacket.json") {
			t.Errorf("failure JSON actions did not report applied actions: %v", rep.Actions)
		}
		for _, leak := range []string{sentinelRewrite, "could not lock config file", "fatal:"} {
			if strings.Contains(failed.stdout, leak) || strings.Contains(failed.stderr, leak) {
				t.Errorf("failure JSON output leaked raw config/command detail %q:\nstdout:\n%s\nstderr:\n%s", leak, failed.stdout, failed.stderr)
			}
		}
	})

}

func TestE2EUninstallMalformedConfigWarningValueFree(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	body := `{"reviewSkill":"yes","secret":"SENTINEL-UNINSTALL-CONFIG"}`
	cfgPath := filepath.Join(r.dir, ".promptpacket.json")
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res := r.cli("uninstall", "--json")
	if res.code != 0 || !strings.Contains(res.stderr, "warning:") || !strings.Contains(res.stderr, "malformed reviewSkill") {
		t.Fatalf("malformed config uninstall = code %d stderr %q", res.code, res.stderr)
	}
	rep := parseUninstallJSON(t, res.stdout)
	if len(rep.Actions) != 0 || !strings.Contains(strings.Join(rep.Warnings, "\n"), "malformed reviewSkill field") {
		t.Errorf("malformed config report = %+v", rep)
	}
	for _, leak := range []string{"SENTINEL-UNINSTALL-CONFIG"} {
		if strings.Contains(res.stdout, leak) || strings.Contains(res.stderr, leak) {
			t.Errorf("uninstall output leaked config content %q", leak)
		}
	}
	if got, err := os.ReadFile(cfgPath); err != nil || string(got) != body {
		t.Errorf("malformed config was modified/removed: %q err=%v", got, err)
	}
}
