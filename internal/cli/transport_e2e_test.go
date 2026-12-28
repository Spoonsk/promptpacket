package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

var e2eBinary string

func TestMain(m *testing.M) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: getwd: %v\n", err)
		os.Exit(1)
	}
	root, err := findModuleRoot(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: locate module root: %v\n", err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "promptreceipts-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e: temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmp)
	binName := "promptreceipts"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	e2eBinary = filepath.Join(tmp, binName)
	goBin := "go"
	if p, lerr := exec.LookPath("go"); lerr == nil {
		goBin = p
	} else if goroot := runtime.GOROOT(); goroot != "" {
		candidate := filepath.Join(goroot, "bin", "go")
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		goBin = candidate
	}
	build := exec.Command(goBin, "build", "-o", e2eBinary, "./cmd/promptreceipts")
	build.Dir = root
	if out, berr := build.CombinedOutput(); berr != nil {
		fmt.Fprintf(os.Stderr, "e2e: go build failed: %v\n%s\n", berr, out)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func findModuleRoot(start string) (string, error) {
	dir := filepath.Clean(start)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", start)
		}
		dir = parent
	}
}

func newE2EEnv(t testing.TB) []string {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(t.TempDir(), "userconfig")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "userdata")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env := make([]string, 0, len(os.Environ())+10)
	for _, kv := range os.Environ() {
		key := kv
		if idx := strings.Index(kv, "="); idx >= 0 {
			key = kv[:idx]
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GIT_") ||
			strings.HasPrefix(upper, "PROMPTRECEIPTS_") ||
			upper == "OPENCODE_DB" ||
			upper == "APPDATA" ||
			upper == "HOME" ||
			upper == "USERPROFILE" ||
			upper == "XDG_CONFIG_HOME" ||
			upper == "XDG_DATA_HOME" ||
			upper == "REMOTE_CONTAINERS" ||
			upper == "DEVCONTAINER" ||
			upper == "VSCODE_REMOTE_NAME" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+global,
		"GIT_TERMINAL_PROMPT=0",
		// Isolate all capture/doctor harness discovery from ambient host stores.
		"XDG_DATA_HOME="+dataDir,
		"REMOTE_CONTAINERS=",
		"DEVCONTAINER=",
		"VSCODE_REMOTE_NAME=",
	)
	if runtime.GOOS != "darwin" {
		env = append(env, "XDG_CONFIG_HOME="+configDir, "HOME="+homeDir, "USERPROFILE="+homeDir)
	}
	env = append(env, configDirEnv(configDir)...)
	return env
}

// configDirEnv points the OS user config directory used by the machine config
// layer at dir for tests, so tests never read a real user's config.
func configDirEnv(dir string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{"APPDATA=" + dir}
	case "darwin":
		return []string{"HOME=" + dir}
	default:
		return []string{"XDG_CONFIG_HOME=" + dir}
	}
}

// e2eMachineConfigPath derives the machine config path for an e2e env created
// by newE2EEnv.
func e2eMachineConfigPath(t testing.TB, env []string) string {
	t.Helper()
	key := "XDG_CONFIG_HOME"
	switch runtime.GOOS {
	case "windows":
		key = "APPDATA"
	case "darwin":
		key = "HOME"
	}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(k, key) {
			if runtime.GOOS == "darwin" {
				return filepath.Join(v, "Library", "Application Support", "promptreceipts", "config.json")
			}
			return filepath.Join(v, "promptreceipts", "config.json")
		}
	}
	t.Fatalf("e2e env has no %s entry", key)
	return ""
}

func withEnv(env []string, extra ...string) []string {
	out := make([]string, 0, len(env)+len(extra))
	out = append(out, env...)
	out = append(out, extra...)
	return out
}

type cmdResult struct {
	stdout string
	stderr string
	code   int
}

func runCmdE2E(t testing.TB, name, dir string, env []string, stdin []byte, args ...string) cmdResult {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run %s %v: %v", name, args, err)
		}
	}
	return cmdResult{stdout: out.String(), stderr: errb.String(), code: code}
}

type testRepo struct {
	t    testing.TB
	dir  string
	env  []string
	name string
}

func newTestRepo(t testing.TB, env []string) *testRepo {
	t.Helper()
	dir := t.TempDir()
	r := &testRepo{t: t, dir: dir, env: env}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "Test User")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "commit.gpgsign", "false")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	res := runCmdE2E(r.t, "git", r.dir, r.env, nil, args...)
	if res.code != 0 {
		r.t.Fatalf("git %s failed (code %d):\nstdout: %s\nstderr: %s", strings.Join(args, " "), res.code, res.stdout, res.stderr)
	}
	return res.stdout
}

func (r *testRepo) gitRes(args ...string) cmdResult {
	r.t.Helper()
	return runCmdE2E(r.t, "git", r.dir, r.env, nil, args...)
}

func (r *testRepo) gitResEnv(extra []string, stdin []byte, args ...string) cmdResult {
	r.t.Helper()
	return runCmdE2E(r.t, "git", r.dir, withEnv(r.env, extra...), stdin, args...)
}

func (r *testRepo) cli(args ...string) cmdResult {
	r.t.Helper()
	return runCmdE2E(r.t, e2eBinary, r.dir, r.env, nil, args...)
}

func (r *testRepo) cliEnv(extra []string, args ...string) cmdResult {
	r.t.Helper()
	return runCmdE2E(r.t, e2eBinary, r.dir, withEnv(r.env, extra...), nil, args...)
}

func (r *testRepo) writeFile(rel, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) writeExecutable(rel, content string) string {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		r.t.Fatal(err)
	}
	return path
}

func (r *testRepo) gitDir() string {
	r.t.Helper()
	return filepath.Clean(strings.TrimSpace(r.git("rev-parse", "--absolute-git-dir")))
}

func (r *testRepo) hooksDir() string {
	r.t.Helper()
	out := strings.TrimSpace(r.git("rev-parse", "--path-format=absolute", "--git-path", "hooks"))
	return filepath.Clean(out)
}

