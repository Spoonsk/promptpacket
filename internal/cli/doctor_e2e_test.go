package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/setup"
	"github.com/Spoonsk/promptreceipts/internal/skill"
)

type cliDoctorJSON struct {
	SchemaVersion  string `json:"schemaVersion"`
	Status         string `json:"status"`
	ExitCode       int    `json:"exitCode"`
	RepoRoot       string `json:"repoRoot"`
	RepositoryName string `json:"repositoryName"`
	Visibility     string `json:"visibility"`
	Checks         []struct {
		ID          string   `json:"id"`
		Title       string   `json:"title"`
		Status      string   `json:"status"`
		Summary     string   `json:"summary"`
		Fix         string   `json:"fix"`
		AutoFixable bool     `json:"autoFixable"`
		Details     []string `json:"details"`
	} `json:"checks"`
	Fixes []struct {
		Step        int    `json:"step"`
		CheckID     string `json:"checkId"`
		Description string `json:"description"`
		Applied     bool   `json:"applied"`
		Reason      string `json:"reason"`
	} `json:"fixes"`
	Deferred []string `json:"deferred"`
}

func parseCliDoctorJSON(t *testing.T, out string) cliDoctorJSON {
	t.Helper()
	var rep cliDoctorJSON
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor --json output invalid: %v\n%s", err, out)
	}
	return rep
}

func (r cliDoctorJSON) check(t *testing.T, id string) (status, summary, fix string, auto bool, details []string) {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c.Status, c.Summary, c.Fix, c.AutoFixable, c.Details
		}
	}
	t.Fatalf("doctor JSON has no check %q", id)
	return "", "", "", false, nil
}

