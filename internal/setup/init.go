// Package setup implements the repository wiring done by `promptreceipts
// init`: per-clone git-notes configuration (notes fetch refspec, rewrite
// ref/mode) and warn-only hook installation. Wrapper/pin installation,
// committed repository config and review-skill installation remain planned.
package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
)

const (
	hooksSentinel = "# promptreceipts-managed-hook"

	notesFetchRefspec = "+refs/notes/promptreceipts:refs/notes/promptreceipts"
	notesRewriteRef   = "refs/notes/promptreceipts"
	notesRewriteMode  = "concatenate"
)

var notesRefspecPattern = regexp.MustCompile(`^\+?refs/notes/promptreceipts:refs/notes/promptreceipts$`)

// Options controls init.
type Options struct {
	Remote     string
	DryRun     bool
	Executable string // binary path embedded in hook shims; defaults to os.Executable()
}

// Result reports what init did (or would do in dry-run).
type Result struct {
	RepoRoot string
	Remote   string
	HooksDir string
	DryRun   bool
	Actions  []string
	Warnings []string
}

type plannedAction struct {
	description string
	apply       func() error
}

type hookSpec struct {
	name      string
	invokeFmt string // arguments appended after `hook <name>`; empty for none
}

var hooks = []hookSpec{
	{name: "commit-msg", invokeFmt: ` "$@"`},
	{name: "post-commit", invokeFmt: ""},
	{name: "pre-push", invokeFmt: ` "$@"`},
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func shimContent(hookPath, binPath, hookName, invokeFmt string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString(hooksSentinel + ": installed by `promptreceipts init`; re-run init to update. Do not edit.\n")
	b.WriteString("# Existing hooks are preserved as <hook>.pre-promptreceipts* and chained; failures are warn-only.\n")
	b.WriteString("hook_path=" + shQuote(hookPath) + "\n")
	b.WriteString("for prev in \"$hook_path.pre-promptreceipts\" \"$hook_path\".pre-promptreceipts.*; do\n")
	b.WriteString("  if [ -f \"$prev\" ] && [ -x \"$prev\" ]; then\n")
	b.WriteString("    \"$prev\" \"$@\" || true\n")
	b.WriteString("  fi\n")
	b.WriteString("done\n")
	b.WriteString("bin=" + shQuote(binPath) + "\n")
	b.WriteString("if [ ! -x \"$bin\" ]; then\n")
	b.WriteString("  echo \"promptreceipts: warning: hook binary not found at $bin; prompt log not processed (re-run promptreceipts init)\" >&2\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("\"$bin\" hook " + hookName + invokeFmt + " || true\n")
	b.WriteString("exit 0\n")
	return b.String()
}

func isManagedHook(content []byte) bool {
	return strings.Contains(string(content), hooksSentinel)
}

func remoteExists(r gitutil.Repo, name string) bool {
	out, err := r.RunString("remote")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
}

func resolveRemote(r gitutil.Repo, requested string) (remote string, warnings []string, err error) {
	if requested != "" {
		if !remoteExists(r, requested) {
			return "", nil, fmt.Errorf("remote %q not found", requested)
		}
		return requested, nil, nil
	}
	if branch, berr := r.RunString("symbolic-ref", "--quiet", "--short", "HEAD"); berr == nil && branch != "" {
		if brRemote := strings.TrimSpace(r.ConfigGet("branch." + branch + ".remote")); brRemote != "" && brRemote != "." {
			if remoteExists(r, brRemote) {
				return brRemote, nil, nil
			}
		}
	}
	if remoteExists(r, "origin") {
		return "origin", nil, nil
	}
	return "", []string{"no git remote found; notes fetch refspec wiring skipped (add a remote and re-run promptreceipts init)"}, nil
}

func planFetchRefspec(r gitutil.Repo, remote string) (plannedAction, bool, error) {
	key := "remote." + remote + ".fetch"
	values, err := r.ConfigGetAll(key)
	if err != nil {
		return plannedAction{}, false, err
	}
	hasExact := false
	hasOtherNotesMapping := false
	for _, v := range values {
		if v == notesFetchRefspec {
			hasExact = true
		} else if notesRefspecPattern.MatchString(strings.TrimSpace(v)) {
			hasOtherNotesMapping = true
		}
	}
	if hasExact {
		return plannedAction{}, false, nil
	}
	if !hasOtherNotesMapping {
		return plannedAction{
			description: fmt.Sprintf("add %s -> %s notes fetch refspec", key, notesFetchRefspec),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--add", key, notesFetchRefspec)
				return err
			},
		}, true, nil
	}
	// Replace a conflicting notes mapping while preserving every other fetch
	// refspec (e.g. the default heads wildcard).
	kept := make([]string, 0, len(values)+1)
	for _, v := range values {
		if notesRefspecPattern.MatchString(strings.TrimSpace(v)) {
			continue
		}
		kept = append(kept, v)
	}
	kept = append(kept, notesFetchRefspec)
	return plannedAction{
		description: fmt.Sprintf("replace conflicting %s notes refspec with %s (preserving other refspecs)", key, notesFetchRefspec),
		apply: func() error {
			if _, _, err := r.Run("config", "--local", "--unset-all", key); err != nil {
				return err
			}
			for _, v := range kept {
				if _, _, err := r.Run("config", "--local", "--add", key, v); err != nil {
					return err
				}
			}
			return nil
		},
	}, true, nil
}