func (r *testRepo) commit(msg string, files map[string]string) string {
	r.t.Helper()
	sha, res := r.commitRes(msg, files)
	if res.code != 0 {
		r.t.Fatalf("git commit failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	return sha
}

func (r *testRepo) commitRes(msg string, files map[string]string) (string, cmdResult) {
	r.t.Helper()
	for rel, content := range files {
		r.writeFile(rel, content)
	}
	r.git("add", "-A")
	res := r.gitRes("commit", "-m", msg)
	sha := ""
	if res.code == 0 {
		sha = strings.TrimSpace(r.git("rev-parse", "HEAD"))
	}
	return sha, res
}

func (r *testRepo) pendingPath() string {
	return filepath.Join(r.gitDir(), "promptreceipts", "pending.json")
}

func (r *testRepo) writePendingRaw(content string) {
	r.t.Helper()
	path := r.pendingPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *testRepo) writePending(entries ...logschema.Entry) {
	r.t.Helper()
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		r.t.Fatal(err)
	}
	r.writePendingRaw(string(body))
}

func (r *testRepo) pendingExists() bool {
	_, err := os.Stat(r.pendingPath())
	return err == nil
}

func (r *testRepo) note(commit string) (string, bool) {
	r.t.Helper()
	res := r.gitRes("notes", "--ref="+logschema.NoteRef, "show", commit)
	if res.code == 0 {
		return res.stdout, true
	}
	if strings.Contains(strings.ToLower(res.stderr), "no note found") {
		return "", false
	}
	r.t.Fatalf("git notes show %s failed (code %d): %s", commit, res.code, res.stderr)
	return "", false
}

func (r *testRepo) writeNoteRaw(commit, body string) {
	r.t.Helper()
	res := r.gitResEnv(nil, []byte(body), "notes", "--ref="+logschema.NoteRef, "add", "-f", "-F", "-", commit)
	if res.code != 0 {
		r.t.Fatalf("git notes add failed (code %d): %s", res.code, res.stderr)
	}
}

func (r *testRepo) commitMessage(commit string) string {
	r.t.Helper()
	return r.git("log", "-1", "--format=%B", commit)
}

func (r *testRepo) addBareRemote(name string) string {
	r.t.Helper()
	bare := filepath.Join(r.t.TempDir(), name+".git")
	res := runCmdE2E(r.t, "git", filepath.Dir(bare), r.env, nil, "init", "-q", "--bare", "-b", "main", bare)
	if res.code != 0 {
		r.t.Fatalf("git init --bare failed: %s", res.stderr)
	}
	r.git("remote", "add", name, filepath.ToSlash(bare))
	return bare
}

func (r *testRepo) acceptArgs() []string {
	return []string{"--accept-public-repo", filepath.Base(filepath.Clean(r.dir))}
}

func (r *testRepo) cliInit(args ...string) cmdResult {
	r.t.Helper()
	full := append([]string{"init"}, args...)
	full = append(full, r.acceptArgs()...)
	return r.cli(full...)
}

func (r *testRepo) initWired() cmdResult {
	r.t.Helper()
	res := r.cliInit()
	if res.code != 0 {
		r.t.Fatalf("promptreceipts init failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	return res
}

// e2eEntry builds a synthetic already-redacted entry. The timestamp is
// relative to the test run so the ~30-day stale attach window never turns
// static test fixtures into time bombs.
func e2eEntry(entryID, source, session string, seq int, prompt, modelName, modelVersion, rawID string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       entryID,
		Conversation:  logschema.Conversation{Source: source, ID: session},
		Sequence:      seq,
		Timestamp:     recentEntryTimestamp(),
		Prompt:        prompt,
		Model: logschema.Model{
			Name:    modelName,
			Version: modelVersion,
			RawID:   rawID,
		},
	}
}

func recentEntryTimestamp() string {
	return time.Now().UTC().Add(-time.Hour).Format("2006-01-02T15:04:05.000Z")
}

func (r *testRepo) invokePrePush(remote string) cmdResult {
	r.t.Helper()
	return r.cli("hook", "pre-push", remote)
}

func (r *testRepo) invokeCommitMsg(msgFile string) cmdResult {
	r.t.Helper()
	return r.cli("hook", "commit-msg", msgFile)
}

func (r *testRepo) invokePostCommit() cmdResult {
	r.t.Helper()
	return r.cli("hook", "post-commit")
}

func TestE2EInitWiringAndHooks(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")

	// Pre-existing user hooks (one fails; shims must chain without blocking).
	markerCommitMsg := filepath.ToSlash(filepath.Join(t.TempDir(), "commit-msg-ran.txt"))
	markerPostCommit := filepath.ToSlash(filepath.Join(t.TempDir(), "post-commit-ran.txt"))
	hooksDir := r.hooksDir()
	userCommitMsg := "#!/bin/sh\necho ran >> \"" + markerCommitMsg + "\"\nexit 1\n"
	userPostCommit := "#!/bin/sh\necho ran >> \"" + markerPostCommit + "\"\n"
	if err := os.WriteFile(filepath.Join(hooksDir, "commit-msg"), []byte(userCommitMsg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(hooksDir, "commit-msg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "post-commit"), []byte(userPostCommit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(hooksDir, "post-commit"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A conflicting non-forced notes refspec already present must be replaced
	// with the canonical forced refspec while preserving other fetch refspecs.
	r.git("config", "--local", "--add", "remote.origin.fetch", "refs/notes/promptreceipts:refs/notes/promptreceipts")

	res := r.initWired()
	if !strings.Contains(res.stdout, "Applied") && !strings.Contains(res.stdout, " - ") {
		t.Errorf("init stdout missing applied actions:\n%s", res.stdout)
	}
	if !strings.Contains(res.stdout, "not implemented") && !strings.Contains(res.stdout, "Not implemented") {
		t.Errorf("init stdout missing unimplemented notice:\n%s", res.stdout)
	}

	fetchRefspecs := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")), "\n")
	canonicalCount := 0
	hasHeadsWildcard := false
	hasUnforced := false
	for _, v := range fetchRefspecs {
		v = strings.TrimSpace(v)
		if v == "+refs/notes/promptreceipts:refs/notes/promptreceipts" {
			canonicalCount++
		}
		if v == "+refs/heads/*:refs/remotes/origin/*" {
			hasHeadsWildcard = true
		}
		if v == "refs/notes/promptreceipts:refs/notes/promptreceipts" {
			hasUnforced = true
		}
	}
	if canonicalCount != 1 {
		t.Errorf("canonical fetch refspec count = %d, want 1 (%v)", canonicalCount, fetchRefspecs)
	}
	if !hasHeadsWildcard {
		t.Errorf("default heads fetch refspec lost: %v", fetchRefspecs)
	}
	if hasUnforced {
		t.Errorf("conflicting unforced notes refspec retained: %v", fetchRefspecs)
	}
	if got := strings.TrimSpace(r.git("config", "--local", "--get-all", "notes.rewriteRef")); got != "refs/notes/promptreceipts" {
		t.Errorf("notes.rewriteRef = %q, want refs/notes/promptreceipts", got)
	}
	if got := strings.TrimSpace(r.git("config", "--local", "--get", "notes.rewriteMode")); got != "concatenate" {
		t.Errorf("notes.rewriteMode = %q, want concatenate", got)
	}

	for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
		data, err := os.ReadFile(filepath.Join(hooksDir, hook))
		if err != nil {
			t.Fatalf("hook %s not installed: %v", hook, err)
		}
		if !strings.Contains(string(data), "# promptreceipts-managed-hook") {
			t.Errorf("hook %s missing sentinel:\n%s", hook, data)
		}
	}
	backup, err := os.ReadFile(filepath.Join(hooksDir, "commit-msg.pre-promptreceipts"))
	if err != nil || string(backup) != userCommitMsg {
		t.Errorf("commit-msg backup wrong: err=%v content=%q", err, backup)
	}
	backupPost, err := os.ReadFile(filepath.Join(hooksDir, "post-commit.pre-promptreceipts"))
	if err != nil || string(backupPost) != userPostCommit {
		t.Errorf("post-commit backup wrong: err=%v content=%q", err, backupPost)
	}

	// Existing user hooks run (chained) even when failing, and the commit still
	// gets promptreceipts wiring.
	e := e2eEntry("i1", "opencode", "ses_init", 1, "Preserve hooks test", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	r.writePending(e)
	commit := r.commit("Init wiring commit", map[string]string{"a.txt": "one\n"})
	if _, err := os.Stat(strings.ReplaceAll(markerCommitMsg, "/", string(filepath.Separator))); err != nil {
		t.Errorf("existing commit-msg hook did not run: %v", err)
	}
	if _, err := os.Stat(strings.ReplaceAll(markerPostCommit, "/", string(filepath.Separator))); err != nil {
		t.Errorf("existing post-commit hook did not run: %v", err)
	}
	if _, ok := r.note(commit); !ok {
		t.Errorf("note not attached after chained user hooks")
	}

	// Idempotent re-run: no config duplication, no extra backups, no hook churn.
	beforeCommitMsg, _ := os.ReadFile(filepath.Join(hooksDir, "commit-msg"))
	res2 := r.initWired()
	if !strings.Contains(res2.stdout, "Already configured") {
		t.Errorf("second init did not report already configured:\n%s", res2.stdout)
	}
	fetchAfter := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")), "\n")
	if len(fetchAfter) != len(fetchRefspecs) {
		t.Errorf("fetch refspec duplicated on rerun: before=%v after=%v", fetchRefspecs, fetchAfter)
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "commit-msg.pre-promptreceipts.2")); err == nil {
		t.Errorf("rerun created extra backup .2")
	}
	afterCommitMsg, _ := os.ReadFile(filepath.Join(hooksDir, "commit-msg"))
	if string(beforeCommitMsg) != string(afterCommitMsg) {
		t.Errorf("managed hook changed on idempotent rerun")
	}
	rewriteRefs := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "notes.rewriteRef")), "\n")
	if len(rewriteRefs) != 1 {
		t.Errorf("notes.rewriteRef duplicated on rerun: %v", rewriteRefs)
	}
}

func TestE2EInitSentinelStructuralDetection(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	hooksDir := r.hooksDir()
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "sentinel-user-ran.txt"))
	// This user hook mentions the documented sentinel text but is not the
	// generated shim; it must be preserved and backed up, not overwritten.
	userHook := "#!/bin/sh\n# A user hook mentioning # promptreceipts-managed-hook in prose.\necho ran >> \"" + marker + "\"\nexit 0\n"
	hookPath := filepath.Join(hooksDir, "commit-msg")
	if err := os.WriteFile(hookPath, []byte(userHook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hookPath, 0o755); err != nil {
		t.Fatal(err)
	}
	r.initWired()

	backupData, err := os.ReadFile(filepath.Join(hooksDir, "commit-msg.pre-promptreceipts"))
	if err != nil || string(backupData) != userHook {
		t.Fatalf("user hook containing sentinel text was not preserved: err=%v content=%q", err, backupData)
	}
	managedData, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatalf("managed commit-msg hook missing: %v", err)
	}
	lines := strings.Split(strings.ReplaceAll(string(managedData), "\r\n", "\n"), "\n")
	const sentinelLine = "# promptreceipts-managed-hook: installed by `promptreceipts init`; re-run init to update. Do not edit."
	if len(lines) < 2 || lines[0] != "#!/bin/sh" || lines[1] != sentinelLine {
		t.Errorf("managed shim missing anchored sentinel header:\n%s", managedData)
	}

	// The preserved user hook is chained and our trailer/note still work.
	r.writePending(e2eEntry("s1", "opencode", "ses_sentinel", 1, "Sentinel preservation", "GPT-4o", "", "gpt-4o"))
	sha, res := r.commitRes("Sentinel preservation commit", map[string]string{"sentinel.txt": "s\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if _, err := os.Stat(strings.ReplaceAll(marker, "/", string(filepath.Separator))); err != nil {
		t.Errorf("preserved user hook did not run: %v", err)
	}
	if _, ok := r.note(sha); !ok {
		t.Errorf("note not attached with preserved user hook")
	}

	// Re-running init recognizes our own shim and leaves backups untouched.
	rerun := r.initWired()
	if !strings.Contains(rerun.stdout, "Already configured") {
		t.Errorf("rerun did not report already configured:\n%s", rerun.stdout)
	}
	if _, err := os.Stat(filepath.Join(hooksDir, "commit-msg.pre-promptreceipts.2")); err == nil {
		t.Errorf("rerun created extra backup .2")
	}
	managedAfter, _ := os.ReadFile(hookPath)
	if string(managedAfter) != string(managedData) {
		t.Errorf("rerun changed managed shim")
	}
	backupAfter, _ := os.ReadFile(filepath.Join(hooksDir, "commit-msg.pre-promptreceipts"))
	if string(backupAfter) != userHook {
		t.Errorf("rerun changed preserved user hook")
	}
}