func newDoctorE2EHealthy(t *testing.T) *testRepo {
	t.Helper()
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.commit("Base", map[string]string{"base.txt": "base\n"})
	r.initWired()
	const syntheticPrompt = "Synthetic doctor prompt SENTINEL-DOCTOR-PROMPT with fake key sk-CORPUSfakekey000000000000000000000000"
	r.writePending(e2eEntry("doc-e1", "opencode", "ses_doctor", 1, syntheticPrompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	r.commit("Doctor log commit", map[string]string{"log.txt": "log\n"})
	return r
}

func snapshotDoctorRepo(t *testing.T, r *testRepo) map[string]string {
	t.Helper()
	snap := map[string]string{}
	readOptional := func(key, path string) {
		data, err := os.ReadFile(path)
		if err == nil {
			snap[key] = string(data)
			return
		}
		if os.IsNotExist(err) {
			snap[key] = "<absent>"
			return
		}
		t.Fatalf("snapshot %s: %v", key, err)
	}
	readOptional("config", filepath.Join(r.dir, ".promptreceipts.json"))
	readOptional("pending", r.pendingPath())
	hooksDir := r.hooksDir()
	if entries, err := os.ReadDir(hooksDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			readOptional("hook:"+e.Name(), filepath.Join(hooksDir, e.Name()))
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("snapshot hooks: %v", err)
	}
	snap["gitconfig"] = r.git("config", "--local", "--list")
	snap["notesrefs"] = r.git("for-each-ref", "refs/notes")
	for _, h := range skill.Harnesses {
		readOptional("skill:"+h.RelativePath, filepath.Join(r.dir, filepath.FromSlash(h.RelativePath)))
	}
	return snap
}

func assertDoctorSnapshotsEqual(t *testing.T, before, after map[string]string, context string) {
	t.Helper()
	for key, want := range before {
		got, ok := after[key]
		if !ok {
			t.Errorf("%s: snapshot key %s disappeared", context, key)
			continue
		}
		if got != want {
			t.Errorf("%s: snapshot key %s changed", context, key)
		}
	}
	for key := range after {
		if _, ok := before[key]; !ok {
			t.Errorf("%s: snapshot key %s appeared", context, key)
		}
	}
}

func doctorAckConfig(base, extra string) string {
	risk, _ := json.Marshal(setup.PublicRepoRiskStatement)
	body := fmt.Sprintf(`{"reviewSkill":true,"publicRepoAcknowledgment":{"acknowledged":true,"repository":%q,"risk":%s}}`, base, risk)
	if extra == "" {
		return body
	}
	return strings.TrimSuffix(body, "}") + "," + extra + "}"
}

func TestE2EDoctorHealthyPlainJSONHelpAndUsage(t *testing.T) {
	r := newDoctorE2EHealthy(t)
	base := filepath.Base(filepath.Clean(r.dir))

	plain := r.cli("doctor")
	if plain.code != 0 || plain.stderr != "" {
		t.Fatalf("doctor healthy = code %d stderr %q\nstdout:\n%s", plain.code, plain.stderr, plain.stdout)
	}
	for _, want := range []string{
		"promptreceipts doctor: repository ",
		"Overall: HEALTHY",
		"Git hooks:",
		"Git notes configuration:",
		"Prompt capture:",
		"capture integration: active",
		"stale-entry window (attachStaleWindowDays): 30 days (source: default)",
		"opencode session database:",
		"VS Code Copilot workspaceStorage:",
		"capture watermark:",
		"Redaction layers:",
		"Configuration:",
		"Last commit:",
		"Repository visibility and public-repo acknowledgment:",
	} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("doctor plain output missing %q:\n%s", want, plain.stdout)
		}
	}
	for _, forbid := range []string{"Deferred capture-dependent checks", "not implemented yet"} {
		if strings.Contains(plain.stdout, forbid) {
			t.Errorf("doctor plain output still contains %q:\n%s", forbid, plain.stdout)
		}
	}
	for _, secret := range []string{"SENTINEL-DOCTOR-PROMPT", "CORPUSfakekey", "sk-CORPUS"} {
		if strings.Contains(plain.stdout, secret) || strings.Contains(plain.stderr, secret) {
			t.Errorf("doctor plain output leaked %q", secret)
		}
	}
	if strings.Contains(plain.stdout, "Safe repairs are available") {
		t.Errorf("healthy doctor output advertised repairs:\n%s", plain.stdout)
	}

	js := r.cli("doctor", "--json")
	if js.code != 0 || js.stderr != "" {
		t.Fatalf("doctor --json healthy = code %d stderr %q", js.code, js.stderr)
	}
	rep := parseCliDoctorJSON(t, js.stdout)
	if rep.SchemaVersion != "promptreceipts-doctor/0.1" {
		t.Errorf("schemaVersion = %q", rep.SchemaVersion)
	}
	if rep.Status != "healthy" || rep.ExitCode != 0 {
		t.Errorf("status/exit = %q/%d, want healthy/0", rep.Status, rep.ExitCode)
	}
	if rep.RepoRoot == "" || rep.RepositoryName != base || rep.Visibility != "unknown" {
		t.Errorf("repo metadata = root %q name %q visibility %q", rep.RepoRoot, rep.RepositoryName, rep.Visibility)
	}
	if len(rep.Checks) != 7 {
		t.Errorf("checks = %d, want 7", len(rep.Checks))
	}
	wantIDs := []string{"hooks", "git-notes-config", "capture", "redaction", "configuration", "last-commit", "visibility-acknowledgment"}
	for i, want := range wantIDs {
		if i >= len(rep.Checks) || rep.Checks[i].ID != want {
			t.Errorf("check %d = %q, want %q", i, rep.Checks[i].ID, want)
		}
	}
	status, summary, _, auto, details := rep.check(t, "capture")
	if status != "ok" || !strings.Contains(summary, "Prompt capture is healthy") || auto {
		t.Errorf("capture check = %q %q auto=%v", status, summary, auto)
	}
	joinedCapture := strings.Join(details, "\n")
	for _, want := range []string{"pending spool: not present", "opencode session database:", "VS Code Copilot workspaceStorage:", "capture watermark:", "capture integration: active"} {
		if !strings.Contains(joinedCapture, want) {
			t.Errorf("capture details missing %q: %v", want, details)
		}
	}
	lastStatus, lastSummary, _, _, _ := rep.check(t, "last-commit")
	if lastStatus != "ok" || !strings.Contains(lastSummary, "matching Promptreceipts trailer") {
		t.Errorf("last-commit = %q %q", lastStatus, lastSummary)
	}
	if len(rep.Fixes) != 0 {
		t.Errorf("healthy JSON fixes = %+v, want empty", rep.Fixes)
	}
	if len(rep.Deferred) != 0 {
		t.Errorf("JSON deferred = %v, want empty (capture checks are live)", rep.Deferred)
	}
	for _, secret := range []string{"SENTINEL-DOCTOR-PROMPT", "CORPUSfakekey", "sk-CORPUS"} {
		if strings.Contains(js.stdout, secret) {
			t.Errorf("doctor --json leaked %q", secret)
		}
	}

	// Healthy --fix is a no-op and writes nothing.
	before := snapshotDoctorRepo(t, r)
	fix := r.cli("doctor", "--fix")
	if fix.code != 0 || fix.stderr != "" {
		t.Fatalf("doctor --fix healthy = code %d stderr %q", fix.code, fix.stderr)
	}
	if !strings.Contains(fix.stdout, "Applied safe repairs: none were needed.") {
		t.Errorf("healthy --fix output missing no-repairs notice:\n%s", fix.stdout)
	}
	assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "healthy --fix")

	help := r.cli("doctor", "--help")
	if help.code != 0 || help.stderr != "" {
		t.Fatalf("doctor --help = code %d stderr %q", help.code, help.stderr)
	}
	for _, want := range []string{
		"promptreceipts doctor — diagnose why no prompt log was attached",
		"Usage:",
		"promptreceipts doctor [--json] [--fix]",
		"Exit codes:",
		"0  healthy",
		"1  degraded",
		"2  usage error",
		"3  broken",
		"docs/doctor.md",
		"capture watermark state",
		"Remote-SSH",
		"never writes committed config",
		"Never prints",
		"secrets, credentials or org/rules patterns",
	} {
		if !strings.Contains(help.stdout, want) {
			t.Errorf("doctor help missing %q:\n%s", want, help.stdout)
		}
	}

	badFlag := r.cli("doctor", "--nope")
	if badFlag.code != 2 || badFlag.stdout != "" || !strings.Contains(badFlag.stderr, "unknown flag") {
		t.Errorf("doctor --nope = (%d, %q, %q), want exit 2 unknown flag", badFlag.code, badFlag.stdout, badFlag.stderr)
	}
	badArg := r.cli("doctor", "extra")
	if badArg.code != 2 || badArg.stdout != "" || !strings.Contains(badArg.stderr, "unexpected argument") {
		t.Errorf("doctor extra = (%d, %q, %q), want exit 2 unexpected argument", badArg.code, badArg.stdout, badArg.stderr)
	}
	outside := runCmdE2E(t, e2eBinary, t.TempDir(), r.env, nil, "doctor")
	if outside.code != 3 || outside.stdout != "" || !strings.Contains(outside.stderr, "not a git work tree") {
		t.Errorf("doctor outside work tree = (%d, %q, %q), want exit 3 not a git work tree", outside.code, outside.stdout, outside.stderr)
	}
}

