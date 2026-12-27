package transport

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

type timeoutGitResult struct {
	stdout   string
	exitCode int
}

func timeoutGitRes(t *testing.T, dir string, env []string, args ...string) timeoutGitResult {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	if err == nil {
		return timeoutGitResult{stdout: out.String(), exitCode: 0}
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return timeoutGitResult{stdout: out.String(), exitCode: ee.ExitCode()}
	}
	t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	return timeoutGitResult{}
}

func timeoutTestEntry(id, session, prompt string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: "opencode", ID: session},
		Sequence:      1,
		Timestamp:     time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano),
		Prompt:        prompt,
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-20250929"},
	}
}

// newTimeoutHookRepo creates a real local git repo with one base commit and
// disables inherited git configuration so hook timeouts exercise the real
// commit-path helpers (rules, filter config, reflog attribution, notes).
func newTimeoutHookRepo(t *testing.T) (gitutil.Repo, []string) {
	t.Helper()
	env := goldenGitEnv(t)
	repoDir := t.TempDir()
	goldenRunGit(t, repoDir, env, "init", "-q", "-b", "main")
	goldenRunGit(t, repoDir, env, "config", "user.name", "Timeout Test")
	goldenRunGit(t, repoDir, env, "config", "user.email", "timeout@example.invalid")
	goldenRunGit(t, repoDir, env, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repoDir, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goldenRunGit(t, repoDir, env, "add", "base.txt")
	goldenRunGit(t, repoDir, env, "commit", "-q", "-m", "base commit")
	return gitutil.Repo{Root: repoDir, GitDir: filepath.Join(repoDir, ".git")}, env
}

func writeTimeoutPending(t *testing.T, r gitutil.Repo, entries ...logschema.Entry) {
	t.Helper()
	body, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	path := PendingPath(r)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultHookTimeoutIsGenerousAboveBudget(t *testing.T) {
	if DefaultHookTimeout != 5*time.Second {
		t.Fatalf("DefaultHookTimeout = %s, want documented 5s", DefaultHookTimeout)
	}
	if DefaultHookTimeout <= 500*time.Millisecond {
		t.Fatalf("DefaultHookTimeout %s is not generous above the ~500ms budget", DefaultHookTimeout)
	}
}

// Non-git phases now carry cancellation checkpoints where cheap: an already
// cancelled context is observed before/after spool read+parse and before/after
// entry validation/redaction work.
func TestTimeoutCheckpointsInNonGitPhases(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ReadPendingContext(ctx, gitutil.Repo{GitDir: t.TempDir()}); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadPendingContext(cancelled) error = %v, want context.Canceled", err)
	}
	entry := timeoutTestEntry("cancel-1", "ses_cancel", "Synthetic prompt SENTINEL-CANCEL-DO-NOT-ECHO")
	if _, _, err := NormalizeEntriesWithRulesContext(ctx, []logschema.Entry{entry}); !errors.Is(err, context.Canceled) {
		t.Errorf("NormalizeEntriesWithRulesContext(cancelled) error = %v, want context.Canceled", err)
	}
}

// The 25ms injected timeout cancels the phase seam waiting on ctx.Done(); the
// hook warns once, returns nil (exit 0) promptly and leaves the message file
// untouched. The seam runs on the hook goroutine (no goroutines to leak).
func TestHookCommitMsgTimeoutWarnsReturnsNilAndLeavesMessageUnchanged(t *testing.T) {
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	original := []byte("Synthetic commit message\n")
	if err := os.WriteFile(msgFile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	phases := []string{}
	opts := HookOptions{
		Timeout: 25 * time.Millisecond,
		HookStep: func(ctx context.Context, phase string) error {
			phases = append(phases, phase)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	start := time.Now()
	err := HookCommitMsgWithOptions(gitutil.Repo{}, msgFile, &stderr, opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("HookCommitMsgWithOptions returned error on timeout: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout hook took %s, want prompt return near 25ms", elapsed)
	}
	if len(phases) == 0 || phases[0] != "commit-msg:start" {
		t.Errorf("HookStep phases = %v, want commit-msg:start first", phases)
	}
	got, err := os.ReadFile(msgFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Errorf("commit message changed on timeout: got %q, want %q", got, original)
	}
	out := stderr.String()
	for _, want := range []string{"commit-msg hook exceeded", "internal commit-path timeout", "25ms", "commit succeeds", "warn-only"} {
		if !strings.Contains(out, want) {
			t.Errorf("timeout warning missing %q:\n%s", want, out)
		}
	}
}

// A timeout injected at the commit-msg write checkpoint (after real git
// lookups/attribution ran) leaves the message byte-identical and the spool
// intact for the next commit.
func TestHookCommitMsgTimeoutAtWriteLeavesMessageAndSpoolIntact(t *testing.T) {
	r, _ := newTimeoutHookRepo(t)
	const sentinel = "SENTINEL-TIMEOUT-PROMPT-DO-NOT-ECHO"
	writeTimeoutPending(t, r, timeoutTestEntry("t1", "ses_timeout", sentinel))
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	original := []byte("Synthetic commit message\n")
	if err := os.WriteFile(msgFile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	opts := HookOptions{
		Timeout: 10 * time.Second,
		HookStep: func(ctx context.Context, phase string) error {
			if phase == "commit-msg:write" {
				return context.DeadlineExceeded
			}
			return nil
		},
	}
	start := time.Now()
	err := HookCommitMsgWithOptions(r, msgFile, &stderr, opts)
	if err != nil {
		t.Fatalf("HookCommitMsgWithOptions returned error on timeout: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= opts.Timeout {
		t.Fatalf("injected timeout seam waited %s instead of returning promptly", elapsed)
	}
	got, err := os.ReadFile(msgFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Errorf("commit message changed on timeout: got %q, want %q", got, original)
	}
	if _, err := os.Stat(PendingPath(r)); err != nil {
		t.Errorf("pending spool was removed on timed-out commit-msg: %v", err)
	}
	out := stderr.String()
	if !strings.Contains(out, "commit-msg hook exceeded") {
		t.Errorf("timeout warning missing:\n%s", out)
	}
	if strings.Contains(out, sentinel) {
		t.Errorf("timeout warning leaked prompt text:\n%s", out)
	}
}

// A post-commit timeout before the note write warns, returns nil (exit 0),
// leaves no note and keeps the pending spool for the next commit. The warning
// never echoes prompt text.
func TestHookPostCommitTimeoutBeforeNoteWriteWarnsLeavesNoteAndSpool(t *testing.T) {
	r, env := newTimeoutHookRepo(t)
	const sentinel = "SENTINEL-POST-COMMIT-TIMEOUT-DO-NOT-ECHO"
	writeTimeoutPending(t, r, timeoutTestEntry("p1", "ses_post_timeout", sentinel))
	var stderr bytes.Buffer
	opts := HookOptions{
		Timeout: 10 * time.Second,
		HookStep: func(ctx context.Context, phase string) error {
			if phase == "post-commit:write-note" {
				return context.DeadlineExceeded
			}
			return nil
		},
	}
	start := time.Now()
	err := HookPostCommitWithOptions(r, &stderr, opts)
	if err != nil {
		t.Fatalf("HookPostCommitWithOptions returned error on timeout: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= opts.Timeout {
		t.Fatalf("injected timeout seam waited %s instead of returning promptly", elapsed)
	}
	out := stderr.String()
	if !strings.Contains(out, "post-commit hook exceeded") || !strings.Contains(out, "internal commit-path timeout") {
		t.Errorf("post-commit timeout warning missing:\n%s", out)
	}
	if strings.Contains(out, sentinel) {
		t.Errorf("post-commit timeout warning leaked prompt text:\n%s", out)
	}
	if _, err := os.Stat(PendingPath(r)); err != nil {
		t.Errorf("pending spool was removed on timed-out post-commit: %v", err)
	}
	head := strings.TrimSpace(string(goldenRunGit(t, r.Root, env, "rev-parse", "HEAD")))
	res := timeoutGitRes(t, r.Root, env, "notes", "--ref="+logschema.NoteRef, "show", head)
	if res.exitCode == 0 {
		t.Errorf("note was attached despite post-commit timeout:\n%s", res.stdout)
	}
}