func TestE2EInitFetchRefspecConflictVariants(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	// Conflicting mappings naming refs/notes/promptreceipts on either side,
	// plus a wildcard notes mapping that must be preserved.
	r.git("config", "--local", "--add", "remote.origin.fetch", "+refs/notes/promptreceipts:refs/notes/alias")
	r.git("config", "--local", "--add", "remote.origin.fetch", "refs/notes/other:refs/notes/promptreceipts")
	r.git("config", "--local", "--add", "remote.origin.fetch", "+refs/notes/*:refs/notes/*")
	r.initWired()

	fetchRefspecs := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")), "\n")
	counts := map[string]int{}
	for _, v := range fetchRefspecs {
		counts[strings.TrimSpace(v)]++
	}
	if counts["+refs/notes/promptreceipts:refs/notes/promptreceipts"] != 1 {
		t.Errorf("canonical refspec count = %d, want 1 (%v)", counts["+refs/notes/promptreceipts:refs/notes/promptreceipts"], fetchRefspecs)
	}
	if counts["+refs/notes/promptreceipts:refs/notes/alias"] != 0 {
		t.Errorf("source-conflicting notes refspec retained: %v", fetchRefspecs)
	}
	if counts["refs/notes/other:refs/notes/promptreceipts"] != 0 {
		t.Errorf("destination-conflicting notes refspec retained: %v", fetchRefspecs)
	}
	if counts["+refs/heads/*:refs/remotes/origin/*"] != 1 {
		t.Errorf("default heads fetch refspec lost: %v", fetchRefspecs)
	}
	if counts["+refs/notes/*:refs/notes/*"] != 1 {
		t.Errorf("wildcard notes fetch refspec not preserved: %v", fetchRefspecs)
	}

	rerun := r.initWired()
	if !strings.Contains(rerun.stdout, "Already configured") {
		t.Errorf("rerun after conflict cleanup not idempotent:\n%s", rerun.stdout)
	}
	after := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")), "\n")
	if len(after) != len(fetchRefspecs) {
		t.Errorf("rerun changed fetch refspecs: before=%v after=%v", fetchRefspecs, after)
	}

	// Duplicate canonical refspecs are collapsed on a later run.
	r.git("config", "--local", "--add", "remote.origin.fetch", "+refs/notes/promptreceipts:refs/notes/promptreceipts")
	r.initWired()
	deduped := strings.Split(strings.TrimSpace(r.git("config", "--local", "--get-all", "remote.origin.fetch")), "\n")
	canonical := 0
	for _, v := range deduped {
		if strings.TrimSpace(v) == "+refs/notes/promptreceipts:refs/notes/promptreceipts" {
			canonical++
		}
	}
	if canonical != 1 {
		t.Errorf("duplicate canonical refspecs not collapsed: %v", deduped)
	}
}