func TestE2EDoctorReadOnlyNoWritesAndFixAnnouncedReversible(t *testing.T) {
	r := newDoctorE2EHealthy(t)
	hooksDir := r.hooksDir()
	hookPath := filepath.Join(hooksDir, "commit-msg")
	content, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	dead := filepath.Join(t.TempDir(), "missing-promptreceipts-bin")
	broken := strings.Replace(string(content), filepath.ToSlash(e2eBinary), filepath.ToSlash(dead), 1)
	if broken == string(content) {
		t.Fatalf("test fixture did not rewrite commit-msg hook binary path")
	}
	if err := os.WriteFile(hookPath, []byte(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("config", "--local", "--unset-all", "remote.origin.fetch")

	before := snapshotDoctorRepo(t, r)
	plain := r.cli("doctor")
	if plain.code != 3 || plain.stderr != "" {
		t.Fatalf("broken doctor = code %d stderr %q\nstdout:\n%s", plain.code, plain.stderr, plain.stdout)
	}
	for _, want := range []string{
		"Overall: BROKEN",
		"commit-msg hook points at a missing binary",
		filepath.ToSlash(dead),
		"missing notes fetch refspec",
		"Safe repairs are available",
		"promptreceipts doctor --fix",
		"fix:",
	} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("broken doctor output missing %q:\n%s", want, plain.stdout)
		}
	}
	assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "read-only broken doctor")

	js := r.cli("doctor", "--json")
	if js.code != 3 {
		t.Fatalf("broken doctor --json code = %d, want 3", js.code)
	}
	rep := parseCliDoctorJSON(t, js.stdout)
	if rep.Status != "broken" || rep.ExitCode != 3 {
		t.Errorf("JSON broken status/exit = %q/%d", rep.Status, rep.ExitCode)
	}
	hooksStatus, _, hooksFix, hooksAuto, _ := rep.check(t, "hooks")
	if hooksStatus != "broken" || !hooksAuto || !strings.Contains(hooksFix, "doctor --fix") {
		t.Errorf("JSON hooks check = %q auto=%v fix=%q", hooksStatus, hooksAuto, hooksFix)
	}
	notesStatus, notesSummary, notesFix, notesAuto, _ := rep.check(t, "git-notes-config")
	if notesStatus != "broken" || !notesAuto || !strings.Contains(notesSummary, "missing notes fetch refspec") || !strings.Contains(notesFix, "doctor --fix") {
		t.Errorf("JSON notes check = %q %q auto=%v fix=%q", notesStatus, notesSummary, notesAuto, notesFix)
	}
	if len(rep.Fixes) != 0 {
		t.Errorf("read-only JSON fixes = %+v, want none", rep.Fixes)
	}
	assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "read-only broken doctor --json")

	fixRun := r.cli("doctor", "--fix")
	if fixRun.code != 0 || fixRun.stderr != "" {
		t.Fatalf("doctor --fix = code %d stderr %q\nstdout:\n%s", fixRun.code, fixRun.stderr, fixRun.stdout)
	}
	if !strings.Contains(fixRun.stdout, "Applied safe repairs:") {
		t.Fatalf("doctor --fix output missing applied repairs:\n%s", fixRun.stdout)
	}
	if !strings.Contains(fixRun.stdout, " 1. [applied]") || !strings.Contains(fixRun.stdout, " 2. [applied]") {
		t.Errorf("doctor --fix did not announce numbered repairs:\n%s", fixRun.stdout)
	}
	if !strings.Contains(fixRun.stdout, "commit-msg") || !strings.Contains(fixRun.stdout, "remote.origin.fetch") {
		t.Errorf("doctor --fix output missing announced hook/config descriptions:\n%s", fixRun.stdout)
	}
	fixedHook, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(fixedHook), filepath.ToSlash(e2eBinary)) || strings.Contains(string(fixedHook), filepath.ToSlash(dead)) {
		t.Errorf("commit-msg hook was not restored to the current binary path")
	}
	if got := strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")); got != "+refs/notes/promptreceipts:refs/notes/promptreceipts" {
		t.Errorf("fetch refspec after fix = %q", got)
	}
	afterFix := snapshotDoctorRepo(t, r)
	for _, key := range []string{"config", "pending", "notesrefs"} {
		if before[key] != afterFix[key] {
			t.Errorf("doctor --fix changed %s (must not touch config/prompt data/notes)", key)
		}
	}
	for _, h := range skill.Harnesses {
		key := "skill:" + h.RelativePath
		if before[key] != afterFix[key] {
			t.Errorf("doctor --fix changed review skill file %s", h.RelativePath)
		}
	}

	again := r.cli("doctor", "--fix")
	if again.code != 0 || !strings.Contains(again.stdout, "Applied safe repairs: none were needed.") {
		t.Errorf("second doctor --fix = code %d output:\n%s", again.code, again.stdout)
	}
	assertDoctorSnapshotsEqual(t, afterFix, snapshotDoctorRepo(t, r), "idempotent second --fix")

	// --fix --json reports structured applied fixes.
	r.git("config", "--local", "--unset-all", "remote.origin.fetch")
	jsonFix := r.cli("doctor", "--fix", "--json")
	if jsonFix.code != 0 {
		t.Fatalf("doctor --fix --json = code %d stderr %q", jsonFix.code, jsonFix.stderr)
	}
	jsonRep := parseCliDoctorJSON(t, jsonFix.stdout)
	if jsonRep.Status != "healthy" || jsonRep.ExitCode != 0 {
		t.Errorf("doctor --fix --json status/exit = %q/%d, want healthy/0", jsonRep.Status, jsonRep.ExitCode)
	}
	if len(jsonRep.Fixes) != 1 {
		t.Fatalf("doctor --fix --json fixes = %+v, want 1", jsonRep.Fixes)
	}
	f := jsonRep.Fixes[0]
	if f.Step != 1 || f.CheckID != "git-notes-config" || !f.Applied || !strings.Contains(f.Description, "remote.origin.fetch") {
		t.Errorf("JSON fix = %+v, want step 1 applied git-notes-config remote.origin.fetch repair", f)
	}
	if got := strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")); got != "+refs/notes/promptreceipts:refs/notes/promptreceipts" {
		t.Errorf("fetch refspec after JSON fix = %q", got)
	}
}

