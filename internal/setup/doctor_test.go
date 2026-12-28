package setup

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/capture"
	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

func doctorTestProbe(path string) (string, error) { return "test-version", nil }

func doctorPrivateOptions() DoctorOptions {
	return DoctorOptions{
		VisibilityDetector: staticVisibility(VisibilityPrivate),
		binaryProbe:        doctorTestProbe,
	}
}

func newDoctorFixture(t *testing.T) (gitutil.Repo, string) {
	t.Helper()
	repo := newTempRepo(t)
	setupGitRun(t, repo.Root, "config", "user.name", "Test User")
	setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
	setupGitRun(t, repo.Root, "config", "commit.gpgsign", "false")
	bare := filepath.Join(t.TempDir(), "origin.git")
	setupGitRun(t, filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
	setupGitRun(t, repo.Root, "remote", "add", "origin", filepath.ToSlash(bare))
	exe := setupTestExe(t)
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)}); err != nil {
		t.Fatalf("Init doctor fixture: %v", err)
	}
	return repo, exe
}

func doctorEntry(id, prompt string, offset time.Duration) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: "opencode", ID: "ses_doctor"},
		Sequence:      1,
		Timestamp:     time.Now().UTC().Add(offset).Format(time.RFC3339Nano),
		Prompt:        prompt,
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-20250929"},
	}
}

func writeDoctorPending(t *testing.T, repo gitutil.Repo, entries ...logschema.Entry) {
	t.Helper()
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	path := transport.PendingPath(repo)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func doctorCommitWithNote(t *testing.T, repo gitutil.Repo, body []byte, trailer bool, hashOverride string) string {
	t.Helper()
	msg := "synthetic doctor commit"
	if trailer {
		hash := logschema.HashNoteBody(body)
		if hashOverride != "" {
			hash = hashOverride
		}
		msg += "\n\nPromptreceipts-Log: " + logschema.SchemaVersion +
			"\nPromptreceipts-Count: 1" +
			"\nPromptreceipts-Hash: " + hash
	}
	setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", msg)
	sha := setupGitRun(t, repo.Root, "rev-parse", "HEAD")
	if body != nil {
		if err := repo.WriteNote(logschema.NoteRef, sha, body); err != nil {
			t.Fatalf("WriteNote: %v", err)
		}
	}
	return sha
}

func findDoctorCheck(t *testing.T, report DoctorReport, id string) DoctorCheck {
	t.Helper()
	for _, c := range report.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("doctor report has no check %q", id)
	return DoctorCheck{}
}

func doctorJSON(t *testing.T, report DoctorReport) string {
	t.Helper()
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("marshal doctor report: %v", err)
	}
	return string(data)
}