func TestE2EInitDryRunAndOutsideRepo(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	res := r.cliInit("--dry-run")
	if res.code != 0 {
		t.Fatalf("init --dry-run failed: %d %s", res.code, res.stderr)
	}
	if !strings.Contains(res.stdout, "[dry-run]") {
		t.Errorf("dry-run output missing plan:\n%s", res.stdout)
	}
	if out := r.gitRes("config", "--local", "--get", "notes.rewriteMode"); out.code == 0 {
		t.Errorf("dry-run applied notes.rewriteMode: %s", out.stdout)
	}
	if out := r.gitRes("config", "--local", "--get-all", "remote.origin.fetch"); strings.Contains(out.stdout, "refs/notes/promptreceipts") {
		t.Errorf("dry-run applied notes fetch refspec: %s", out.stdout)
	}
	if _, err := os.Stat(filepath.Join(r.hooksDir(), "commit-msg")); err == nil {
		t.Errorf("dry-run installed commit-msg hook")
	}
	// Live run after dry-run applies everything.
	r.initWired()
	if got := strings.TrimSpace(r.git("config", "--local", "--get", "notes.rewriteMode")); got != "concatenate" {
		t.Errorf("live init after dry-run notes.rewriteMode = %q", got)
	}
	if _, err := os.Stat(filepath.Join(r.hooksDir(), "commit-msg")); err != nil {
		t.Errorf("live init missing commit-msg hook: %v", err)
	}

	// Unimplemented flag is reported, not silently ignored.
	bad := r.cli("init", "--ecosystem", "npm")
	if bad.code != 2 || !strings.Contains(bad.stderr, "not implemented yet") {
		t.Errorf("init --ecosystem npm = code %d stderr %q, want exit 2 + notice", bad.code, bad.stderr)
	}

	// Outside a git work tree init refuses.
	outside := t.TempDir()
	res = runCmdE2E(t, e2eBinary, outside, env, nil, "init")
	if res.code == 0 || !strings.Contains(res.stderr, "not a git work tree") {
		t.Errorf("init outside repo = code %d stderr %q, want nonzero + not-a-work-tree", res.code, res.stderr)
	}

	// Unknown remote fails cleanly.
	res = r.cli("init", "--remote", "nope")
	if res.code != 1 || !strings.Contains(res.stderr, "not found") {
		t.Errorf("init --remote nope = code %d stderr %q, want exit 1 + not found", res.code, res.stderr)
	}
}

func TestE2ECommitAttachesNoteAndTrailers(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	e1 := e2eEntry("e1", "opencode", "ses_1", 1, "Fix the login test using [REDACTED:api-key]", "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929")
	e2 := e2eEntry("e2", "copilot", "session-2", 1, "Update the dashboard layout", "copilot/auto", "", "copilot/auto")
	e2.Model.Unresolved = true
	dup := e1
	dup.Prompt = "duplicate triple should be dropped"
	r.writePending(e1, e2, dup)

	sha, res := r.commitRes("Add login fix and dashboard", map[string]string{"src.txt": "login\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if strings.Contains(res.stderr, "warning") {
		t.Errorf("unexpected warning on clean commit: %s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after attach")
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to commit %s", sha)
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("note parse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("note entries = %d, want 2 (dedupe duplicate triple)", len(entries))
	}
	if entries[0].EntryID != "e1" || entries[0].SchemaVersion != logschema.SchemaVersion {
		t.Errorf("entry 0 = %+v", entries[0])
	}
	if entries[0].Prompt != "Fix the login test using [REDACTED:api-key]" {
		t.Errorf("prompt altered unexpectedly: %q", entries[0].Prompt)
	}
	if entries[1].Conversation.Source != "copilot" || entries[1].Model.Unresolved != true {
		t.Errorf("entry 1 = %+v", entries[1])
	}

	msg := r.commitMessage(sha)
	if !strings.Contains(msg, "Add login fix and dashboard") {
		t.Errorf("commit message body missing: %q", msg)
	}
	trailers := transport.ParseTrailers(msg)
	if got := trailers[transport.TrailerLog]; len(got) != 1 || got[0] != logschema.SchemaVersion {
		t.Errorf("Log trailer = %v", got)
	}
	if got := trailers[transport.TrailerCount]; len(got) != 1 || got[0] != "2" {
		t.Errorf("Count trailer = %v, want 2", got)
	}
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("Hash trailer = %v, want %s", got, logschema.HashNoteBody([]byte(noteBody)))
	}
	sessions := trailers[transport.TrailerSession]
	if len(sessions) != 2 || sessions[0] != "opencode/ses_1" || sessions[1] != "copilot/session-2" {
		t.Errorf("Session trailers = %v", sessions)
	}
	models := trailers[transport.TrailerModel]
	if len(models) != 2 || models[0] != "Claude Sonnet 4.5" || models[1] != "copilot/auto" {
		t.Errorf("Model trailers = %v", models)
	}

	// Trailer hash uses the stored note bytes as hash anchor.
	if got := trailers[transport.TrailerHash][0]; got != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("trailer hash does not equal sha256 of stored note body")
	}
}

// Hook mechanic rationale: a true post-commit hook cannot edit the commit
// message without rewriting the commit (which changes its hash and can recurse
// into commit hooks). The installed commit-msg hook therefore writes the
// identifier trailer before the commit object exists, and the post-commit hook
// attaches the note (git notes content is not part of the commit hash). The
// commit-msg hook must not turn an empty message into a commit: the
// trailer is skipped when the message has no real content.
func TestE2EEditorCommitAndEmptyMessageTrailerHandling(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base", map[string]string{"e.txt": "base\n"})

	// Empty message fails via commit-msg hook without turning trailers into a
	// commit message.
	r.writePending(e2eEntry("ed1", "opencode", "ses_editor", 1, "Editor prompt", "GPT-4o", "", "gpt-4o"))
	r.writeFile("e.txt", "stage1\n")
	r.git("add", "-A")
	empty := r.gitResEnv([]string{"GIT_EDITOR=true"}, nil, "commit")
	if empty.code == 0 {
		t.Fatalf("commit with empty message succeeded; trailer must not make an empty message non-empty")
	}
	if !strings.Contains(empty.stderr, "empty commit message") && !strings.Contains(empty.stdout, "empty commit message") {
		t.Errorf("expected empty-message abort, got stdout=%q stderr=%q", empty.stdout, empty.stderr)
	}
	if !r.pendingExists() {
		t.Errorf("pending spool consumed by aborted empty-message commit")
	}

	// Editor commit with --verbose comments and scissors: trailer is placed
	// before the comment/scissors block and survives Git's cleanup.
	editor := filepath.Join(t.TempDir(), "editor.sh")
	script := "#!/bin/sh\nprintf 'Editor subject line\\n\\nEditor body\\n' > \"$1.out\"\ncat \"$1\" >> \"$1.out\"\nmv \"$1.out\" \"$1\"\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(editor, 0o755); err != nil {
		t.Fatal(err)
	}
	r.writeFile("e.txt", "stage2\n")
	r.git("add", "-A")
	committed := r.gitResEnv([]string{"GIT_EDITOR=" + filepath.ToSlash(editor)}, nil, "commit", "--verbose")
	if committed.code != 0 {
		t.Fatalf("editor commit failed (code %d):\nstdout: %s\nstderr: %s", committed.code, committed.stdout, committed.stderr)
	}
	sha := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	msg := r.commitMessage(sha)
	if !strings.Contains(msg, "Editor subject line") || !strings.Contains(msg, "Editor body") {
		t.Errorf("editor message missing content: %q", msg)
	}
	if strings.Contains(msg, "Please enter the commit message") || strings.Contains(msg, "diff --git") {
		t.Errorf("comment/scissors content leaked into commit message: %q", msg)
	}
	trailers := transport.ParseTrailers(msg)
	if got := trailers[transport.TrailerHash]; len(got) != 1 {
		t.Errorf("editor commit trailer missing or duplicated: %v (message=%q)", got, msg)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("editor commit did not attach note")
	}
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("editor commit trailer hash does not match note body")
	}
}

