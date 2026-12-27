package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/setup"
	"github.com/Spoonsk/promptreceipts/internal/skill"
)

func assertNoE2EInitWrites(t *testing.T, r *testRepo) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(r.dir, ".promptreceipts.json")); !os.IsNotExist(err) {
		t.Errorf("config was written before gate accepted (err=%v)", err)
	}
	hooksDir := r.hooksDir()
	for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
		if _, err := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(err) {
			t.Errorf("hook %s was installed before gate accepted (err=%v)", hook, err)
		}
	}
	for _, h := range skill.Harnesses {
		if _, err := os.Stat(filepath.Join(r.dir, filepath.FromSlash(h.RelativePath))); !os.IsNotExist(err) {
			t.Errorf("review skill %s was installed before gate accepted (err=%v)", h.RelativePath, err)
		}
	}
	if out := r.gitRes("config", "--local", "--get", "notes.rewriteMode"); out.code == 0 && strings.TrimSpace(out.stdout) != "" {
		t.Errorf("notes.rewriteMode applied before gate accepted: %q", out.stdout)
	}
	if out := r.gitRes("config", "--local", "--get-all", "notes.rewriteRef"); out.code == 0 && strings.TrimSpace(out.stdout) != "" {
		t.Errorf("notes.rewriteRef applied before gate accepted: %q", out.stdout)
	}
	if out := r.gitRes("config", "--local", "--get-all", "remote.origin.fetch"); out.code == 0 && strings.Contains(out.stdout, "refs/notes/promptreceipts") {
		t.Errorf("notes fetch refspec applied before gate accepted: %q", out.stdout)
	}
}

func TestE2EInitPublicRepoAcknowledgmentGate(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	base := filepath.Base(filepath.Clean(r.dir))

	// Unknown visibility (local bare remote path) is treated as public and
	// stops before writing anything without the typed acknowledgment.
	denied := r.cli("init")
	if denied.code != 2 || denied.stdout != "" {
		t.Fatalf("init without acknowledgment = code %d stdout %q stderr %q, want exit 2 with no stdout", denied.code, denied.stdout, denied.stderr)
	}
	for _, want := range []string{
		"unknown visibility",
		"treated as public",
		setup.PublicRepoRiskStatement,
		"Expected repository name: " + base,
		"--accept-public-repo",
	} {
		if !strings.Contains(denied.stderr, want) {
			t.Errorf("denied stderr missing %q:\n%s", want, denied.stderr)
		}
	}
	assertNoE2EInitWrites(t, r)

	// Wrong typed name fails loudly before any changes.
	wrong := r.cli("init", "--accept-public-repo", "wrong/repo")
	if wrong.code != 2 || wrong.stdout != "" {
		t.Fatalf("init with wrong acknowledgment = code %d stdout %q stderr %q", wrong.code, wrong.stdout, wrong.stderr)
	}
	for _, want := range []string{"does not match", setup.PublicRepoRiskStatement, base, "--accept-public-repo"} {
		if !strings.Contains(wrong.stderr, want) {
			t.Errorf("wrong-name stderr missing %q:\n%s", want, wrong.stderr)
		}
	}
	assertNoE2EInitWrites(t, r)

	// Dry-run respects the gate: missing acknowledgment fails, accepted flag
	// plans the acknowledgment write without applying anything.
	dryDenied := r.cli("init", "--dry-run")
	if dryDenied.code != 2 || dryDenied.stdout != "" {
		t.Errorf("dry-run without acknowledgment = code %d stdout %q stderr %q", dryDenied.code, dryDenied.stdout, dryDenied.stderr)
	}
	assertNoE2EInitWrites(t, r)

	dryAccepted := r.cli("init", "--dry-run", "--accept-public-repo="+base)
	if dryAccepted.code != 0 || !strings.Contains(dryAccepted.stdout, "[dry-run]") {
		t.Fatalf("dry-run --accept-public-repo=<name> = code %d stdout %q stderr %q", dryAccepted.code, dryAccepted.stdout, dryAccepted.stderr)
	}
	if !strings.Contains(dryAccepted.stdout, "public-repo acknowledgment for "+base) {
		t.Errorf("dry-run plan missing acknowledgment write:\n%s", dryAccepted.stdout)
	}
	if !strings.Contains(dryAccepted.stdout, "Public-repo lock: visibility unknown (treated as public)") {
		t.Errorf("dry-run status missing public-repo lock line:\n%s", dryAccepted.stdout)
	}
	assertNoE2EInitWrites(t, r)

	// Live run with the space-separated flag form writes the acknowledgment
	// into committed config.
	live := r.cli("init", "--accept-public-repo", base)
	if live.code != 0 {
		t.Fatalf("init with acknowledgment = code %d stdout %q stderr %q", live.code, live.stdout, live.stderr)
	}
	if !strings.Contains(live.stdout, "Public-repo lock: visibility unknown (treated as public) for \""+base+"\"") {
		t.Errorf("live status missing visibility line:\n%s", live.stdout)
	}
	if !strings.Contains(live.stdout, "public-repo acknowledgment accepted") {
		t.Errorf("live status missing acknowledgment accepted:\n%s", live.stdout)
	}
	cfgPath := filepath.Join(r.dir, ".promptreceipts.json")
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		t.Fatalf("config JSON: %v\n%s", err, cfgBytes)
	}
	if string(cfg["reviewSkill"]) != "true" {
		t.Errorf("reviewSkill = %s, want true", cfg["reviewSkill"])
	}
	var ack map[string]any
	if err := json.Unmarshal(cfg["publicRepoAcknowledgment"], &ack); err != nil {
		t.Fatalf("publicRepoAcknowledgment JSON: %v\n%s", err, cfg["publicRepoAcknowledgment"])
	}
	if ack["acknowledged"] != true || ack["repository"] != base || ack["risk"] != setup.PublicRepoRiskStatement {
		t.Errorf("recorded acknowledgment = %#v, want acknowledged=true repository=%q fixed risk", ack, base)
	}

	// Existing committed acknowledgment allows rerun without the flag.
	rerun := r.cli("init")
	if rerun.code != 0 {
		t.Fatalf("rerun with committed acknowledgment = code %d stdout %q stderr %q", rerun.code, rerun.stdout, rerun.stderr)
	}
	if !strings.Contains(rerun.stdout, "Already configured") {
		t.Errorf("rerun did not report already configured:\n%s", rerun.stdout)
	}
	if !strings.Contains(rerun.stdout, "public-repo acknowledgment accepted") {
		t.Errorf("rerun status missing acknowledgment accepted:\n%s", rerun.stdout)
	}
	afterRerun, _ := os.ReadFile(cfgPath)
	if string(afterRerun) != string(cfgBytes) {
		t.Errorf("rerun changed committed config:\nbefore: %s\nafter: %s", cfgBytes, afterRerun)
	}

	// A wrong flag value is rejected even when config already has an acknowledgment.
	wrongAgain := r.cli("init", "--accept-public-repo", "wrong/repo")
	if wrongAgain.code != 2 || !strings.Contains(wrongAgain.stderr, "does not match") {
		t.Errorf("wrong flag on acknowledged repo = code %d stderr %q, want exit 2 mismatch", wrongAgain.code, wrongAgain.stderr)
	}
}
