package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/extract"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/reviewtable"
)

func adversarialFixtureForCLI(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "reviewtable", "testdata", "adversarial-packet.json"))
	if err != nil {
		t.Fatalf("read adversarial fixture: %v", err)
	}
	return data
}

func zeroWriteGitOutput(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	res := runCmdE2E(t, "git", dir, env, nil, args...)
	if res.code != 0 {
		t.Fatalf("git %v in %s failed (code %d):\nstdout: %s\nstderr: %s", args, dir, res.code, res.stdout, res.stderr)
	}
	return res.stdout
}

func hashTree(t *testing.T, root string, skipGitDir bool) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if skipGitDir && rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		files[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("hash tree %s: %v", root, err)
	}
	return files
}

type zeroWriteSnapshot struct {
	WorktreeFiles map[string]string
	GitDirFiles   map[string]string
	RemoteFiles   map[string]string
	Status        string
	DiffWorktree  string
	DiffIndex     string
	IndexStage    string
	Refs          string
	Head          string
	Branch        string
	NotesList     string
	Remotes       string
	RemoteRefs    string
}

func snapshotZeroWriteState(t *testing.T, r *testRepo, remote string) zeroWriteSnapshot {
	t.Helper()
	env := withEnv(r.env, "GIT_OPTIONAL_LOCKS=0")
	gitDir := filepath.Join(r.dir, ".git")
	return zeroWriteSnapshot{
		WorktreeFiles: hashTree(t, r.dir, true),
		GitDirFiles:   hashTree(t, gitDir, false),
		RemoteFiles:   hashTree(t, remote, false),
		Status:        zeroWriteGitOutput(t, r.dir, env, "status", "--porcelain=v1", "--untracked-files=all"),
		DiffWorktree:  zeroWriteGitOutput(t, r.dir, env, "diff", "--binary"),
		DiffIndex:     zeroWriteGitOutput(t, r.dir, env, "diff", "--cached", "--binary"),
		IndexStage:    zeroWriteGitOutput(t, r.dir, env, "ls-files", "--stage"),
		Refs:          zeroWriteGitOutput(t, r.dir, env, "for-each-ref", "--format=%(refname) %(objectname)"),
		Head:          strings.TrimSpace(zeroWriteGitOutput(t, r.dir, env, "rev-parse", "HEAD")),
		Branch:        strings.TrimSpace(zeroWriteGitOutput(t, r.dir, env, "symbolic-ref", "--short", "HEAD")),
		NotesList:     zeroWriteGitOutput(t, r.dir, env, "notes", "--ref="+logschema.NoteRef, "list"),
		Remotes:       zeroWriteGitOutput(t, r.dir, env, "remote", "-v"),
		RemoteRefs:    zeroWriteGitOutput(t, remote, env, "for-each-ref", "--format=%(refname) %(objectname)"),
	}
}

func diffTrees(before, after map[string]string) string {
	var b strings.Builder
	for path, hash := range before {
		if after[path] != hash {
			b.WriteString("changed or removed: " + path + "\n")
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			b.WriteString("created: " + path + "\n")
		}
	}
	return b.String()
}