func TestE2EMissingCaptureWarnsCommitSucceeds(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	sha, res := r.commitRes("Commit without capture", map[string]string{"no-capture.txt": "x\n"})
	if res.code != 0 {
		t.Fatalf("commit failed despite warn-only requirement: %s", res.stderr)
	}
	if !strings.Contains(res.stderr, "promptreceipts: warning: no prompt log attached to this commit") {
		t.Errorf("missing capture warning absent from stderr:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "commit succeeded") {
		t.Errorf("warning does not say commit succeeded:\n%s", res.stderr)
	}
	if _, ok := r.note(sha); ok {
		t.Errorf("note unexpectedly attached without pending entries")
	}
	if strings.Contains(r.commitMessage(sha), "Promptreceipts-") {
		t.Errorf("trailer added without entries: %q", r.commitMessage(sha))
	}

	// Extractor distinguishes missing log.
	res = r.cli("extract", "HEAD")
	if res.code != 0 {
		t.Fatalf("extract failed: %d %s", res.code, res.stderr)
	}
	var got struct {
		State               string   `json:"state"`
		Commits             []string `json:"commits"`
		CommitsWithoutNotes []string `json:"commitsWithoutNotes"`
		NotesFound          int      `json:"notesFound"`
		Entries             []any    `json:"entries"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatalf("extract output not JSON: %v\n%s", err, res.stdout)
	}
	if got.State != "missing" || got.NotesFound != 0 || len(got.Entries) != 0 {
		t.Errorf("missing extract result = %+v, want missing with 0 entries", got)
	}
	if len(got.Commits) != 1 || len(got.CommitsWithoutNotes) != 1 || got.CommitsWithoutNotes[0] != sha {
		t.Errorf("commits fields = %+v", got)
	}
}

func TestE2EEmptyPendingContainerDrained(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	// A valid zero-entry container warns if no trailer exists, attaches no
	// note, and is consumed so the stale empty spool does not persist.
	r.writePendingRaw("{\"entries\":[]}\n")
	sha, res := r.commitRes("Empty pending container", map[string]string{"empty.txt": "1\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if !strings.Contains(res.stderr, "promptreceipts: warning: no prompt log attached to this commit") {
		t.Errorf("missing warning for zero-entry spool:\n%s", res.stderr)
	}
	if _, ok := r.note(sha); ok {
		t.Errorf("note attached for zero-entry spool")
	}
	if r.pendingExists() {
		t.Errorf("valid zero-entry pending spool was not drained")
	}
	if strings.Contains(r.commitMessage(sha), "Promptreceipts-") {
		t.Errorf("trailer added for zero-entry spool")
	}

	// A blank/whitespace spool is treated the same way (valid zero entries).
	r.writePendingRaw("  \n\n")
	sha2, res2 := r.commitRes("Blank pending spool", map[string]string{"empty.txt": "2\n"})
	if res2.code != 0 {
		t.Fatalf("second commit failed: %s", res2.stderr)
	}
	if !strings.Contains(res2.stderr, "promptreceipts: warning: no prompt log attached to this commit") {
		t.Errorf("missing warning for blank spool:\n%s", res2.stderr)
	}
	if r.pendingExists() {
		t.Errorf("blank pending spool was not drained")
	}
	if _, ok := r.note(sha2); ok {
		t.Errorf("note attached for blank spool")
	}

	// Missing spool afterwards warns missing capture but leaves no stale file.
	sha3, res3 := r.commitRes("No spool", map[string]string{"empty.txt": "3\n"})
	if res3.code != 0 || !strings.Contains(res3.stderr, "promptreceipts: warning: no prompt log attached to this commit") {
		t.Errorf("third commit = code %d stderr %q, want 0 + missing warning", res3.code, res3.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool exists after commits with no spool")
	}
	if _, ok := r.note(sha3); ok {
		t.Errorf("note attached without spool")
	}
}

func TestE2ERedactionAndInvalidPending(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	// Synthetic secret (never real) in an otherwise schema-valid pending entry:
	// transport re-redacts defensively before storing and warns value-free.
	rawSecret := "sk-CORPUSfakekey000000000000000000000000"
	e := e2eEntry("r1", "opencode", "ses_r", 1, "Use "+rawSecret+" for the call", "GPT-4o", "", "gpt-4o")
	r.writePending(e)
	sha, res := r.commitRes("Raw secret in spool", map[string]string{"r.txt": "r\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("note missing after defensive redaction")
	}
	if strings.Contains(noteBody, rawSecret) {
		t.Errorf("stored note contains raw synthetic secret: %s", noteBody)
	}
	if !strings.Contains(noteBody, "[REDACTED:api-key]") {
		t.Errorf("stored note missing typed placeholder: %s", noteBody)
	}
	if !strings.Contains(res.stderr, "transport redaction replaced sensitive text") {
		t.Errorf("missing transport redaction warning:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, rawSecret) {
		t.Errorf("warning leaked raw synthetic secret:\n%s", res.stderr)
	}
	if strings.Contains(r.commitMessage(sha), rawSecret) {
		t.Errorf("commit message leaked raw synthetic secret")
	}

	// Invalid schemaVersion: rejected loudly, no trailer, no note, commit
	// succeeds, and the spool is left for the author to fix.
	bad := e2eEntry("b1", "opencode", "ses_bad", 1, "Should not attach", "GPT-4o", "", "gpt-4o")
	bad.SchemaVersion = "promptreceipts-log/9.9"
	r.writePending(bad)
	sha2, res2 := r.commitRes("Invalid pending", map[string]string{"r.txt": "r2\n"})
	if res2.code != 0 {
		t.Fatalf("commit failed with invalid pending: %s", res2.stderr)
	}
	if !strings.Contains(res2.stderr, "pending prompt log entries were rejected") {
		t.Errorf("invalid pending warning absent:\n%s", res2.stderr)
	}
	if _, ok := r.note(sha2); ok {
		t.Errorf("note attached despite invalid schemaVersion")
	}
	if strings.Contains(r.commitMessage(sha2), "Promptreceipts-") {
		t.Errorf("trailer added for invalid pending: %q", r.commitMessage(sha2))
	}
	if !r.pendingExists() {
		t.Errorf("invalid pending spool was consumed; should remain for fixing")
	}
}

func TestE2EFreshCloneFetchesNoteWithInitRefspec(t *testing.T) {
	env := newE2EEnv(t)
	dev := newTestRepo(t, env)
	bare := dev.addBareRemote("origin")
	dev.initWired()

	e := e2eEntry("f1", "opencode", "ses_fetch", 1, "Prompt travels to fresh clone", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	dev.writePending(e)
	sha := dev.commit("Fresh clone source commit", map[string]string{"f.txt": "fresh\n"})

	// Branch push triggers the installed pre-push hook, which pushes the notes
	// ref alongside the branch push.
	push := dev.gitRes("push", "-u", "origin", "main")
	if push.code != 0 {
		t.Fatalf("git push failed: %s", push.stderr)
	}
	if strings.Contains(push.stderr, "failed to push") {
		t.Errorf("pre-push notes helper warned on healthy push:\n%s", push.stderr)
	}
	bareRes := runCmdE2E(t, "git", bare, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef)
	if bareRes.code != 0 {
		t.Fatalf("notes ref not pushed to bare remote by pre-push helper")
	}

	// Fresh clone: notes do not travel by default.
	freshDir := filepath.Join(t.TempDir(), "fresh")
	clone := runCmdE2E(t, "git", filepath.Dir(freshDir), env, nil, "clone", "-q", filepath.ToSlash(bare), freshDir)
	if clone.code != 0 {
		t.Fatalf("git clone failed: %s", clone.stderr)
	}
	fresh := &testRepo{t: t, dir: freshDir, env: env}
	fresh.git("config", "user.name", "Test User")
	fresh.git("config", "user.email", "test@example.com")
	if res := runCmdE2E(t, "git", freshDir, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef); res.code == 0 {
		t.Fatalf("fresh clone unexpectedly has notes ref before fetch")
	}
	fresh.initWired()
	fetch := fresh.gitRes("fetch", "origin")
	if fetch.code != 0 {
		t.Fatalf("git fetch failed after init: %s", fetch.stderr)
	}
	if res := runCmdE2E(t, "git", freshDir, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef); res.code != 0 {
		t.Fatalf("fresh clone did not fetch notes ref with init-configured refspec")
	}
	if got := strings.TrimSpace(fresh.git("rev-parse", "HEAD")); got != sha {
		t.Fatalf("fresh clone HEAD = %s, want %s", got, sha)
	}
	noteBody, ok := fresh.note(sha)
	if !ok {
		t.Fatalf("fresh clone has no note on %s after fetch", sha)
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 1 || entries[0].EntryID != "f1" {
		t.Fatalf("fresh clone note entries = %+v, err=%v", entries, err)
	}
	ext := fresh.cli("extract", "HEAD")
	if ext.code != 0 {
		t.Fatalf("extract in fresh clone failed: %d %s", ext.code, ext.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &got); err != nil {
		t.Fatalf("extract JSON: %v", err)
	}
	if got.State != "present" || len(got.Entries) != 1 || got.Entries[0].EntryID != "f1" {
		t.Errorf("fresh clone extract = %+v", got)
	}
}

func TestE2EAmendAndRebaseKeepNotes(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	e1 := e2eEntry("a1", "opencode", "ses_hist", 1, "First prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	r.writePending(e1)
	sha1 := r.commit("Base subject", map[string]string{"h.txt": "1\n"})
	note1, ok := r.note(sha1)
	if !ok {
		t.Fatalf("note1 missing")
	}

	// Amend without pending: native rewrite following copies the note. Change
	// the tree first so the amended commit hash always differs even within the
	// same timestamp second.
	r.writeFile("h.txt", "1-amended\n")
	r.git("add", "-A")
	res := r.gitRes("commit", "--amend", "--no-edit")
	if res.code != 0 {
		t.Fatalf("amend failed: %s", res.stderr)
	}
	amended := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	if amended == sha1 {
		t.Fatalf("amend did not rewrite commit")
	}
	noteAfter, ok := r.note(amended)
	if !ok {
		t.Fatalf("note did not follow amend to %s", amended)
	}
	if noteAfter != note1 {
		t.Errorf("amended note changed:\ngot:  %q\nwant: %q", noteAfter, note1)
	}
	parsed, err := logschema.ParseStream([]byte(noteAfter))
	if err != nil || len(parsed) != 1 || parsed[0].EntryID != "a1" {
		t.Fatalf("amended note entries = %+v, %v", parsed, err)
	}

	// Rebase: branch topic with two noted commits rebased onto a new base.
	r.git("checkout", "-q", "-b", "topic")
	e2 := e2eEntry("a2", "opencode", "ses_hist", 2, "Second prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	r.writePending(e2)
	topic1 := r.commit("Topic one", map[string]string{"t.txt": "t1\n"})
	e3 := e2eEntry("a3", "opencode", "ses_hist", 3, "Third prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	r.writePending(e3)
	topic2 := r.commit("Topic two", map[string]string{"t.txt": "t2\n"})

	r.git("checkout", "-q", "main")
	base2 := r.commit("Main moves", map[string]string{"m.txt": "m\n"})
	r.git("checkout", "-q", "topic")
	reb := r.gitRes("rebase", "main")
	if reb.code != 0 {
		t.Fatalf("rebase failed: %s", reb.stderr)
	}
	_ = base2
	newTopic1 := strings.TrimSpace(r.git("rev-parse", "topic~1"))
	newTopic2 := strings.TrimSpace(r.git("rev-parse", "topic"))
	if newTopic1 == topic1 || newTopic2 == topic2 {
		t.Fatalf("rebase did not rewrite topic commits")
	}
	n1, ok := r.note(newTopic1)
	if !ok {
		t.Fatalf("note missing on rebased commit 1")
	}
	n2, ok := r.note(newTopic2)
	if !ok {
		t.Fatalf("note missing on rebased commit 2")
	}
	p1, err := logschema.ParseStream([]byte(n1))
	if err != nil || len(p1) != 1 || p1[0].EntryID != "a2" {
		t.Errorf("rebased note 1 = %+v, %v", p1, err)
	}
	p2, err := logschema.ParseStream([]byte(n2))
	if err != nil || len(p2) != 1 || p2[0].EntryID != "a3" {
		t.Errorf("rebased note 2 = %+v, %v", p2, err)
	}
	ext := r.cli("extract", "main..topic")
	if ext.code != 0 {
		t.Fatalf("extract range failed: %s", ext.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &got); err != nil {
		t.Fatal(err)
	}
	sort.Slice(got.Entries, func(i, j int) bool { return got.Entries[i].Sequence < got.Entries[j].Sequence })
	if got.State != "present" || len(got.Entries) != 2 || got.Entries[0].EntryID != "a2" || got.Entries[1].EntryID != "a3" {
		t.Errorf("rebased range extract = %+v", got)
	}
}

func TestE2EAmendWithNewEntriesConcatenates(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	e1 := e2eEntry("c1", "opencode", "ses_c", 1, "Prompt one", "GPT-4o", "", "gpt-4o")
	r.writePending(e1)
	sha := r.commit("Amend base", map[string]string{"c.txt": "1\n"})
	e2 := e2eEntry("c2", "opencode", "ses_c", 2, "Prompt two", "GPT-4o", "", "gpt-4o")
	r.writePending(e2)
	r.writeFile("c.txt", "2\n")
	r.git("add", "-A")
	res := r.gitRes("commit", "--amend", "--no-edit")
	if res.code != 0 {
		t.Fatalf("amend with pending failed: %s", res.stderr)
	}
	amended := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	if amended == sha {
		t.Fatalf("amend did not rewrite")
	}
	noteBody, ok := r.note(amended)
	if !ok {
		t.Fatalf("no note on amended commit")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("amended concatenated note parse: %v", err)
	}
	ids := map[string]bool{}
	for _, e := range entries {
		ids[e.EntryID] = true
	}
	if !ids["c1"] || !ids["c2"] || len(entries) != 2 {
		t.Errorf("amended note should contain old and new entries, got %+v", entries)
	}
	ext := r.cli("extract", "HEAD")
	if ext.code != 0 {
		t.Fatalf("extract after amend failed: %s", ext.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "present" || len(got.Entries) != 2 {
		t.Errorf("extract after amend-with-pending = %+v", got)
	}
}

func TestE2ELocalSquashConcatenatesNotes(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	// Base commit without prompts (warns but succeeds).
	r.commit("Base", map[string]string{"s.txt": "base\n"})
	base := strings.TrimSpace(r.git("rev-parse", "HEAD"))

	r.writePending(e2eEntry("sq1", "opencode", "ses_sq", 1, "Squash prompt one", "Claude Sonnet", "4.5", "claude-sonnet-4-5"))
	r.commit("Squash one", map[string]string{"s.txt": "one\n"})
	r.writePending(e2eEntry("sq2", "opencode", "ses_sq", 2, "Squash prompt two", "Claude Sonnet", "4.5", "claude-sonnet-4-5"))
	r.commit("Squash two", map[string]string{"s.txt": "two\n"})

	// Sequence editor squashes the second commit into the first.
	editor := filepath.Join(t.TempDir(), "seq-editor.sh")
	script := "#!/bin/sh\nsed -i -e '2s/^pick /squash /' \"$1\"\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(editor, 0o755); err != nil {
		t.Fatal(err)
	}
	editorSlash := filepath.ToSlash(editor)
	rebaseEnv := []string{
		"GIT_SEQUENCE_EDITOR=" + editorSlash,
		"GIT_EDITOR=true",
	}
	reb := r.gitResEnv(rebaseEnv, nil, "rebase", "-i", "HEAD~2")
	if reb.code != 0 {
		t.Fatalf("interactive rebase squash failed (code %d):\nstdout: %s\nstderr: %s", reb.code, reb.stdout, reb.stderr)
	}
	commits := strings.Fields(strings.TrimSpace(r.git("rev-list", "--count", base+"..HEAD")))
	if len(commits) != 1 || commits[0] != "1" {
		t.Fatalf("squash did not produce one commit: count=%v log=%s", commits, r.git("log", "--oneline", "--all"))
	}
	squashed := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	noteBody, ok := r.note(squashed)
	if !ok {
		t.Fatalf("squashed commit lost note")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("squashed concatenated note parse: %v", err)
	}
	ids := []string{}
	for _, e := range entries {
		ids = append(ids, e.EntryID)
	}
	if len(entries) != 2 || !containsAll(ids, "sq1", "sq2") {
		t.Errorf("squashed note entries = %v, note=%s", ids, noteBody)
	}
	ext := r.cli("extract", "HEAD")
	if ext.code != 0 {
		t.Fatalf("extract squashed HEAD failed: %s", ext.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "present" || len(got.Entries) != 2 || got.Entries[0].Sequence != 1 || got.Entries[1].Sequence != 2 {
		t.Errorf("squashed extract = %+v", got)
	}
}

func containsAll(have []string, want ...string) bool {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

func TestE2EExtractorRangeMissingVsEmpty(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	// Three plain commits (hooks warn about missing capture; commits succeed).
	cA := r.commit("Commit A", map[string]string{"x.txt": "a\n"})
	cB := r.commit("Commit B", map[string]string{"x.txt": "b\n"})
	cC := r.commit("Commit C", map[string]string{"x.txt": "c\n"})

	e1 := e2eEntry("x1", "opencode", "ses_range", 1, "Range prompt one", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	e1dup := e1
	e1dup.Prompt = "same triple duplicate across notes"
	e2 := e2eEntry("x2", "opencode", "ses_range", 2, "Range prompt two", "Claude Sonnet", "4.5", "claude-sonnet-4-5")
	other := e2eEntry("y1", "copilot", "sess-other", 1, "Other conversation", "GPT-4o", "", "gpt-4o")

	// Note on B: e1 only. Note on C: e2 + duplicate e1 + other conversation.
	bodyB, _ := logschema.EncodeContainer([]logschema.Entry{e1})
	bodyC, _ := logschema.EncodeContainer([]logschema.Entry{e2, e1dup, other})
	r.writeNoteRaw(cB, string(bodyB))
	r.writeNoteRaw(cC, string(bodyC))

	res := r.cli("extract", cA+".."+cC)
	if res.code != 0 {
		t.Fatalf("extract range failed: %d %s", res.code, res.stderr)
	}
	var got struct {
		Range               string            `json:"range"`
		State               string            `json:"state"`
		Commits             []string          `json:"commits"`
		CommitsWithoutNotes []string          `json:"commitsWithoutNotes"`
		NotesFound          int               `json:"notesFound"`
		Warnings            []string          `json:"warnings"`
		Entries             []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, res.stdout)
	}
	if got.Range != cA+".."+cC {
		t.Errorf("range field = %q", got.Range)
	}
	if got.State != "present" || got.NotesFound != 2 || len(got.CommitsWithoutNotes) != 0 {
		t.Errorf("range metadata = %+v", got)
	}
	if len(got.Commits) != 2 || got.Commits[0] != cB || got.Commits[1] != cC {
		t.Errorf("commits = %v, want chronological [B C]", got.Commits)
	}
	if len(got.Entries) != 3 {
		t.Fatalf("entries = %d, want 3 (cross-note dedupe)", len(got.Entries))
	}
	// Sorted: copilot/y1 first, then opencode ses_range x1 seq1, x2 seq2.
	ids := make([]string, 0, len(got.Entries))
	for _, e := range got.Entries {
		ids = append(ids, e.Conversation.Source+"/"+e.EntryID)
	}
	if strings.Join(ids, ",") != "copilot/y1,opencode/x1,opencode/x2" {
		t.Errorf("entry order = %v", ids)
	}
	if got.Entries[1].Prompt != e1.Prompt {
		t.Errorf("dedupe did not keep first occurrence: %q", got.Entries[1].Prompt)
	}

	// Single commit B.
	resB := r.cli("extract", cB)
	if resB.code != 0 {
		t.Fatalf("extract single commit failed: %s", resB.stderr)
	}
	var gotB struct {
		State   string            `json:"state"`
		Commits []string          `json:"commits"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(resB.stdout), &gotB); err != nil {
		t.Fatal(err)
	}
	if gotB.State != "present" || len(gotB.Commits) != 1 || gotB.Commits[0] != cB || len(gotB.Entries) != 1 || gotB.Entries[0].EntryID != "x1" {
		t.Errorf("single commit extract = %+v", gotB)
	}

	// Missing log: single commit A with no note.
	resMissing := r.cli("extract", cA)
	if resMissing.code != 0 {
		t.Fatalf("extract missing failed: %s", resMissing.stderr)
	}
	var gotMissing struct {
		State               string            `json:"state"`
		CommitsWithoutNotes []string          `json:"commitsWithoutNotes"`
		NotesFound          int               `json:"notesFound"`
		Entries             []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(resMissing.stdout), &gotMissing); err != nil {
		t.Fatal(err)
	}
	if gotMissing.State != "missing" || gotMissing.NotesFound != 0 || len(gotMissing.Entries) != 0 || len(gotMissing.CommitsWithoutNotes) != 1 || gotMissing.CommitsWithoutNotes[0] != cA {
		t.Errorf("missing extract = %+v", gotMissing)
	}

	// Empty log: note exists on A but entries is empty.
	r.writeNoteRaw(cA, "{\"entries\":[]}\n")
	resEmpty := r.cli("extract", cA)
	if resEmpty.code != 0 {
		t.Fatalf("extract empty failed: %s", resEmpty.stderr)
	}
	var gotEmpty struct {
		State               string            `json:"state"`
		CommitsWithoutNotes []string          `json:"commitsWithoutNotes"`
		NotesFound          int               `json:"notesFound"`
		Entries             []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(resEmpty.stdout), &gotEmpty); err != nil {
		t.Fatal(err)
	}
	if gotEmpty.State != "empty" || gotEmpty.NotesFound != 1 || len(gotEmpty.Entries) != 0 || len(gotEmpty.CommitsWithoutNotes) != 0 {
		t.Errorf("empty extract = %+v", gotEmpty)
	}
	if gotEmpty.State == gotMissing.State {
		t.Errorf("missing and empty states are not distinguishable")
	}

	// Unknown newer schema version: warning surfaced, entry still rendered.
	newer := e2eEntry("n1", "opencode", "ses_new", 1, "Future schema prompt", "GPT-4o", "", "gpt-4o")
	newer.SchemaVersion = "promptreceipts-log/9.9"
	newerBody, _ := logschema.EncodeContainer([]logschema.Entry{newer})
	r.writeNoteRaw(cC, string(newerBody))
	resNewer := r.cli("extract", cC)
	if resNewer.code != 0 {
		t.Fatalf("extract newer schema failed: %d %s", resNewer.code, resNewer.stderr)
	}
	if !strings.Contains(resNewer.stderr, "warning") || !strings.Contains(resNewer.stdout, "\"warnings\"") {
		t.Errorf("newer schema warning missing: stdout=%s stderr=%s", resNewer.stdout, resNewer.stderr)
	}
	var gotNewer struct {
		Warnings []string          `json:"warnings"`
		Entries  []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(resNewer.stdout), &gotNewer); err != nil {
		t.Fatal(err)
	}
	if len(gotNewer.Warnings) == 0 || len(gotNewer.Entries) != 1 {
		t.Errorf("newer schema result = %+v", gotNewer)
	}

	// Malformed note is an error, not silently empty/missing.
	r.writeNoteRaw(cC, "not json at all")
	resBad := r.cli("extract", cC)
	if resBad.code != 1 {
		t.Errorf("malformed note extract code = %d, want 1 (stderr=%s)", resBad.code, resBad.stderr)
	}

	// Invalid range fails.
	resInvalid := r.cli("extract", "does-not-exist..HEAD")
	if resInvalid.code == 0 {
		t.Errorf("invalid range extract succeeded")
	}
}

func TestE2EPrePushWarnOnlyAndRecursionGuard(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.writePending(e2eEntry("p1", "opencode", "ses_push", 1, "Push prompt", "GPT-4o", "", "gpt-4o"))
	r.commit("Pre-push commit", map[string]string{"p.txt": "p\n"})

	// Notes ref exists locally; normal branch push succeeds and helper pushes
	// the notes ref to the remote.
	push := r.gitRes("push", "-u", "origin", "main")
	if push.code != 0 {
		t.Fatalf("push failed: %s", push.stderr)
	}
	if res := runCmdE2E(t, "git", bare, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef); res.code != 0 {
		t.Errorf("pre-push helper did not push notes ref to bare remote")
	}

	// Recursion guard: with the guard env set, the pre-push hook is a no-op.
	r2 := newTestRepo(t, env)
	bare2 := r2.addBareRemote("origin")
	r2.initWired()
	r2.writePending(e2eEntry("p2", "opencode", "ses_guard", 1, "Guard prompt", "GPT-4o", "", "gpt-4o"))
	r2.commit("Guard commit", map[string]string{"g.txt": "g\n"})
	guard := r2.cliEnv([]string{"PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1"}, "hook", "pre-push", "origin")
	if guard.code != 0 || guard.stderr != "" {
		t.Errorf("guarded pre-push = code %d stderr %q, want 0 and no output", guard.code, guard.stderr)
	}
	if res := runCmdE2E(t, "git", bare2, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef); res.code == 0 {
		t.Errorf("guarded pre-push pushed notes despite recursion guard")
	}

	// Documented dry-run mitigation: Git invokes pre-push for --dry-run with
	// identical args/env/stdin, but setting the guard env skips the notes
	// helper so a dry-run leaves the remote notes ref untouched.
	dry := r2.gitResEnv([]string{"PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1"}, nil, "push", "--dry-run", "origin", "main")
	if dry.code != 0 {
		t.Fatalf("guarded dry-run push failed (code %d): %s", dry.code, dry.stderr)
	}
	if res := runCmdE2E(t, "git", bare2, env, nil, "show-ref", "--verify", "--quiet", logschema.NoteRef); res.code == 0 {
		t.Errorf("guarded dry-run pushed notes ref despite guard env")
	}

	// Warn-only: notes push failure prints a banner and still exits 0.
	fail := r2.invokePrePush("does-not-exist")
	if fail.code != 0 {
		t.Errorf("pre-push failure exit code = %d, want 0 (warn-only)", fail.code)
	}
	if !strings.Contains(fail.stderr, "promptreceipts: warning: failed to push refs/notes/promptreceipts") {
		t.Errorf("pre-push failure warning missing:\n%s", fail.stderr)
	}
	if !strings.Contains(fail.stderr, "branch push continues") {
		t.Errorf("pre-push warning missing continuation statement:\n%s", fail.stderr)
	}
}

func TestE2EMergeSquashHasNoNote(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "side")
	r.writePending(e2eEntry("side1", "opencode", "ses_side", 1, "Side prompt", "GPT-4o", "", "gpt-4o"))
	sideSHA := r.commit("Side change", map[string]string{"side.txt": "side\n"})
	if _, ok := r.note(sideSHA); !ok {
		t.Fatalf("side commit missing note")
	}
	r.git("checkout", "-q", "main")
	// Local `git merge --squash` stages changes and the follow-up commit is an
	// ordinary commit with no prompt entries pending; server-side squash merge
	// has no note (accepted v1). No note should be fabricated on the squash
	// commit from the side branch.
	sq := r.gitRes("merge", "--squash", "side")
	if sq.code != 0 {
		t.Fatalf("merge --squash failed: %s", sq.stderr)
	}
	res := r.gitRes("commit", "-m", "Squash merge side")
	if res.code != 0 {
		t.Fatalf("squash commit failed: %s", res.stderr)
	}
	merged := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	if _, ok := r.note(merged); ok {
		t.Errorf("squash commit unexpectedly has a promptreceipts note")
	}
}
