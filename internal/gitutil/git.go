// Package gitutil wraps the git commands the transport, extractor, setup and
// hooks need. It always shells out to the local git executable so behaviour
// matches the clone's real config (notes, hooks paths, worktrees).
package gitutil

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func runGit(dir string, stdin []byte, extraEnv []string, args ...string) ([]byte, []byte, error) {
	cmd := exec.Command("git", args...)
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

// RunInput executes git in the repository root with stdin.
func (r Repo) RunInput(stdin []byte, args ...string) (stdout, stderr []byte, err error) {
	return runGit(r.Root, stdin, nil, args...)
}

// RunWithEnv executes git in the repository root with extra environment
// variables appended to the inherited environment.
func (r Repo) RunWithEnv(extraEnv []string, args ...string) (stdout, stderr []byte, err error) {
	return runGit(r.Root, nil, extraEnv, args...)
}

// RunString returns trimmed stdout as a string.
func (r Repo) RunString(args ...string) (string, error) {
	out, _, err := r.Run(args...)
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
	out, stderr, err := r.Run("config", "--local", "--get-all", key)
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
	raw := strings.TrimRight(string(out), "\r\n")
	if raw == "" {
		return nil, nil
	}
	return strings.Split(raw, "\n"), nil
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
	if out, err := r.RunString("rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil && out != "" {
		return filepath.Clean(out)
	}
	out, err := r.RunString("rev-parse", "--git-common-dir")
	if err != nil || strings.TrimSpace(out) == "" {
		return r.GitDir
	}
	p := filepath.Clean(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Root, p)
	}
	return filepath.Clean(p)
}
