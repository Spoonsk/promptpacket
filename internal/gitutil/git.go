// Package gitutil wraps the git commands the transport, extractor, setup and
// hooks need. It always shells out to the local git executable so behaviour
// matches the clone's real config (notes, hooks paths, worktrees).
package gitutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Repo identifies a git work tree and its (absolute) git dir. In a linked
// worktree GitDir is the per-worktree directory under .git/worktrees/<name>;
// hooks and notes live in the shared repository.
type Repo struct {
	Root   string
	GitDir string
}

// CommandError captures a failed git invocation without including stdin (note
// bodies or commit messages can be large).
type CommandError struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *CommandError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		return fmt.Sprintf("git %s: %v", strings.Join(e.Args, " "), e.Err)
	}
	return fmt.Sprintf("git %s: %v: %s", strings.Join(e.Args, " "), e.Err, msg)
}

func (e *CommandError) Unwrap() error { return e.Err }

// ExitCode returns the process exit code for a CommandError, or -1 if the
// failure was not an exit status.
func ExitCode(err error) int {
	var ce *CommandError
	if errors.As(err, &ce) {
		var ee *exec.ExitError
		if errors.As(ce.Err, &ee) {
			return ee.ExitCode()
		}
	}
	return -1
}

// WaitDelay bounds how long Wait blocks on stdout/stderr pipes still held open
// by child processes after a cancelled git command is killed (for example a
// git helper spawned by the timed-out hook path).
const commandWaitDelay = 250 * time.Millisecond

func runGit(dir string, stdin []byte, extraEnv []string, args ...string) ([]byte, []byte, error) {
	return runGitContext(context.Background(), dir, stdin, extraEnv, args...)
}