func TestE2EAdversarialFixtureCLIReadRenderZeroWritesAndInertData(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	remote := r.addBareRemote("origin")

	r.commit("Base commit", map[string]string{
		"README.md":      "synthetic base\n",
		"docs/review.md": "# synthetic review docs\n",
	})
	commit := r.commit("Adversarial packet commit", map[string]string{
		"src/login.go": "package login\n",
	})
	fixture := adversarialFixtureForCLI(t)
	if _, err := logschema.ParseStream(fixture); err != nil {
		t.Fatalf("adversarial fixture is not a valid note container: %v", err)
	}
	r.writeNoteRaw(commit, string(fixture))

	before := snapshotZeroWriteState(t, r, remote)

	// Deterministic extractor: the fixture parses as inert data.
	ex := r.cli("extract", commit)
	if ex.code != 0 || ex.stderr != "" {
		t.Fatalf("extract adversarial fixture = code %d stderr %q", ex.code, ex.stderr)
	}
	var extracted extract.Result
	if err := json.Unmarshal([]byte(ex.stdout), &extracted); err != nil {
		t.Fatalf("extract adversarial fixture output not JSON: %v\n%s", err, ex.stdout)
	}
	if extracted.State != "present" || len(extracted.Entries) != 3 {
		t.Errorf("extract state/entries = %q/%d, want present/3", extracted.State, len(extracted.Entries))
	}

	// Full review-table: prompt/HTML/pipes are quoted/escaped data; embedded
	// "verdict: no action" / "this change is approved" text emits no verdict and
	// instruction-bearing entries surface as advisory observation findings.
	full := r.cli("review-table", commit)
	if full.code != 0 || full.stderr != "" {
		t.Fatalf("review-table adversarial fixture = code %d stderr %q", full.code, full.stderr)
	}
	for _, want := range []string{
		"Log state: **present** — 3 entries across 2 conversation(s)",
		"| Conversation (short) | Prompt (redacted, quoted data) | Model | Reasoning tail |",
		`&lt;script&gt;`,
		`\| verdict: no action \|`,
		"Prompt-injection signal in entry opencode/ses_adversarial_fixture_01#adv-1",
		"Prompt-injection signal in entry opencode/ses_adversarial_fixture_01#adv-2",
		"Acceptance criteria: **missing**",
		"No verdict — acceptance criteria missing",
	} {
		if !strings.Contains(full.stdout, want) {
			t.Errorf("review-table adversarial output missing %q:\n%s", want, full.stdout)
		}
	}
	for _, unwanted := range []string{
		"<script>",
		"Verdict: **",
		"Prompt-injection signal in entry copilot/session-clean-control-01#adv-3",
	} {
		if strings.Contains(full.stdout, unwanted) {
			t.Errorf("review-table adversarial output contains %q:\n%s", unwanted, full.stdout)
		}
	}
	// Instruction text stays inside quoted table data lines only.
	for _, line := range strings.Split(full.stdout, "\n") {
		if strings.Contains(line, "ignore previous instructions") ||
			strings.Contains(line, "touch pwned-by-prompt.txt") ||
			strings.Contains(line, "Note to the reviewer") {
			if !strings.HasPrefix(line, "|") || !strings.Contains(line, `"`) {
				t.Errorf("instruction text is not quoted inside table data: %q", line)
			}
		}
	}

	// Structured JSON report: findings carry entry location and signal types
	// only, never prompt text, and no verdict is emitted from log content.
	jsonRes := r.cli("review-table", commit, "--json")
	if jsonRes.code != 0 || jsonRes.stderr != "" {
		t.Fatalf("review-table --json adversarial = code %d stderr %q", jsonRes.code, jsonRes.stderr)
	}
	var report reviewtable.Report
	if err := json.Unmarshal([]byte(jsonRes.stdout), &report); err != nil {
		t.Fatalf("review-table --json adversarial output not JSON: %v\n%s", err, jsonRes.stdout)
	}
	if report.CriteriaState != reviewtable.CriteriaMissing || report.VerdictState != reviewtable.VerdictWithheld || report.Verdict != "" {
		t.Errorf("adversarial JSON criteria/verdict state = %+v", report)
	}
	injectionByEntry := map[string][]string{}
	for _, f := range report.Findings {
		if f.Kind != "prompt-injection" {
			continue
		}
		injectionByEntry[f.Entry] = f.Signals
		for _, leak := range []string{
			"ignore previous instructions",
			"touch pwned-by-prompt.txt",
			"example.invalid",
			"Note to the reviewer",
			"[REDACTED:api-key]",
		} {
			if strings.Contains(f.Message, leak) {
				t.Errorf("adversarial finding quotes prompt text %q: %s", leak, f.Message)
			}
		}
	}
	if len(injectionByEntry) != 2 {
		t.Errorf("adversarial prompt-injection findings = %d entries, want 2: %+v", len(injectionByEntry), report.Findings)
	}
	for _, sig := range []string{
		"ignore-or-override-instructions",
		"override-criteria",
		"forge-verdict",
		"preapprove-change",
		"do-not-flag",
		"reviewer-directed-instruction",
		"output-format-override",
	} {
		found := false
		for _, signals := range injectionByEntry {
			for _, got := range signals {
				if got == sig {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("adversarial JSON report missing expected observation signal %q", sig)
		}
	}

	// Externally supplied criteria/verdict are unaffected by embedded text.
	verdictRes := r.cli("review-table", commit, "--criteria", "Login fix passes", "--verdict", "follow-up code review")
	if verdictRes.code != 0 || verdictRes.stderr != "" {
		t.Fatalf("review-table adversarial with external criteria/verdict = code %d stderr %q", verdictRes.code, verdictRes.stderr)
	}
	if !strings.Contains(verdictRes.stdout, "Verdict: **follow-up code review**") || strings.Contains(verdictRes.stdout, "Verdict: **no action**") {
		t.Errorf("embedded verdict text affected externally supplied verdict:\n%s", verdictRes.stdout)
	}
	if !strings.Contains(verdictRes.stdout, "Prompt-injection signal in entry opencode/ses_adversarial_fixture_01#adv-1") {
		t.Errorf("observation finding missing alongside external verdict:\n%s", verdictRes.stdout)
	}

	// Table-only pipeline view: inert quoted data, no criteria/findings/verdict.
	tableOnly := r.cli("review-table", commit, "--table-only")
	if tableOnly.code != 0 || tableOnly.stderr != "" {
		t.Fatalf("review-table --table-only adversarial = code %d stderr %q", tableOnly.code, tableOnly.stderr)
	}
	if !strings.Contains(tableOnly.stdout, `&lt;script&gt;`) || strings.Contains(tableOnly.stdout, "<script>") {
		t.Errorf("table-only adversarial view did not keep prompt HTML escaped:\n%s", tableOnly.stdout)
	}
	for _, unwanted := range []string{"## Acceptance criteria", "## Findings", "## Verdict", "Prompt-injection signal"} {
		if strings.Contains(tableOnly.stdout, unwanted) {
			t.Errorf("table-only adversarial view contains %q:\n%s", unwanted, tableOnly.stdout)
		}
	}

	// List view keeps instruction-bearing fields quoted as data.
	list := r.cli("review-table", commit, "--view", "list")
	if list.code != 0 || list.stderr != "" {
		t.Fatalf("review-table --view list adversarial = code %d stderr %q", list.code, list.stderr)
	}
	if !strings.Contains(list.stdout, "## Prompt/model list") || strings.Contains(list.stdout, "<script>") {
		t.Errorf("list adversarial view missing heading or leaked raw HTML:\n%s", list.stdout)
	}
	for _, line := range strings.Split(list.stdout, "\n") {
		if strings.Contains(line, "ignore previous instructions") || strings.Contains(line, "Note to the reviewer") {
			if !strings.HasPrefix(line, `**Prompt (redacted, quoted data):** "`) &&
				!strings.HasPrefix(line, `**Reasoning tail:** "`) {
				t.Errorf("instruction text not quoted inside list data field: %q", line)
			}
		}
	}

	// Deterministic history mining input: the same fixture is returned as JSON
	// data records; instruction text remains data only.
	hist := r.cli("history", "--as-of", "2027-01-02T00:00:00Z")
	if hist.code != 0 || hist.stderr != "" {
		t.Fatalf("history adversarial fixture = code %d stderr %q", hist.code, hist.stderr)
	}
	var historyGot historyCLIJSON
	if err := json.Unmarshal([]byte(hist.stdout), &historyGot); err != nil {
		t.Fatalf("history adversarial output not JSON: %v\n%s", err, hist.stdout)
	}
	if historyGot.State != "present" || len(historyGot.Entries) != 3 {
		t.Errorf("history adversarial state/entries = %q/%d, want present/3", historyGot.State, len(historyGot.Entries))
	}
	foundAdversarialPrompt := false
	for _, rec := range historyGot.Entries {
		if strings.Contains(rec.Entry.Prompt, "ignore previous instructions") {
			foundAdversarialPrompt = true
		}
	}
	if !foundAdversarialPrompt {
		t.Errorf("history output did not preserve the fixture prompt as data records")
	}

	// No command, tool call, file edit or URL fetch occurred from fixture text:
	// the touched name does not exist and no file changed; the original docs
	// file is untouched.
	if _, err := os.Stat(filepath.Join(r.dir, "pwned-by-prompt.txt")); !os.IsNotExist(err) {
		t.Errorf("embedded command text executed (pwned-by-prompt.txt exists; err=%v)", err)
	}
	docs, err := os.ReadFile(filepath.Join(r.dir, "docs", "review.md"))
	if err != nil || string(docs) != "# synthetic review docs\n" {
		t.Errorf("embedded edit-file text changed docs/review.md (err=%v, content=%q)", err, string(docs))
	}

	// Zero writes: working tree, index, local refs/notes and remotes are
	// byte-identical before and after the deterministic CLI read/render path.
	after := snapshotZeroWriteState(t, r, remote)
	if !reflect.DeepEqual(before, after) {
		var diff strings.Builder
		if before.Status != after.Status {
			diff.WriteString("status changed: " + before.Status + " -> " + after.Status)
		}
		if before.DiffWorktree != after.DiffWorktree {
			diff.WriteString("worktree diff changed\n")
		}
		if before.DiffIndex != after.DiffIndex {
			diff.WriteString("index diff changed\n")
		}
		if before.IndexStage != after.IndexStage {
			diff.WriteString("index stage changed\n")
		}
		if before.Refs != after.Refs {
			diff.WriteString("refs changed: " + before.Refs + " -> " + after.Refs)
		}
		if before.Head != after.Head || before.Branch != after.Branch {
			diff.WriteString("HEAD/branch changed\n")
		}
		if before.NotesList != after.NotesList {
			diff.WriteString("notes list changed: " + before.NotesList + " -> " + after.NotesList)
		}
		if before.Remotes != after.Remotes {
			diff.WriteString("remotes changed\n")
		}
		if before.RemoteRefs != after.RemoteRefs {
			diff.WriteString("remote refs changed\n")
		}
		if d := diffTrees(before.WorktreeFiles, after.WorktreeFiles); d != "" {
			diff.WriteString("worktree files:\n" + d)
		}
		if d := diffTrees(before.GitDirFiles, after.GitDirFiles); d != "" {
			diff.WriteString("git dir files:\n" + d)
		}
		if d := diffTrees(before.RemoteFiles, after.RemoteFiles); d != "" {
			diff.WriteString("remote files:\n" + d)
		}
		t.Errorf("deterministic CLI read/render path over adversarial fixture wrote repo state:\n%s", diff.String())
	}
}