func planRewriteConfig(r gitutil.Repo) ([]plannedAction, error) {
	var actions []plannedAction
	rewriteRefs, err := r.ConfigGetAll("notes.rewriteRef")
	if err != nil {
		return nil, err
	}
	hasRef := false
	for _, v := range rewriteRefs {
		if strings.TrimSpace(v) == notesRewriteRef {
			hasRef = true
			break
		}
	}
	if !hasRef {
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("add notes.rewriteRef %s", notesRewriteRef),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--add", "notes.rewriteRef", notesRewriteRef)
				return err
			},
		})
	}
	if strings.TrimSpace(r.ConfigGet("notes.rewriteMode")) != notesRewriteMode {
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("set notes.rewriteMode %s", notesRewriteMode),
			apply: func() error {
				_, _, err := r.Run("config", "--local", "--replace-all", "notes.rewriteMode", notesRewriteMode)
				return err
			},
		})
	}
	return actions, nil
}

func planHooks(r gitutil.Repo, hooksDir, binPath string) ([]plannedAction, error) {
	var actions []plannedAction
	for _, spec := range hooks {
		hookPath := filepath.Join(hooksDir, spec.name)
		content, readErr := os.ReadFile(hookPath)
		exists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		}
		if exists && !isManagedHook(content) {
			backupPath := hookPath + ".pre-promptreceipts"
			if _, err := os.Stat(backupPath); err == nil {
				for n := 2; ; n++ {
					candidate := hookPath + ".pre-promptreceipts." + strconv.Itoa(n)
					if _, err := os.Stat(candidate); errors.Is(err, os.ErrNotExist) {
						backupPath = candidate
						break
					}
				}
			}
			src := hookPath
			dst := backupPath
			actions = append(actions, plannedAction{
				description: fmt.Sprintf("preserve existing %s hook as %s", spec.name, filepath.Base(dst)),
				apply:       func() error { return os.Rename(src, dst) },
			})
		}
		desired := shimContent(hookPath, binPath, spec.name, spec.invokeFmt)
		if exists && isManagedHook(content) && string(content) == desired {
			continue
		}
		verb := "install"
		if exists && isManagedHook(content) {
			verb = "update"
		} else if exists {
			verb = "replace (preserving original)"
		}
		path := hookPath
		body := desired
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("%s %s hook", verb, spec.name),
			apply: func() error {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					return err
				}
				return os.Chmod(path, 0o755)
			},
		})
	}
	return actions, nil
}

// Init wires per-clone notes configuration and hooks for repo. It is
// idempotent and preserves pre-existing hooks by moving them aside and
// chaining them from the managed shim. DryRun plans without applying.
func Init(r gitutil.Repo, opts Options) (Result, error) {
	res := Result{RepoRoot: r.Root, DryRun: opts.DryRun}
	exePath := opts.Executable
	if exePath == "" {
		exe, err := os.Executable()
		if err != nil {
			return res, fmt.Errorf("could not resolve executable path: %w", err)
		}
		exePath = exe
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		return res, err
	}
	binPath := filepath.ToSlash(absExe)

	remote, warnings, err := resolveRemote(r, opts.Remote)
	if err != nil {
		return res, err
	}
	res.Remote = remote
	res.Warnings = append(res.Warnings, warnings...)

	hooksDir, err := r.HooksDir()
	if err != nil {
		return res, err
	}
	res.HooksDir = hooksDir

	var actions []plannedAction
	if remote != "" {
		a, ok, err := planFetchRefspec(r, remote)
		if err != nil {
			return res, err
		}
		if ok {
			actions = append(actions, a)
		}
	}
	rewriteActions, err := planRewriteConfig(r)
	if err != nil {
		return res, err
	}
	actions = append(actions, rewriteActions...)
	hookActions, err := planHooks(r, hooksDir, binPath)
	if err != nil {
		return res, err
	}
	actions = append(actions, hookActions...)

	for _, a := range actions {
		res.Actions = append(res.Actions, a.description)
		if opts.DryRun {
			continue
		}
		if err := a.apply(); err != nil {
			return res, fmt.Errorf("%s: %w", a.description, err)
		}
	}
	return res, nil
}