func runGitContext(ctx context.Context, dir string, stdin []byte, extraEnv []string, args ...string) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// If the command is cancelled (hook timeout), kill the process and bound
	// how long Wait waits for pipes that a surviving grandchild may hold.
	cmd.WaitDelay = commandWaitDelay
	err := cmd.Run()
	if err != nil {
		return stdout.Bytes(), stderr.Bytes(), &CommandError{
			Args:   append([]string(nil), args...),
			Stderr: stderr.String(),
			Err:    err,
		}
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

// Discover locates the work tree and git dir for cwd (or the process working
// directory when cwd is empty).
func Discover(cwd string) (Repo, error) {
	rootOut, rootErr, err := runGit(cwd, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repo{}, err
	}
	gitDirOut, gitDirErr, err := runGit(cwd, nil, nil, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return Repo{}, err
	}
	root := filepath.Clean(strings.TrimSpace(string(rootOut)))
	gitDir := filepath.Clean(strings.TrimSpace(string(gitDirOut)))
	if root == "" || root == "." {
		return Repo{}, fmt.Errorf("could not determine repository root (%s)", strings.TrimSpace(string(rootErr)))
	}
	if gitDir == "" {
		return Repo{}, fmt.Errorf("could not determine git dir (%s)", strings.TrimSpace(string(gitDirErr)))
	}
	return Repo{Root: root, GitDir: gitDir}, nil
}

// Run executes git in the repository root.
func (r Repo) Run(args ...string) (stdout, stderr []byte, err error) {
	return runGit(r.Root, nil, nil, args...)
}

// RunContext executes git in the repository root, cancelling the child process
// when ctx is done. The commit-path hook timeout uses it so a stuck local git
// command does not stall the commit.
func (r Repo) RunContext(ctx context.Context, args ...string) (stdout, stderr []byte, err error) {
	return runGitContext(ctx, r.Root, nil, nil, args...)
}

// RunInput executes git in the repository root with stdin.
func (r Repo) RunInput(stdin []byte, args ...string) (stdout, stderr []byte, err error) {
	return runGit(r.Root, stdin, nil, args...)
}

// RunInputContext executes git in the repository root with stdin and
// cancellation.
func (r Repo) RunInputContext(ctx context.Context, stdin []byte, args ...string) (stdout, stderr []byte, err error) {
	return runGitContext(ctx, r.Root, stdin, nil, args...)
}

// RunWithEnv executes git in the repository root with extra environment
// variables appended to the inherited environment.
func (r Repo) RunWithEnv(extraEnv []string, args ...string) (stdout, stderr []byte, err error) {
	return runGit(r.Root, nil, extraEnv, args...)
}

// RunWithEnvContext executes git in the repository root with extra environment
// variables appended to the inherited environment and cancellation/timeout via
// ctx. Network-facing explicit commands (publish preview/push) use it so a hung
// helper cannot block indefinitely.
func (r Repo) RunWithEnvContext(ctx context.Context, extraEnv []string, args ...string) (stdout, stderr []byte, err error) {
	return runGitContext(ctx, r.Root, nil, extraEnv, args...)
}

// RunString returns trimmed stdout as a string.
func (r Repo) RunString(args ...string) (string, error) {
	out, _, err := r.Run(args...)
	return strings.TrimSpace(string(out)), err
}

// RunStringContext returns trimmed stdout as a string with cancellation.
func (r Repo) RunStringContext(ctx context.Context, args ...string) (string, error) {
	out, _, err := r.RunContext(ctx, args...)
	return strings.TrimSpace(string(out)), err
}

// HooksDir resolves the directory git reads hooks from, respecting
// core.hooksPath and linked worktrees.
func (r Repo) HooksDir() (string, error) {
	out, stderr, err := r.Run("rev-parse", "--path-format=absolute", "--git-path", "hooks")
	if err == nil {
		return filepath.Clean(strings.TrimSpace(string(out))), nil
	}
	// Older git without --path-format: fall back to a relative path resolved
	// against the repository root.
	out, stderr, err = r.Run("rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", &CommandError{Args: []string{"rev-parse", "--git-path", "hooks"}, Stderr: string(stderr), Err: err}
	}
	p := strings.TrimSpace(string(out))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	return filepath.Clean(p), nil
}

// ConfigGetAll returns all values for a git config key (empty when unset).
func (r Repo) ConfigGetAll(key string) ([]string, error) {
	return r.ConfigGetAllContext(context.Background(), key)
}

// ConfigGetAllContext is ConfigGetAll with cancellation.
func (r Repo) ConfigGetAllContext(ctx context.Context, key string) ([]string, error) {
	out, stderr, err := r.RunContext(ctx, "config", "--local", "--get-all", key)
	if err != nil {
		if ExitCode(err) == 1 && strings.TrimSpace(string(stderr)) == "" {
			return nil, nil
		}
		// git config exits 1 with empty stderr for an unset key.
		if ExitCode(err) == 1 {
			return nil, nil
		}
		return nil, err
	}
	// A successful --get-all means at least one matching value exists; an
	// empty/blank successful output represents empty value(s), which callers
	// must be able to warn about instead of treating the key as unset.
	normalized := strings.ReplaceAll(string(out), "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return []string{""}, nil
	}
	return strings.Split(normalized, "\n"), nil
}

// ConfigGet returns one configured value, or "" when unset.
func (r Repo) ConfigGet(key string) string {
	out, _, err := r.Run("config", "--local", "--get", key)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\r\n")
}

// CommonGitDir resolves the shared repository git dir so linked worktrees read
// and write the same per-clone caches. Falls back to the per-worktree GitDir
// when git cannot report a common dir.
func (r Repo) CommonGitDir() string {
	return r.CommonGitDirContext(context.Background())
}

// CommonGitDirContext is CommonGitDir with cancellation.
func (r Repo) CommonGitDirContext(ctx context.Context) string {
	if out, err := r.RunStringContext(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil && out != "" {
		return filepath.Clean(out)
	}
	if ctx.Err() != nil {
		return r.GitDir
	}
	out, err := r.RunStringContext(ctx, "rev-parse", "--git-common-dir")
	if err != nil || strings.TrimSpace(out) == "" {
		return r.GitDir
	}
	p := filepath.Clean(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	return filepath.Clean(p)
}