func TestDoctorHealthyRepoDiagnosesAllLinks(t *testing.T) {
	repo, _ := newDoctorFixture(t)
	body, err := logschema.EncodeContainer([]logschema.Entry{doctorEntry("e1", "synthetic healthy prompt", -time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	doctorCommitWithNote(t, repo, body, true, "")

	report := Doctor(repo, doctorPrivateOptions())
	if report.SchemaVersion != doctorSchemaVersion {
		t.Errorf("schemaVersion = %q", report.SchemaVersion)
	}
	if report.Status != DoctorOverallHealthy || report.ExitCode != DoctorExitHealthy {
		t.Fatalf("healthy fixture status/exit = %q/%d, want healthy/0 (checks: %+v)", report.Status, report.ExitCode, report.Checks)
	}
	if len(report.Checks) != 7 {
		t.Errorf("check count = %d, want 7", len(report.Checks))
	}
	for _, id := range []string{DoctorCheckHooks, DoctorCheckNotesConfig, DoctorCheckRedaction, DoctorCheckConfig, DoctorCheckLastCommit, DoctorCheckVisibility} {
		c := findDoctorCheck(t, report, id)
		if c.Status != DoctorStatusOK {
			t.Errorf("check %s status = %q, want ok (summary %q)", id, c.Status, c.Summary)
		}
	}
	capture := findDoctorCheck(t, report, DoctorCheckCapture)
	if capture.Status != DoctorStatusOK {
		t.Errorf("capture status = %q, want ok", capture.Status)
	}
	if !strings.Contains(capture.Summary, "Prompt capture is healthy") {
		t.Errorf("capture summary does not report healthy capture: %q", capture.Summary)
	}
	if !strings.Contains(capture.Summary, "no local harness session locations were found") {
		t.Errorf("healthy capture summary must not claim locations are readable when both providers are absent: %q", capture.Summary)
	}
	joinedCapture := strings.Join(capture.Details, "\n")
	for _, want := range []string{
		"stale-entry window (attachStaleWindowDays): 30 days (source: default)",
		"pending spool: not present",
		"opencode session database:",
		"VS Code Copilot workspaceStorage:",
		"copilotide workspaces matching this repository:",
		"capture watermark:",
		"capture integration: active",
	} {
		if !strings.Contains(joinedCapture, want) {
			t.Errorf("capture details missing %q:\n%s", want, joinedCapture)
		}
	}
	if len(report.Deferred) != 0 {
		t.Errorf("deferred capture checks = %v, want empty (capture checks are live)", report.Deferred)
	}
	config := findDoctorCheck(t, report, DoctorCheckConfig)
	joinedConfig := strings.Join(config.Details, "\n")
	for _, want := range []string{
		"effective setting: attachStaleWindowDays = 30 (source: default)",
		"effective setting: visibilityCheckTimeoutSeconds = 5 (source: default)",
		"org policy: not configured",
	} {
		if !strings.Contains(joinedConfig, want) {
			t.Errorf("config details missing %q:\n%s", want, joinedConfig)
		}
	}
	hooks := findDoctorCheck(t, report, DoctorCheckHooks)
	if !strings.Contains(strings.Join(hooks.Details, "\n"), "promptreceipts test-version") {
		t.Errorf("hooks details missing binary version: %v", hooks.Details)
	}
}

func TestDoctorReadOnlyMakesNoWrites(t *testing.T) {
	repo, exe := newDoctorFixture(t)
	hooksDir, err := repo.HooksDir()
	if err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")
	content, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	dead := filepath.ToSlash(filepath.Join(t.TempDir(), "missing-binary"))
	broken := strings.Replace(string(content), filepath.ToSlash(exe), dead, 1)
	if err := os.WriteFile(hookPath, []byte(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "remote.origin.fetch")
	rawSpool := "{not-json-with-SENTINEL-DOCTOR-PROMPT"
	pending := transport.PendingPath(repo)
	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, []byte(rawSpool), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	cfgBefore, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	gitConfigBefore := setupGitRun(t, repo.Root, "config", "--local", "--list")

	report := Doctor(repo, doctorPrivateOptions())
	if report.Status != DoctorOverallBroken || report.ExitCode != DoctorExitBroken {
		t.Fatalf("broken read-only fixture status/exit = %q/%d, want broken/3", report.Status, report.ExitCode)
	}
	if len(report.Fixes) != 0 {
		t.Errorf("read-only doctor reported fixes: %+v", report.Fixes)
	}
	hookAfter, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(hookAfter) != broken {
		t.Errorf("read-only doctor modified commit-msg hook")
	}
	if got := setupGitRun(t, repo.Root, "config", "--local", "--list"); got != gitConfigBefore {
		t.Errorf("read-only doctor modified git config:\nbefore:\n%s\nafter:\n%s", gitConfigBefore, got)
	}
	if got, err := os.ReadFile(cfgPath); err != nil || string(got) != string(cfgBefore) {
		t.Errorf("read-only doctor modified .promptreceipts.json (err=%v)", err)
	}
	if got, err := os.ReadFile(pending); err != nil || string(got) != rawSpool {
		t.Errorf("read-only doctor modified pending spool (err=%v)", err)
	}
	if strings.Contains(doctorJSON(t, report), "SENTINEL-DOCTOR-PROMPT") {
		t.Errorf("doctor report leaked pending spool content")
	}
}

func TestDoctorMissingRefspecDiagnosedAndFixedIdempotently(t *testing.T) {
	repo, exe := newDoctorFixture(t)
	setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "remote.origin.fetch")
	opts := doctorPrivateOptions()
	opts.Executable = exe

	report := Doctor(repo, opts)
	notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
	if notes.Status != DoctorStatusBroken {
		t.Fatalf("notes status = %q, want broken (summary %q)", notes.Status, notes.Summary)
	}
	for _, want := range []string{"missing notes fetch refspec", "remote origin", "+refs/notes/promptreceipts:refs/notes/promptreceipts"} {
		if !strings.Contains(notes.Summary+strings.Join(notes.Details, "\n"), want) {
			t.Errorf("notes check missing %q: summary %q details %v", want, notes.Summary, notes.Details)
		}
	}
	if !notes.AutoFixable || notes.Fix == "" {
		t.Errorf("missing refspec not marked auto-fixable: fix=%q auto=%v", notes.Fix, notes.AutoFixable)
	}

	opts.Fix = true
	fixed := Doctor(repo, opts)
	if len(fixed.Fixes) == 0 {
		t.Fatalf("doctor --fix applied no repairs")
	}
	if fixed.Fixes[0].Step != 1 || fixed.Fixes[0].CheckID != DoctorCheckNotesConfig || !fixed.Fixes[0].Applied {
		t.Errorf("fix record = %+v, want numbered applied notes-config repair", fixed.Fixes[0])
	}
	if !strings.Contains(fixed.Fixes[0].Description, "remote.origin.fetch") {
		t.Errorf("fix description = %q, want remote.origin.fetch", fixed.Fixes[0].Description)
	}
	if fixed.Status != DoctorOverallHealthy || fixed.ExitCode != DoctorExitHealthy {
		t.Errorf("post-fix status/exit = %q/%d, want healthy/0 (checks %+v)", fixed.Status, fixed.ExitCode, fixed.Checks)
	}
	notesAfter := findDoctorCheck(t, fixed, DoctorCheckNotesConfig)
	if notesAfter.Status != DoctorStatusOK {
		t.Errorf("notes status after fix = %q, want ok (%q)", notesAfter.Status, notesAfter.Summary)
	}
	fetches := setupGitRun(t, repo.Root, "config", "--local", "--get-all", "remote.origin.fetch")
	if strings.TrimSpace(fetches) != notesFetchRefspec {
		t.Errorf("fetch refspec after fix = %q, want %q", fetches, notesFetchRefspec)
	}

	again := Doctor(repo, opts)
	if len(again.Fixes) != 0 {
		t.Errorf("second doctor --fix applied repairs again: %+v", again.Fixes)
	}
	if again.Status != DoctorOverallHealthy {
		t.Errorf("second doctor --fix status = %q, want healthy", again.Status)
	}
}

func TestDoctorConflictingRefspecReplacedPreservingOtherRefspecs(t *testing.T) {
	repo, exe := newDoctorFixture(t)
	setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "remote.origin.fetch")
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.origin.fetch", "refs/notes/promptreceipts:refs/notes/promptreceipts")
	setupGitRun(t, repo.Root, "config", "--local", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")
	opts := doctorPrivateOptions()
	opts.Executable = exe

	report := Doctor(repo, opts)
	notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
	if notes.Status != DoctorStatusBroken || !notes.AutoFixable {
		t.Fatalf("conflicting refspec = status %q auto %v (summary %q)", notes.Status, notes.AutoFixable, notes.Summary)
	}
	if !strings.Contains(notes.Summary, "conflicting or duplicated") {
		t.Errorf("summary = %q, want conflicting/duplicated", notes.Summary)
	}
	opts.Fix = true
	fixed := Doctor(repo, opts)
	notesAfter := findDoctorCheck(t, fixed, DoctorCheckNotesConfig)
	if notesAfter.Status != DoctorStatusOK {
		t.Errorf("notes after fix = %q (%q)", notesAfter.Status, notesAfter.Summary)
	}
	fetches := setupGitRun(t, repo.Root, "config", "--local", "--get-all", "remote.origin.fetch")
	lines := strings.Split(strings.TrimSpace(fetches), "\n")
	seenCanonical, seenWildcard := false, false
	for _, line := range lines {
		switch strings.TrimSpace(line) {
		case notesFetchRefspec:
			seenCanonical = true
		case "+refs/notes/*:refs/notes/*":
			seenWildcard = true
		}
	}
	if !seenCanonical || !seenWildcard {
		t.Errorf("fetch refspec after conflicting fix = %q, want canonical plus preserved wildcard", fetches)
	}
}

func TestDoctorDeadHookPathDiagnosedAndFixed(t *testing.T) {
	repo, exe := newDoctorFixture(t)
	hooksDir, err := repo.HooksDir()
	if err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "commit-msg")
	content, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	dead := filepath.ToSlash(filepath.Join(t.TempDir(), "missing-binary"))
	if err := os.WriteFile(hookPath, []byte(strings.Replace(string(content), filepath.ToSlash(exe), dead, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := doctorPrivateOptions()
	opts.Executable = exe
	report := Doctor(repo, opts)
	hooksCheck := findDoctorCheck(t, report, DoctorCheckHooks)
	if hooksCheck.Status != DoctorStatusBroken {
		t.Fatalf("hooks status = %q, want broken (%q)", hooksCheck.Status, hooksCheck.Summary)
	}
	if !strings.Contains(hooksCheck.Summary, "commit-msg") || !strings.Contains(hooksCheck.Summary, "missing binary") || !strings.Contains(hooksCheck.Summary, dead) {
		t.Errorf("dead hook summary = %q, want commit-msg + missing binary + dead path", hooksCheck.Summary)
	}
	if !hooksCheck.AutoFixable {
		t.Errorf("dead hook path not auto-fixable")
	}
	opts.Fix = true
	fixed := Doctor(repo, opts)
	if len(fixed.Fixes) == 0 {
		t.Fatalf("dead hook --fix applied no repairs")
	}
	var sawHookFix bool
	for _, f := range fixed.Fixes {
		if f.CheckID == DoctorCheckHooks && f.Applied && strings.Contains(f.Description, "commit-msg") {
			sawHookFix = true
		}
	}
	if !sawHookFix {
		t.Errorf("fixes = %+v, want applied commit-msg hook repair", fixed.Fixes)
	}
	hooksAfter := findDoctorCheck(t, fixed, DoctorCheckHooks)
	if hooksAfter.Status != DoctorStatusOK {
		t.Errorf("hooks status after fix = %q (%q)", hooksAfter.Status, hooksAfter.Summary)
	}
	if fixed.Status != DoctorOverallHealthy {
		t.Errorf("overall after dead hook fix = %q, want healthy (%+v)", fixed.Status, fixed.Checks)
	}
	contentAfter, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if !isManagedHook(contentAfter) || strings.Contains(string(contentAfter), dead) {
		t.Errorf("hook shim not restored to managed shim without dead path")
	}
	if again := Doctor(repo, opts); len(again.Fixes) != 0 {
		t.Errorf("second dead hook --fix applied repairs: %+v", again.Fixes)
	}
}

func TestDoctorHookChainAndForeignHook(t *testing.T) {
	t.Run("pre-existing user hook chained and chain damage repaired", func(t *testing.T) {
		repo := newTempRepo(t)
		setupGitRun(t, repo.Root, "config", "user.name", "Test User")
		setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
		bare := filepath.Join(t.TempDir(), "origin.git")
		setupGitRun(t, filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
		setupGitRun(t, repo.Root, "remote", "add", "origin", filepath.ToSlash(bare))
		hooksDir, err := repo.HooksDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			t.Fatal(err)
		}
		userHook := filepath.Join(hooksDir, "post-commit")
		if err := os.WriteFile(userHook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		exe := setupTestExe(t)
		if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)}); err != nil {
			t.Fatalf("Init with user hook: %v", err)
		}
		if _, err := os.Stat(userHook + ".pre-promptreceipts"); err != nil {
			t.Fatalf("pre-existing hook was not preserved: %v", err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		hooksCheck := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooksCheck.Status != DoctorStatusOK {
			t.Fatalf("hooks with chained user hook = %q (%q)", hooksCheck.Status, hooksCheck.Summary)
		}
		if !strings.Contains(strings.Join(hooksCheck.Details, "\n"), "chains preserved hook(s): post-commit.pre-promptreceipts") {
			t.Errorf("hooks details do not note chained hook: %v", hooksCheck.Details)
		}

		// Damage the managed shim's chain loop; the shim remains structurally
		// managed but no longer runs the preserved hook.
		shimPath := filepath.Join(hooksDir, "post-commit")
		content, err := os.ReadFile(shimPath)
		if err != nil {
			t.Fatal(err)
		}
		damaged := strings.ReplaceAll(string(content), `for prev in "$hook_path.pre-promptreceipts" "$hook_path".pre-promptreceipts.*; do`, "# chain removed")
		if err := os.WriteFile(shimPath, []byte(damaged), 0o755); err != nil {
			t.Fatal(err)
		}
		broken := Doctor(repo, opts)
		hooksBroken := findDoctorCheck(t, broken, DoctorCheckHooks)
		if hooksBroken.Status != DoctorStatusBroken || !strings.Contains(hooksBroken.Summary, "does not chain") {
			t.Fatalf("damaged chain = %q (%q), want broken does-not-chain", hooksBroken.Status, hooksBroken.Summary)
		}
		if !hooksBroken.AutoFixable {
			t.Errorf("damaged chain not auto-fixable")
		}
		opts.Fix = true
		fixed := Doctor(repo, opts)
		hooksAfter := findDoctorCheck(t, fixed, DoctorCheckHooks)
		if hooksAfter.Status != DoctorStatusOK {
			t.Errorf("damaged chain after fix = %q (%q)", hooksAfter.Status, hooksAfter.Summary)
		}
	})
	t.Run("foreign hook diagnosed and preserved by fix", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		hooksDir, err := repo.HooksDir()
		if err != nil {
			t.Fatal(err)
		}
		commitMsg := filepath.Join(hooksDir, "commit-msg")
		foreign := "#!/bin/sh\necho user hook\n"
		if err := os.WriteFile(commitMsg, []byte(foreign), 0o755); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		hooksCheck := findDoctorCheck(t, report, DoctorCheckHooks)
		if hooksCheck.Status != DoctorStatusBroken || !strings.Contains(hooksCheck.Summary, "not the promptreceipts managed hook") {
			t.Fatalf("foreign hook = %q (%q)", hooksCheck.Status, hooksCheck.Summary)
		}
		opts.Fix = true
		fixed := Doctor(repo, opts)
		hooksAfter := findDoctorCheck(t, fixed, DoctorCheckHooks)
		if hooksAfter.Status != DoctorStatusOK {
			t.Errorf("foreign hook after fix = %q (%q)", hooksAfter.Status, hooksAfter.Summary)
		}
		backup := filepath.Join(hooksDir, "commit-msg.pre-promptreceipts")
		if data, err := os.ReadFile(backup); err != nil || string(data) != foreign {
			t.Errorf("foreign hook backup = %q (err=%v), want preserved user hook", string(data), err)
		}
	})
}

func TestDoctorNotesConfigVariants(t *testing.T) {
	t.Run("missing rewriteRef and wrong rewriteMode fixed", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		setupGitRun(t, repo.Root, "config", "--local", "--unset-all", "notes.rewriteRef")
		setupGitRun(t, repo.Root, "config", "--local", "notes.rewriteMode", "overwrite")
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusBroken {
			t.Fatalf("notes status = %q, want broken (%q)", notes.Status, notes.Summary)
		}
		for _, want := range []string{"notes.rewriteRef does not include refs/notes/promptreceipts", "notes.rewriteMode is not concatenate"} {
			if !strings.Contains(notes.Summary, want) {
				t.Errorf("notes summary missing %q: %q", want, notes.Summary)
			}
		}
		opts.Fix = true
		fixed := Doctor(repo, opts)
		if len(fixed.Fixes) < 2 {
			t.Errorf("fixes = %+v, want rewriteRef and rewriteMode repairs", fixed.Fixes)
		}
		if notesAfter := findDoctorCheck(t, fixed, DoctorCheckNotesConfig); notesAfter.Status != DoctorStatusOK {
			t.Errorf("notes after fix = %q (%q)", notesAfter.Status, notesAfter.Summary)
		}
	})
	t.Run("no remote is degraded with named fix", func(t *testing.T) {
		repo := newTempRepo(t)
		setupGitRun(t, repo.Root, "config", "user.name", "Test User")
		setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
		exe := setupTestExe(t)
		if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)}); err != nil {
			t.Fatalf("Init without remote: %v", err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		notes := findDoctorCheck(t, report, DoctorCheckNotesConfig)
		if notes.Status != DoctorStatusWarn {
			t.Fatalf("no-remote notes status = %q, want warn (%q)", notes.Status, notes.Summary)
		}
		if !strings.Contains(notes.Summary, "no git remote") || notes.Fix == "" {
			t.Errorf("no-remote summary/fix missing: summary=%q fix=%q", notes.Summary, notes.Fix)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("no-remote overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})
}

func TestDoctorConfigProblemsAndPolicyConflicts(t *testing.T) {
	t.Run("invalid setting named and config not rewritten by fix", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		cfgPath := filepath.Join(repo.Root, repoConfigFile)
		body := `{"reviewSkill":true,"settings":{"attachStaleWindowDays":99999}}`
		if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.Fix = true
		report := Doctor(repo, opts)
		configCheck := findDoctorCheck(t, report, DoctorCheckConfig)
		if configCheck.Status != DoctorStatusBroken {
			t.Fatalf("config status = %q, want broken (%q)", configCheck.Status, configCheck.Summary)
		}
		if !strings.Contains(configCheck.Summary, "attachStaleWindowDays") || !strings.Contains(configCheck.Summary, "out of range") {
			t.Errorf("config summary = %q, want attachStaleWindowDays out of range", configCheck.Summary)
		}
		if configCheck.AutoFixable || len(report.Fixes) != 0 {
			t.Errorf("config problem was auto-fixed: auto=%v fixes=%+v", configCheck.AutoFixable, report.Fixes)
		}
		if got, err := os.ReadFile(cfgPath); err != nil || string(got) != body {
			t.Errorf("doctor --fix modified committed config (err=%v)", err)
		}
	})

	t.Run("policy conflict names setting and policy in force", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`
		source, rel, commit, sha := newPolicyFixtureRepo(t, policyContent)
		pointer := rulelayers.OrgPolicyPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgPolicyCache(repo.CommonGitDir(), pointer, []byte(policyContent)); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		body := orgPolicyConfigWithSettings(source, rel, commit, sha, `{"attachStaleWindowDays":3}`)
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		configCheck := findDoctorCheck(t, report, DoctorCheckConfig)
		if configCheck.Status != DoctorStatusBroken {
			t.Fatalf("policy conflict config status = %q, want broken (%q)", configCheck.Status, configCheck.Summary)
		}
		for _, want := range []string{"attachStaleWindowDays", "org policy locked value 7", "never clamped"} {
			if !strings.Contains(configCheck.Summary, want) {
				t.Errorf("config conflict summary missing %q: %q", want, configCheck.Summary)
			}
		}
		if !strings.Contains(strings.Join(configCheck.Details, "\n"), "org policy: in force") {
			t.Errorf("config details missing org policy in-force state: %v", configCheck.Details)
		}
	})

	t.Run("policy cache missing or stale warns loudly and is not fetched", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		policyContent := `{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`
		source, rel, commit, sha := newPolicyFixtureRepo(t, policyContent)
		body := orgPolicyConfigJSON(source, rel, commit, sha)
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		configCheck := findDoctorCheck(t, report, DoctorCheckConfig)
		if configCheck.Status != DoctorStatusWarn {
			t.Fatalf("missing policy cache status = %q, want warn (%q)", configCheck.Status, configCheck.Summary)
		}
		if !strings.Contains(configCheck.Summary, "ORG POLICY IS NOT IN FORCE") {
			t.Errorf("missing policy summary = %q, want ORG POLICY IS NOT IN FORCE", configCheck.Summary)
		}
		policyPath, metaPath := rulelayers.PolicyCachePaths(repo.CommonGitDir())
		if _, err := os.Stat(policyPath); !os.IsNotExist(err) {
			t.Errorf("doctor wrote org policy cache at %s", policyPath)
		}
		if _, err := os.Stat(metaPath); !os.IsNotExist(err) {
			t.Errorf("doctor wrote org policy metadata at %s", metaPath)
		}

		// Stale cache: metadata matches a different pinned commit.
		pointer := rulelayers.OrgPolicyPointer{Source: source, Path: rel, Commit: strings.Repeat("f", 40), SHA256: sha}
		// WriteOrgPolicyCache validates pointer sha against the policy bytes;
		// write the cache under a valid pointer, then commit a different pin.
		validPointer := rulelayers.OrgPolicyPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgPolicyCache(repo.CommonGitDir(), validPointer, []byte(policyContent)); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		_ = pointer
		staleBody := orgPolicyConfigJSON(source, rel, strings.Repeat("e", 40), sha)
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(staleBody), 0o644); err != nil {
			t.Fatal(err)
		}
		stale := Doctor(repo, opts)
		staleCheck := findDoctorCheck(t, stale, DoctorCheckConfig)
		if staleCheck.Status != DoctorStatusWarn || !strings.Contains(staleCheck.Summary, "ORG POLICY IS NOT IN FORCE") {
			t.Fatalf("stale policy cache = %q (%q)", staleCheck.Status, staleCheck.Summary)
		}
		if !strings.Contains(strings.Join(staleCheck.Details, "\n"), "stale pin") {
			t.Errorf("stale policy details missing stale pin reason: %v", staleCheck.Details)
		}
	})
}

func TestDoctorOrgRulesCacheStates(t *testing.T) {
	t.Run("configured missing cache warns loudly no fetch", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		body := `{"reviewSkill":true,"orgRules":{"source":"https://127.0.0.1:1/synthetic-org-rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		start := time.Now()
		report := Doctor(repo, opts)
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Errorf("doctor with unreachable org rules pointer took %s (must not fetch/block)", elapsed)
		}
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusWarn {
			t.Fatalf("org rules missing redaction status = %q, want warn (%q)", redaction.Status, redaction.Summary)
		}
		joined := redaction.Summary + "\n" + strings.Join(redaction.Details, "\n")
		if !strings.Contains(joined, "ORG REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("org rules missing detail lacks loud banner:\n%s", joined)
		}
		if !strings.Contains(joined, "cached org rules are missing") {
			t.Errorf("org rules missing detail lacks missing reason:\n%s", joined)
		}
		if redaction.AutoFixable {
			t.Errorf("org rules not in force marked auto-fixable (doctor --fix must not fetch)")
		}
		if _, err := os.Stat(filepath.Join(repo.CommonGitDir(), "promptreceipts", rulelayers.OrgRulesCacheRulesName)); !os.IsNotExist(err) {
			t.Errorf("doctor wrote an org rules cache")
		}
	})

	t.Run("malformed pointer breaks redaction check", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		body := `{"reviewSkill":true,"orgRules":{"source":"https://user:pass@example.invalid/rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusBroken {
			t.Fatalf("malformed orgRules redaction status = %q, want broken (%q)", redaction.Status, redaction.Summary)
		}
		if !strings.Contains(strings.Join(redaction.Details, "\n"), "ORG REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("malformed orgRules detail missing loud banner: %v", redaction.Details)
		}
		if strings.Contains(doctorJSON(t, report), "user:pass") {
			t.Errorf("doctor report leaked orgRules credential from malformed pointer")
		}
		configCheck := findDoctorCheck(t, report, DoctorCheckConfig)
		if configCheck.Status != DoctorStatusBroken {
			t.Errorf("malformed orgRules config status = %q, want broken", configCheck.Status)
		}
	})

	t.Run("stale org rules cache warns loudly and is not fetched", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		rulesContent := setupValidRules("acme")
		source, rel, commit, sha := newRulesFixtureRepo(t, rulesContent)
		cachedPointer := rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgCache(repo.CommonGitDir(), cachedPointer, []byte(rulesContent)); err != nil {
			t.Fatalf("WriteOrgCache: %v", err)
		}
		staleCommit := strings.Repeat("d", 40)
		body := `{"reviewSkill":true,"orgRules":{"source":"` + source + `","path":"` + rel + `","commit":"` + staleCommit + `","sha256":"` + sha + `"}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusWarn {
			t.Fatalf("stale org rules redaction status = %q, want warn (%q)", redaction.Status, redaction.Summary)
		}
		joined := redaction.Summary + "\n" + strings.Join(redaction.Details, "\n")
		for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "stale pin"} {
			if !strings.Contains(joined, want) {
				t.Errorf("stale org rules detail missing %q:\n%s", want, joined)
			}
		}
		if redaction.AutoFixable {
			t.Errorf("stale org rules marked auto-fixable (doctor --fix must not fetch)")
		}
		rulesPath, metaPath := rulelayers.CachePaths(repo.CommonGitDir())
		if got, err := os.ReadFile(rulesPath); err != nil || string(got) != rulesContent {
			t.Errorf("doctor modified org rules cache file (err=%v)", err)
		}
		if _, err := os.Stat(metaPath); err != nil {
			t.Errorf("doctor removed org rules cache metadata: %v", err)
		}
	})

	t.Run("valid cache in force", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		rulesContent := setupValidRules("acme")
		source, rel, commit, sha := newRulesFixtureRepo(t, rulesContent)
		pointer := rulelayers.OrgRulesPointer{Source: source, Path: rel, Commit: commit, SHA256: sha}
		if err := rulelayers.WriteOrgCache(repo.CommonGitDir(), pointer, []byte(rulesContent)); err != nil {
			t.Fatalf("WriteOrgCache: %v", err)
		}
		body := `{"reviewSkill":true,"orgRules":{"source":"` + source + `","path":"` + rel + `","commit":"` + commit + `","sha256":"` + sha + `"}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusOK {
			t.Fatalf("org rules in force status = %q, want ok (%q)", redaction.Status, redaction.Summary)
		}
		if !strings.Contains(strings.Join(redaction.Details, "\n"), "org redaction rules: in force (1 rule(s)") {
			t.Errorf("org rules in force detail missing count: %v", redaction.Details)
		}
	})
}

func TestDoctorRedactionRepoAndLocalLayers(t *testing.T) {
	t.Run("invalid repo rules broken", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		if err := os.WriteFile(filepath.Join(repo.Root, rulelayers.RepoRulesFile), []byte("{bad rules"), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusBroken || !strings.Contains(redaction.Summary, "committed repo redaction rules are invalid") {
			t.Fatalf("invalid repo rules = %q (%q)", redaction.Status, redaction.Summary)
		}
		if !strings.Contains(strings.Join(redaction.Details, "\n"), "REPO REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("invalid repo rules detail missing loud banner: %v", redaction.Details)
		}
		if strings.Contains(doctorJSON(t, report), "{bad rules") {
			t.Errorf("doctor report leaked invalid rules file content")
		}
	})
	t.Run("local debug override noted valid and invalid", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		samplesPath := filepath.Join(t.TempDir(), "local-rules.json")
		if err := os.WriteFile(samplesPath, []byte(setupValidRules("local")), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv(rulelayers.EnvRulesFile, samplesPath)
		report := Doctor(repo, opts)
		redaction := findDoctorCheck(t, report, DoctorCheckRedaction)
		if redaction.Status != DoctorStatusOK {
			t.Fatalf("valid local override status = %q (%q)", redaction.Status, redaction.Summary)
		}
		if !strings.Contains(strings.Join(redaction.Details, "\n"), "PROMPTRECEIPTS_RULES_FILE is set (1 rule(s)") {
			t.Errorf("valid local override not noted: %v", redaction.Details)
		}
		t.Setenv(rulelayers.EnvRulesFile, filepath.Join(t.TempDir(), "missing-rules.json"))
		missing := Doctor(repo, opts)
		redactionMissing := findDoctorCheck(t, missing, DoctorCheckRedaction)
		if redactionMissing.Status != DoctorStatusWarn {
			t.Fatalf("invalid local override status = %q, want warn", redactionMissing.Status)
		}
		if !strings.Contains(strings.Join(redactionMissing.Details, "\n"), "LOCAL REDACTION RULES ARE NOT IN FORCE") {
			t.Errorf("invalid local override detail missing loud banner: %v", redactionMissing.Details)
		}
	})
}

func TestDoctorCaptureSpoolStates(t *testing.T) {
	t.Run("invalid spool broken and never rewritten or echoed", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		raw := `{"entries":[{"schemaVersion":"promptreceipts-log/0.2","entryId":"SENTINEL-DOCTOR-SPOOL","prompt":"SENTINEL-DOCTOR-PROMPT-SECRET","conversation":{"source":"opencode","id":"ses_x"},"sequence":1,"timestamp":"2026-01-01T00:00:00Z","model":{"name":"m","version":"1","rawId":"m"}}`
		path := transport.PendingPath(repo)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.Fix = true
		report := Doctor(repo, opts)
		capture := findDoctorCheck(t, report, DoctorCheckCapture)
		if capture.Status != DoctorStatusBroken {
			t.Fatalf("invalid spool capture status = %q, want broken (%q)", capture.Status, capture.Summary)
		}
		if !strings.Contains(capture.Summary, "invalid or unreadable") {
			t.Errorf("invalid spool summary = %q", capture.Summary)
		}
		if capture.AutoFixable || len(report.Fixes) != 0 {
			t.Errorf("invalid spool auto-fixed: auto=%v fixes=%+v", capture.AutoFixable, report.Fixes)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != raw {
			t.Errorf("doctor --fix changed pending spool (err=%v)", err)
		}
		if strings.Contains(doctorJSON(t, report), "SENTINEL-DOCTOR") {
			t.Errorf("doctor report leaked spool prompt/entry content")
		}
	})
	t.Run("invalid entry diagnosed field-only", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		entry := doctorEntry("e1", "SENTINEL-DOCTOR-PROMPT-SECRET", -time.Hour)
		entry.SchemaVersion = "promptreceipts-log/9.9"
		writeDoctorPending(t, repo, entry)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		capture := findDoctorCheck(t, report, DoctorCheckCapture)
		if capture.Status != DoctorStatusBroken || !strings.Contains(capture.Summary, "invalid") {
			t.Fatalf("invalid entry capture = %q (%q)", capture.Status, capture.Summary)
		}
		if !strings.Contains(strings.Join(capture.Details, "\n"), "schemaVersion") {
			t.Errorf("invalid entry detail does not name field: %v", capture.Details)
		}
		if strings.Contains(doctorJSON(t, report), "SENTINEL-DOCTOR") {
			t.Errorf("doctor report leaked prompt content")
		}
	})
	t.Run("valid pending spool count shown without content", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		writeDoctorPending(t, repo, doctorEntry("e1", "SENTINEL-DOCTOR-PROMPT-ONE", -time.Hour), doctorEntry("e2", "SENTINEL-DOCTOR-PROMPT-TWO", -2*time.Hour))
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		capture := findDoctorCheck(t, report, DoctorCheckCapture)
		if capture.Status != DoctorStatusOK {
			t.Errorf("valid spool capture status = %q, want ok", capture.Status)
		}
		if !strings.Contains(strings.Join(capture.Details, "\n"), "pending spool: present, 2 valid entry(ies)") {
			t.Errorf("valid spool details missing count: %v", capture.Details)
		}
		if strings.Contains(doctorJSON(t, report), "SENTINEL-DOCTOR") {
			t.Errorf("doctor report leaked prompt content")
		}
	})
	t.Run("all-stale spool warns with effective window", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		stale := doctorEntry("e1", "synthetic stale prompt", -31*24*time.Hour)
		writeDoctorPending(t, repo, stale)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		capture := findDoctorCheck(t, report, DoctorCheckCapture)
		if capture.Status != DoctorStatusWarn {
			t.Fatalf("stale spool capture status = %q, want warn (%q)", capture.Status, capture.Summary)
		}
		if !strings.Contains(capture.Summary, "30-day stale window") {
			t.Errorf("stale spool summary missing window: %q", capture.Summary)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("stale spool overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})
}

func TestDoctorLastCommitStates(t *testing.T) {
	t.Run("consistent note and trailer ok", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		body, _ := logschema.EncodeContainer([]logschema.Entry{doctorEntry("e1", "synthetic prompt", -time.Hour)})
		doctorCommitWithNote(t, repo, body, true, "")
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusOK || report.Status != DoctorOverallHealthy {
			t.Errorf("consistent last commit = %q overall %q (%q)", last.Status, report.Status, last.Summary)
		}
	})
	t.Run("hash mismatch warns", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		body, _ := logschema.EncodeContainer([]logschema.Entry{doctorEntry("e1", "synthetic prompt", -time.Hour)})
		doctorCommitWithNote(t, repo, body, true, "sha256:"+strings.Repeat("c", 64))
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusWarn || !strings.Contains(last.Summary, "trailer hash does not match") {
			t.Fatalf("hash mismatch = %q (%q)", last.Status, last.Summary)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("hash mismatch overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})
	t.Run("note without trailer broken", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		body, _ := logschema.EncodeContainer([]logschema.Entry{doctorEntry("e1", "synthetic prompt", -time.Hour)})
		doctorCommitWithNote(t, repo, body, false, "")
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusBroken || !strings.Contains(last.Summary, "has no Promptreceipts trailer") {
			t.Fatalf("note only = %q (%q)", last.Status, last.Summary)
		}
	})
	t.Run("trailer without note broken", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		doctorCommitWithNote(t, repo, nil, true, "")
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusBroken || !strings.Contains(last.Summary, "no prompt log note attached") {
			t.Fatalf("trailer only = %q (%q)", last.Status, last.Summary)
		}
	})
	t.Run("malformed note broken", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		body := []byte("{not a container")
		doctorCommitWithNote(t, repo, body, true, "")
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusBroken || !strings.Contains(last.Summary, "not a valid promptreceipts container") {
			t.Fatalf("malformed note = %q (%q)", last.Status, last.Summary)
		}
	})
	t.Run("no note and no trailer explains missing/new capture as degraded", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "ordinary commit")
		report := Doctor(repo, doctorPrivateOptions())
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusWarn {
			t.Fatalf("no log last commit status = %q, want warn (%q)", last.Status, last.Summary)
		}
		if !strings.Contains(last.Summary, "capture found no new human prompts") {
			t.Errorf("no log explanation missing capture wording: %q", last.Summary)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("no log overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})
	t.Run("merge commit explains merge skip", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		mainBranch := setupGitRun(t, repo.Root, "symbolic-ref", "--short", "HEAD")
		setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "base")
		setupGitRun(t, repo.Root, "checkout", "-q", "-b", "feature")
		setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "feature")
		setupGitRun(t, repo.Root, "checkout", "-q", mainBranch)
		setupGitRun(t, repo.Root, "commit", "--allow-empty", "-m", "main")
		writeDoctorPending(t, repo, doctorEntry("e1", "synthetic pending prompt", -time.Hour))
		setupGitRun(t, repo.Root, "merge", "--no-ff", "-q", "feature", "-m", "merge feature")
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		last := findDoctorCheck(t, report, DoctorCheckLastCommit)
		if last.Status != DoctorStatusWarn || !strings.Contains(last.Summary, "merge commit") || !strings.Contains(last.Summary, "skipped on merge commits") {
			t.Fatalf("merge last commit = %q (%q)", last.Status, last.Summary)
		}
	})
}

func TestDoctorVisibilityAcknowledgmentStates(t *testing.T) {
	setupAckConfig := func(t *testing.T, repo gitutil.Repo, ackRepository string) {
		t.Helper()
		body := `{"reviewSkill":true,"publicRepoAcknowledgment":{"acknowledged":true,"repository":"` + ackRepository + `","risk":` + quoteJSON(t, PublicRepoRiskStatement) + `}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("public missing ack broken and fix names repository", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.VisibilityDetector = staticVisibility(VisibilityPublic)
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusBroken {
			t.Fatalf("public missing ack = %q, want broken (%q)", vis.Status, vis.Summary)
		}
		expected := acceptFor(repo)
		if !strings.Contains(vis.Summary, "no committed public-repo acknowledgment") || !strings.Contains(vis.Fix, "--accept-public-repo") || !strings.Contains(vis.Fix, expected) {
			t.Errorf("public missing ack summary/fix = %q / %q, want expected name %q", vis.Summary, vis.Fix, expected)
		}
		if vis.AutoFixable {
			t.Errorf("missing ack marked auto-fixable (doctor --fix must not write acknowledgment)")
		}
	})
	t.Run("public valid ack consistent", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		expected := acceptFor(repo)
		setupAckConfig(t, repo, expected)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.VisibilityDetector = staticVisibility(VisibilityPublic)
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusOK {
			t.Errorf("public valid ack = %q (%q)", vis.Status, vis.Summary)
		}
	})
	t.Run("public wrong ack mismatch named", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		setupAckConfig(t, repo, "old/name")
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.VisibilityDetector = staticVisibility(VisibilityPublic)
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusBroken || !strings.Contains(vis.Summary, "old/name") || !strings.Contains(vis.Summary, acceptFor(repo)) {
			t.Errorf("public wrong ack = %q (%q), want old/new names", vis.Status, vis.Summary)
		}
	})
	t.Run("unknown visibility treated as public broken without ack", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		opts := doctorPrivateOptions()
		opts.Executable = exe
		opts.VisibilityDetector = staticVisibility(VisibilityUnknown)
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusBroken || !strings.Contains(vis.Summary, "unknown (treated as public)") {
			t.Errorf("unknown missing ack = %q (%q)", vis.Status, vis.Summary)
		}
		if report.Visibility != string(VisibilityUnknown) {
			t.Errorf("report visibility = %q, want unknown", report.Visibility)
		}
	})
	t.Run("private wrong ack warns mismatch", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		setupAckConfig(t, repo, "old/name")
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusWarn || !strings.Contains(vis.Summary, "old/name") {
			t.Fatalf("private wrong ack = %q (%q), want warn naming old/name", vis.Status, vis.Summary)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("private wrong ack overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})
	t.Run("malformed ack broken", func(t *testing.T) {
		repo, exe := newDoctorFixture(t)
		body := `{"reviewSkill":true,"publicRepoAcknowledgment":{"acknowledged":true,"repository":"x","risk":""}}`
		if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts := doctorPrivateOptions()
		opts.Executable = exe
		report := Doctor(repo, opts)
		vis := findDoctorCheck(t, report, DoctorCheckVisibility)
		if vis.Status != DoctorStatusBroken || !strings.Contains(vis.Summary, "malformed") {
			t.Errorf("malformed ack = %q (%q)", vis.Status, vis.Summary)
		}
	})
}

func TestDoctorVisibilityAPIWithHttptest(t *testing.T) {
	repo := newTempRepo(t)
	setupGitRun(t, repo.Root, "config", "user.name", "Test User")
	setupGitRun(t, repo.Root, "config", "user.email", "test@example.com")
	setupGitRun(t, repo.Root, "remote", "add", "origin", "https://github.com/acme/widgets")

	env := map[string]string{"GITHUB_TOKEN": "ghp_synthetic_doctor_probe_token"}
	var gotAuth string
	statusBody := `{"private":false,"visibility":"public"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/repos/acme/widgets" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(statusBody))
	}))
	t.Cleanup(srv.Close)
	api := visibilityAPI{
		client:     srv.Client(),
		githubBase: srv.URL,
		azureBase:  srv.URL,
		getenv:     func(key string) string { return env[key] },
		timeout:    2 * time.Second,
	}
	opts := DoctorOptions{binaryProbe: doctorTestProbe, visibilityAPI: &api}
	report := Doctor(repo, opts)
	if gotAuth != "Bearer ghp_synthetic_doctor_probe_token" {
		t.Errorf("visibility API auth header = %q, want synthetic bearer token", gotAuth)
	}
	vis := findDoctorCheck(t, report, DoctorCheckVisibility)
	if !strings.Contains(vis.Summary, "acme/widgets") || !strings.Contains(vis.Summary, "no committed public-repo acknowledgment") {
		t.Errorf("public visibility check summary = %q, want repository name and missing acknowledgment", vis.Summary)
	}
	if !strings.Contains(vis.Fix, "--accept-public-repo") || !strings.Contains(vis.Fix, "acme/widgets") {
		t.Errorf("public visibility fix = %q, want --accept-public-repo acme/widgets", vis.Fix)
	}

	// Private visibility with no acknowledgment is consistent/ok.
	statusBody = `{"private":true,"visibility":"private"}`
	privateReport := Doctor(repo, opts)
	privateVis := findDoctorCheck(t, privateReport, DoctorCheckVisibility)
	if privateVis.Status != DoctorStatusOK || !strings.Contains(privateVis.Summary, "Detectable private repository") {
		t.Errorf("private visibility check = %q (%q)", privateVis.Status, privateVis.Summary)
	}
	if strings.Contains(doctorJSON(t, report), "ghp_synthetic_doctor_probe_token") {
		t.Errorf("doctor report leaked the visibility token")
	}
}

func TestDoctorVisibilityCheckBoundedByConfiguredTimeout(t *testing.T) {
	repo := newTempRepo(t)
	if err := os.WriteFile(filepath.Join(repo.Root, repoConfigFile), []byte(`{"settings":{"visibilityCheckTimeoutSeconds":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	deadlineSeen := false
	start := time.Now()
	opts := DoctorOptions{
		binaryProbe: doctorTestProbe,
		VisibilityDetector: func(ctx context.Context, _ RemoteIdentity) Visibility {
			_, ok := ctx.Deadline()
			deadlineSeen = ok
			<-ctx.Done()
			return VisibilityUnknown
		},
	}
	report := Doctor(repo, opts)
	elapsed := time.Since(start)
	if !deadlineSeen {
		t.Errorf("visibility detector context had no deadline")
	}
	if elapsed < 300*time.Millisecond || elapsed > 4*time.Second {
		t.Errorf("doctor visibility check elapsed = %s, want bounded by ~1s configured timeout", elapsed)
	}
	vis := findDoctorCheck(t, report, DoctorCheckVisibility)
	if !strings.Contains(strings.Join(vis.Details, "\n"), "check timeout 1s, source: repo") {
		t.Errorf("visibility details missing configured timeout/source: %v", vis.Details)
	}
}

func writeDoctorWatermark(t *testing.T, repo gitutil.Repo, wm capture.Watermark) string {
	t.Helper()
	path := capture.WatermarkPath(repo.CommonGitDir())
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(wm)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDoctorCaptureChecksWatermarkStatesOverridesAndLocations(t *testing.T) {
	fixedNow := time.Date(2026, 12, 28, 6, 0, 0, 0, time.UTC)
	baseOpts := func() DoctorOptions {
		opts := doctorPrivateOptions()
		opts.now = func() time.Time { return fixedNow }
		return opts
	}

	t.Run("stale watermark fixture warns stuck capture", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		staleAt := fixedNow.Add(-40 * 24 * time.Hour)
		stamp := staleAt.Format(time.RFC3339)
		writeDoctorWatermark(t, repo, capture.Watermark{
			SchemaVersion: capture.WatermarkSchemaVersion,
			UpdatedAt:     stamp,
			LastSyncAt:    stamp,
			Conversations: map[string]capture.ConversationState{
				"opencode/ses_old": {Source: "opencode", ConversationID: "ses_old", LastEntryID: "msg_old", LastSequence: 1, UpdatedAt: stamp},
			},
		})
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn {
			t.Fatalf("stale watermark capture status = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		joined := strings.Join(captureCheck.Details, "\n")
		if !strings.Contains(joined, "capture watermark staleness") || !strings.Contains(captureCheck.Summary, "stale") {
			t.Errorf("stale watermark details/summary missing staleness: %v | %q", captureCheck.Details, captureCheck.Summary)
		}
		if !strings.Contains(captureCheck.Fix, "new commit") {
			t.Errorf("stale watermark fix = %q", captureCheck.Fix)
		}
		if report.Status != DoctorOverallDegraded || report.ExitCode != DoctorExitDegraded {
			t.Errorf("stale watermark overall = %q/%d, want degraded/1", report.Status, report.ExitCode)
		}
	})

	t.Run("watermark timestamp in the future is ahead of reality", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		future := fixedNow.Add(3 * time.Hour).Format(time.RFC3339)
		writeDoctorWatermark(t, repo, capture.Watermark{
			SchemaVersion: capture.WatermarkSchemaVersion,
			UpdatedAt:     future,
			LastSyncAt:    future,
			Conversations: map[string]capture.ConversationState{},
		})
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "ahead of reality") {
			t.Errorf("future watermark check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		if !strings.Contains(strings.Join(captureCheck.Details, "\n"), "in the future") {
			t.Errorf("future watermark details = %v", captureCheck.Details)
		}
	})

	t.Run("watermark referencing missing Copilot session file is ahead", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		stamp := fixedNow.Add(-time.Minute).Format(time.RFC3339)
		missingFile := filepath.Join(t.TempDir(), "gone-session.jsonl")
		copilotCursor, err := json.Marshal(map[string]any{
			"filePath": missingFile, "fileSize": 10, "lastSequence": 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		writeDoctorWatermark(t, repo, capture.Watermark{
			SchemaVersion: capture.WatermarkSchemaVersion,
			UpdatedAt:     stamp,
			LastSyncAt:    stamp,
			Conversations: map[string]capture.ConversationState{
				"copilot/session-gone": {
					Source: "copilot", ConversationID: "session-gone", UpdatedAt: stamp,
					Cursor: copilotCursor,
				},
			},
		})
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "ahead of reality") {
			t.Errorf("missing copilot file watermark check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		if !strings.Contains(strings.Join(captureCheck.Details, "\n"), "Copilot session file that no longer exists") {
			t.Errorf("missing copilot file details = %v", captureCheck.Details)
		}
	})

	t.Run("invalid watermark warns and doctor stays read-only", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		path := capture.WatermarkPath(repo.CommonGitDir())
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		invalid := []byte(`{"schemaVersion":"wrong","conversations":[]}`)
		if err := os.WriteFile(path, invalid, 0o644); err != nil {
			t.Fatal(err)
		}
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "watermark") {
			t.Errorf("invalid watermark check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		if !strings.Contains(strings.Join(captureCheck.Details, "\n"), "invalid or unreadable") {
			t.Errorf("invalid watermark details = %v", captureCheck.Details)
		}
		if !strings.Contains(captureCheck.Fix, "Remove or repair") {
			t.Errorf("invalid watermark fix = %q", captureCheck.Fix)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(invalid) {
			t.Errorf("doctor modified the watermark (err=%v)", err)
		}
	})

	t.Run("OpenCode watermark cursor ahead of session data warns", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		dbPath := filepath.Join(t.TempDir(), "opencode-doctor.db")
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		for _, stmt := range []string{
			`CREATE TABLE session_v2 (id TEXT PRIMARY KEY, parent_id TEXT, directory TEXT, title TEXT, version TEXT, model TEXT, time_created INTEGER, time_updated INTEGER)`,
			`CREATE TABLE session_message (id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER, time_created INTEGER, time_updated INTEGER, data TEXT)`,
		} {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatal(err)
			}
		}
		nowMs := fixedNow.Add(-2 * time.Hour).UnixMilli()
		if _, err := db.Exec(`INSERT INTO session_v2 VALUES (?,?,?,?,?,?,?,?)`, "ses_ahead", nil, repo.Root, "", "2.4.3", "", nowMs, nowMs); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO session_message VALUES (?,?,?,?,?,?,?)`, "msg_1", "ses_ahead", "user", 1, nowMs, nowMs, `{"text":"synthetic ahead fixture"}`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		stamp := fixedNow.Add(-time.Minute).Format(time.RFC3339)
		openCodeCursor, err := json.Marshal(map[string]any{
			"lastRowSeq": 5, "messageCount": 1, "lastMessageUpdate": nowMs, "lastMessageSeq": 5,
		})
		if err != nil {
			t.Fatal(err)
		}
		writeDoctorWatermark(t, repo, capture.Watermark{
			SchemaVersion: capture.WatermarkSchemaVersion,
			UpdatedAt:     stamp,
			LastSyncAt:    stamp,
			Conversations: map[string]capture.ConversationState{
				"opencode/ses_ahead": {
					Source: "opencode", ConversationID: "ses_ahead", UpdatedAt: stamp,
					Cursor: openCodeCursor,
				},
			},
		})
		opts := baseOpts()
		opts.ProviderLocations = map[string][]string{capture.SourceOpenCode: {dbPath}}
		report := Doctor(repo, opts)
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "ahead of reality") {
			t.Errorf("ahead OpenCode watermark check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		joined := strings.Join(captureCheck.Details, "\n")
		if !strings.Contains(joined, "message cursor is ahead") {
			t.Errorf("ahead OpenCode watermark details = %v", captureCheck.Details)
		}
	})

	t.Run("missing configured Copilot user-data override warns loudly as missing log", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		missing := filepath.Join(t.TempDir(), "not-mounted-code")
		opts := baseOpts()
		opts.ProviderLocations = map[string][]string{capture.SourceCopilot: {missing}}
		report := Doctor(repo, opts)
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "missing log") {
			t.Errorf("missing override check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		joined := strings.Join(captureCheck.Details, "\n")
		if !strings.Contains(joined, "configured VS Code user-data override missing") {
			t.Errorf("missing override details = %v", captureCheck.Details)
		}
		if !strings.Contains(captureCheck.Fix, capture.CopilotUserDataDirConfigKey) || strings.TrimSpace(captureCheck.Fix) == "." {
			t.Errorf("missing override fix = %q", captureCheck.Fix)
		}
	})

	t.Run("empty Copilot user-data override produces warning and real fix", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		setupGitRun(t, repo.Root, "config", "--local", "--add", capture.CopilotUserDataDirConfigKey, "")
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "empty value") {
			t.Errorf("empty override check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		if strings.TrimSpace(captureCheck.Fix) == "." || !strings.Contains(captureCheck.Fix, capture.CopilotUserDataDirConfigKey) {
			t.Errorf("empty override fix = %q, want real fix naming the config key", captureCheck.Fix)
		}
	})

	t.Run("copilotide-only Copilot user-data override produces warning and real fix", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		setupGitRun(t, repo.Root, "config", "--local", "--add", capture.CopilotUserDataDirConfigKey, "copilotide:")
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "empty value") {
			t.Errorf("empty copilotide override check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		if strings.TrimSpace(captureCheck.Fix) == "." || !strings.Contains(captureCheck.Fix, capture.CopilotUserDataDirConfigKey) {
			t.Errorf("empty copilotide override fix = %q, want real fix naming the config key", captureCheck.Fix)
		}
	})

	t.Run("in-memory OpenCode shows in-memory detail and fix", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		t.Setenv("OPENCODE_DB", ":memory:")
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn {
			t.Errorf("in-memory capture status = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		joined := strings.Join(captureCheck.Details, "\n")
		if !strings.Contains(joined, "in-memory only") || !strings.Contains(joined, "OPENCODE_DB=:memory:") {
			t.Errorf("in-memory detail missing: %v", captureCheck.Details)
		}
		if strings.TrimSpace(captureCheck.Fix) == "." || !strings.Contains(captureCheck.Fix, "OPENCODE_DB") {
			t.Errorf("in-memory fix = %q, want real fix naming OPENCODE_DB", captureCheck.Fix)
		}
	})

	t.Run("missing watermark timestamp produces warning and real fix", func(t *testing.T) {
		repo, _ := newDoctorFixture(t)
		writeDoctorWatermark(t, repo, capture.Watermark{
			SchemaVersion: capture.WatermarkSchemaVersion,
			Conversations: map[string]capture.ConversationState{},
		})
		report := Doctor(repo, baseOpts())
		captureCheck := findDoctorCheck(t, report, DoctorCheckCapture)
		if captureCheck.Status != DoctorStatusWarn || !strings.Contains(captureCheck.Summary, "no updated timestamp") {
			t.Errorf("missing timestamp check = %q (%q)", captureCheck.Status, captureCheck.Summary)
		}
		joined := strings.Join(captureCheck.Details, "\n")
		if !strings.Contains(joined, "(no timestamp)") {
			t.Errorf("missing timestamp detail = %v", captureCheck.Details)
		}
		if strings.TrimSpace(captureCheck.Fix) == "." || !strings.Contains(captureCheck.Fix, "capture watermark") {
			t.Errorf("missing timestamp fix = %q, want real fix naming capture watermark", captureCheck.Fix)
		}
	})
}