func TestE2EDoctorBrokenFixturesDiagnosedByName(t *testing.T) {
	t.Run("missing refspec", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		r.git("config", "--local", "--unset-all", "remote.origin.fetch")
		before := snapshotDoctorRepo(t, r)
		res := r.cli("doctor")
		if res.code != 3 || res.stderr != "" {
			t.Fatalf("missing refspec doctor = code %d stderr %q", res.code, res.stderr)
		}
		for _, want := range []string{"Git notes configuration", "missing notes fetch refspec", "remote origin", "+refs/notes/promptreceipts:refs/notes/promptreceipts", "fix:"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("missing refspec output missing %q:\n%s", want, res.stdout)
			}
		}
		assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "missing refspec read-only")
	})

	t.Run("dead hook path", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		hooksDir := r.hooksDir()
		hookPath := filepath.Join(hooksDir, "post-commit")
		content, err := os.ReadFile(hookPath)
		if err != nil {
			t.Fatal(err)
		}
		dead := filepath.Join(t.TempDir(), "dead-promptreceipts-bin")
		broken := strings.Replace(string(content), filepath.ToSlash(e2eBinary), filepath.ToSlash(dead), 1)
		if broken == string(content) {
			t.Fatalf("fixture did not rewrite post-commit binary path")
		}
		if err := os.WriteFile(hookPath, []byte(broken), 0o755); err != nil {
			t.Fatal(err)
		}
		res := r.cli("doctor")
		if res.code != 3 {
			t.Fatalf("dead hook doctor code = %d, want 3", res.code)
		}
		for _, want := range []string{"Git hooks", "post-commit hook points at a missing binary", filepath.ToSlash(dead), "fix:"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("dead hook output missing %q:\n%s", want, res.stdout)
			}
		}
	})

	t.Run("invalid config setting and policy conflict naming", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		base := filepath.Base(filepath.Clean(r.dir))
		cfgPath := filepath.Join(r.dir, ".promptreceipts.json")
		body := doctorAckConfig(base, `"settings":{"hookTimeoutSeconds":999}`)
		if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDoctorRepo(t, r)
		res := r.cli("doctor")
		if res.code != 3 {
			t.Fatalf("invalid config doctor code = %d, want 3", res.code)
		}
		for _, want := range []string{"Configuration is invalid", "hookTimeoutSeconds", "out of range"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("invalid config output missing %q:\n%s", want, res.stdout)
			}
		}
		fixRes := r.cli("doctor", "--fix")
		if fixRes.code != 3 || !strings.Contains(fixRes.stdout, "Applied safe repairs: none") {
			t.Errorf("invalid config --fix = code %d output:\n%s", fixRes.code, fixRes.stdout)
		}
		assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "invalid config --fix")
	})

	t.Run("invalid pending spool", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		raw := `{"entries":[{"prompt":"SENTINEL-DOCTOR-SPOOL-PROMPT","entryId":"SENTINEL-DOCTOR-ENTRY"}`
		r.writePendingRaw(raw)
		before := snapshotDoctorRepo(t, r)
		res := r.cli("doctor")
		if res.code != 3 || res.stderr != "" {
			t.Fatalf("invalid spool doctor = code %d stderr %q", res.code, res.stderr)
		}
		for _, want := range []string{"Prompt capture", "pending prompt spool", "invalid or unreadable"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("invalid spool output missing %q:\n%s", want, res.stdout)
			}
		}
		for _, secret := range []string{"SENTINEL-DOCTOR-SPOOL-PROMPT", "SENTINEL-DOCTOR-ENTRY"} {
			if strings.Contains(res.stdout, secret) || strings.Contains(res.stderr, secret) {
				t.Errorf("invalid spool output leaked %q", secret)
			}
		}
		fixRes := r.cli("doctor", "--fix")
		if fixRes.code != 3 || !strings.Contains(fixRes.stdout, "Applied safe repairs: none") {
			t.Errorf("invalid spool --fix = code %d output:\n%s", fixRes.code, fixRes.stdout)
		}
		assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "invalid spool --fix")
	})

	t.Run("missing public ack", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		base := filepath.Base(filepath.Clean(r.dir))
		cfgPath := filepath.Join(r.dir, ".promptreceipts.json")
		if err := os.WriteFile(cfgPath, []byte(`{"reviewSkill":true}`), 0o644); err != nil {
			t.Fatal(err)
		}
		before := snapshotDoctorRepo(t, r)
		res := r.cli("doctor")
		if res.code != 3 || res.stderr != "" {
			t.Fatalf("missing ack doctor = code %d stderr %q", res.code, res.stderr)
		}
		for _, want := range []string{"Repository visibility and public-repo acknowledgment", "no committed public-repo acknowledgment", "--accept-public-repo", base, "public-repository lock", "fix:"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("missing ack output missing %q:\n%s", want, res.stdout)
			}
		}
		fixRes := r.cli("doctor", "--fix")
		if fixRes.code != 3 || !strings.Contains(fixRes.stdout, "Applied safe repairs: none") {
			t.Errorf("missing ack --fix = code %d output:\n%s", fixRes.code, fixRes.stdout)
		}
		assertDoctorSnapshotsEqual(t, before, snapshotDoctorRepo(t, r), "missing ack --fix")
	})

	t.Run("org rules cache missing diagnosed and not fetched", func(t *testing.T) {
		r := newDoctorE2EHealthy(t)
		base := filepath.Base(filepath.Clean(r.dir))
		extra := fmt.Sprintf(`"orgRules":{"source":"https://127.0.0.1:1/synthetic-org-rules.git","path":"rules.json","commit":%q,"sha256":"sha256:%s"}`, strings.Repeat("a", 40), strings.Repeat("b", 64))
		cfgPath := filepath.Join(r.dir, ".promptreceipts.json")
		body := doctorAckConfig(base, extra)
		if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		before := cfgPath
		start := time.Now()
		res := r.cli("doctor")
		if elapsed := time.Since(start); elapsed > 5*time.Second {
			t.Errorf("doctor with unreachable org rules took %s (must not fetch/block)", elapsed)
		}
		if res.code != 1 || res.stderr != "" {
			t.Fatalf("org rules missing doctor = code %d stderr %q\nstdout:\n%s", res.code, res.stderr, res.stdout)
		}
		for _, want := range []string{"ORG REDACTION RULES ARE NOT IN FORCE", "cached org rules are missing", "NOT in force", "promptreceipts init"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("org rules missing output missing %q:\n%s", want, res.stdout)
			}
		}
		cachePath := filepath.Join(r.gitDir(), "promptreceipts", "org-rules.json")
		if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
			t.Errorf("doctor created org rules cache at %s", cachePath)
		}
		fixRes := r.cli("doctor", "--fix")
		if fixRes.code != 1 || !strings.Contains(fixRes.stdout, "Applied safe repairs: none") {
			t.Errorf("org rules missing --fix = code %d output:\n%s", fixRes.code, fixRes.stdout)
		}
		if got, err := os.ReadFile(before); err != nil || string(got) != body {
			t.Errorf("doctor --fix changed committed config (err=%v)", err)
		}
		if _, err := os.Stat(cachePath); !os.IsNotExist(err) {
			t.Errorf("doctor --fix created org rules cache at %s", cachePath)
		}
	})

	t.Run("missing note and trailer with capture not installed", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.commit("Base", map[string]string{"base.txt": "base\n"})
		r.initWired()
		r.commit("Ordinary commit without capture", map[string]string{"plain.txt": "plain\n"})
		res := r.cli("doctor")
		if res.code != 1 || res.stderr != "" {
			t.Fatalf("no log doctor = code %d stderr %q\nstdout:\n%s", res.code, res.stderr, res.stdout)
		}
		for _, want := range []string{"no prompt log attached (no note and no trailer)", "capture found no new human prompts", "note: absent", "trailer: absent"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("no log output missing %q:\n%s", want, res.stdout)
			}
		}
		for _, forbid := range []string{"not implemented yet", "Deferred capture-dependent checks", "capture integration is deferred"} {
			if strings.Contains(res.stdout, forbid) {
				t.Errorf("no log output still claims %q:\n%s", forbid, res.stdout)
			}
		}
		js := r.cli("doctor", "--json")
		rep := parseCliDoctorJSON(t, js.stdout)
		lastStatus, lastSummary, _, _, _ := rep.check(t, "last-commit")
		if lastStatus != "warn" || !strings.Contains(lastSummary, "capture found no new human prompts") {
			t.Errorf("JSON no-log last commit = %q %q", lastStatus, lastSummary)
		}
	})

	t.Run("note without trailer", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.commit("Base", map[string]string{"base.txt": "base\n"})
		r.initWired()
		r.commit("Commit missing trailer hook run", map[string]string{"plain.txt": "plain\n"})
		sha := strings.TrimSpace(r.git("rev-parse", "HEAD"))
		body, err := logschema.EncodeContainer([]logschema.Entry{e2eEntry("e1", "opencode", "ses_note_only", 1, "Synthetic note-only prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929")})
		if err != nil {
			t.Fatal(err)
		}
		r.writeNoteRaw(sha, string(body))
		res := r.cli("doctor")
		if res.code != 3 {
			t.Fatalf("note without trailer doctor code = %d, want 3\n%s", res.code, res.stdout)
		}
		for _, want := range []string{"has a prompt log note attached but the commit message has no Promptreceipts trailer", "note: attached", "trailer: absent"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("note without trailer output missing %q:\n%s", want, res.stdout)
			}
		}
	})

	t.Run("trailer without note", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.addBareRemote("origin")
		r.commit("Base", map[string]string{"base.txt": "base\n"})
		r.initWired()
		hash := logschema.HashNoteBody([]byte(`{"entries":[]}` + "\n"))
		msg := "Trailer-only commit\n\nPromptreceipts-Log: " + logschema.SchemaVersion + "\nPromptreceipts-Count: 0\nPromptreceipts-Hash: " + hash
		r.git("commit", "--allow-empty", "-m", msg)
		res := r.cli("doctor")
		if res.code != 3 {
			t.Fatalf("trailer without note doctor code = %d, want 3\n%s", res.code, res.stdout)
		}
		for _, want := range []string{"has a Promptreceipts trailer but no prompt log note attached", "note: absent", "trailer: present"} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("trailer without note output missing %q:\n%s", want, res.stdout)
			}
		}
	})
}
