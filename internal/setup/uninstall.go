package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/skill"
	"github.com/Spoonsk/promptpacket/internal/strictjson"
)

// UninstallOptions controls uninstall. DryRun plans without changing anything;
// DeleteNotes is the only way notes are ever deleted, and only the local ref.
type UninstallOptions struct {
	DryRun      bool
	DeleteNotes bool

	// runGit is a package-test seam overriding git command execution in uninstall
	// apply closures; nil runs git normally. The CLI never sets it.
	runGit func(args ...string) ([]byte, []byte, error)
}

// sanitizeUninstallError turns apply-time errors into value-free categories.
// Git command failures report only the exit status category, never command
// arguments, config values or stderr; OS/filesystem failures report a fixed
// reason category. Action descriptions carry only safe paths/keys/counts.
func sanitizeUninstallError(err error) string {
	var cmdErr *gitutil.CommandError
	if errors.As(err, &cmdErr) {
		if code := gitutil.ExitCode(err); code >= 0 {
			return fmt.Sprintf("git command failed (exit code %d)", code)
		}
		return "git command failed"
	}
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.Is(err, os.ErrNotExist):
		return "file not found"
	case errors.Is(err, os.ErrExist):
		return "file already exists"
	default:
		return "local operation failed"
	}
}

// UninstallResult reports what uninstall did (or would do in dry-run).
type UninstallResult struct {
	RepoRoot             string
	DryRun               bool
	HooksDir             string
	Actions              []string
	Warnings             []string
	NotesRef             string
	NotesRefExists       bool
	NotesRefDeleted      bool
	NotesRefPreserved    bool
	DeleteNotesRequested bool
}

func looksPromptPacketRelatedHook(content []byte) bool {
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if strings.HasPrefix(line, hooksSentinelPrefix) {
			return true
		}
	}
	return false
}

func chooseHookBackup(hooksDir, hookName string, backups []string) (chosen string, extras []string) {
	base := filepath.Join(hooksDir, hookName+".pre-promptpacket")
	for _, p := range backups {
		if filepath.Clean(p) == filepath.Clean(base) {
			chosen = p
			break
		}
	}
	if chosen == "" && len(backups) > 0 {
		chosen = backups[0]
	}
	for _, p := range backups {
		if filepath.Clean(p) != filepath.Clean(chosen) {
			extras = append(extras, p)
		}
	}
	return chosen, extras
}

// planUninstallHooks removes only structurally recognized managed shims and
// restores preserved pre-existing hooks when the hook slot is free. Foreign or
// unrecognized hook files and extra conflicting backups are left untouched
// with warnings.
func planUninstallHooks(hooksDir string, warnings *[]string, actions *[]plannedAction) error {
	for _, spec := range hooks {
		hookPath := filepath.Join(hooksDir, spec.name)
		content, readErr := os.ReadFile(hookPath)
		exists := readErr == nil
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return fmt.Errorf("%s hook could not be read (file error)", spec.name)
		}
		backups := hookBackupPaths(hooksDir, spec.name)
		managed := exists && isManagedHook(content)
		switch {
		case managed:
			path := hookPath
			*actions = append(*actions, plannedAction{
				description: fmt.Sprintf("remove managed %s hook shim at %s", spec.name, path),
				apply:       func() error { return os.Remove(path) },
			})
			if len(backups) > 0 {
				restore, extras := chooseHookBackup(hooksDir, spec.name, backups)
				if len(extras) > 0 {
					*warnings = append(*warnings, fmt.Sprintf("%s hook has multiple preserved pre-existing hook backups; restoring %s to the hook slot and leaving %s untouched", spec.name, filepath.Base(restore), backupBaseNames(extras)))
				}
				backupPath := restore
				*actions = append(*actions, plannedAction{
					description: fmt.Sprintf("restore preserved pre-existing %s hook from %s to %s", spec.name, backupPath, hookPath),
					apply:       func() error { return os.Rename(backupPath, hookPath) },
				})
			}
		case exists:
			if len(backups) > 0 {
				*warnings = append(*warnings, fmt.Sprintf("%s hook is not a promptpacket-managed shim (left untouched); preserved pre-existing hook backup(s) %s not restored because the hook slot is occupied", spec.name, backupBaseNames(backups)))
			} else if looksPromptPacketRelatedHook(content) {
				*warnings = append(*warnings, fmt.Sprintf("%s hook looks promptpacket-related but is not a structurally recognized managed shim; left untouched", spec.name))
			}
		default:
			if len(backups) > 0 {
				restore, extras := chooseHookBackup(hooksDir, spec.name, backups)
				if len(extras) > 0 {
					*warnings = append(*warnings, fmt.Sprintf("%s hook has multiple preserved pre-existing hook backups; restoring %s to the hook slot and leaving %s untouched", spec.name, filepath.Base(restore), backupBaseNames(extras)))
				}
				backupPath := restore
				*actions = append(*actions, plannedAction{
					description: fmt.Sprintf("restore preserved pre-existing %s hook from %s to %s", spec.name, backupPath, hookPath),
					apply:       func() error { return os.Rename(backupPath, hookPath) },
				})
			}
		}
	}
	return nil
}

func removeEmptySkillDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(entries) != 0 {
		return nil
	}
	if err := os.Remove(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if entriesAfter, rerr := os.ReadDir(dir); rerr == nil && len(entriesAfter) > 0 {
			return nil
		}
		return err
	}
	return nil
}

// planUninstallReviewSkills removes only unmodified promptpacket-managed skill
// files installed by init across every embedded skill and harness, cleaning up
// each now-empty skill directory. Unmanaged and locally modified skill files
// are preserved with warnings.
func planUninstallReviewSkills(root string, warnings *[]string, actions *[]plannedAction) error {
	for _, t := range skill.Targets() {
		rel := t.RelativePath
		target := filepath.Join(root, filepath.FromSlash(rel))
		content, err := os.ReadFile(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("reading skill %s: file could not be read", rel)
		}
		inst := skill.Inspect(content)
		switch {
		case !inst.Managed:
			*warnings = append(*warnings, fmt.Sprintf("existing file %s is not a promptpacket-managed skill; left untouched", rel))
			continue
		case !inst.ValidHeader || !inst.BodyMatches:
			*warnings = append(*warnings, fmt.Sprintf("skill %s has local modifications or an invalid managed header; left untouched", rel))
			continue
		}
		path := target
		*actions = append(*actions, plannedAction{
			description: fmt.Sprintf("remove managed skill at %s", rel),
			apply: func() error {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				return nil
			},
		})
		dir := filepath.Dir(target)
		if entries, derr := os.ReadDir(dir); derr == nil && len(entries) == 1 && !entries[0].IsDir() && entries[0].Name() == filepath.Base(target) {
			dirRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(rel)))
			*actions = append(*actions, plannedAction{
				description: fmt.Sprintf("remove empty skill directory at %s", dirRel),
				apply:       func() error { return removeEmptySkillDir(dir) },
			})
		}
	}
	return nil
}

// planUninstallRepoConfig removes the init-managed committed config fields
// (reviewSkill, publicRepoAcknowledgment) while preserving unrelated fields.
// Malformed config or malformed managed fields are left untouched with a
// value-free warning; the file itself is removed only when removing managed
// fields leaves no keys.
func planUninstallRepoConfig(root string, warnings *[]string, actions *[]plannedAction) error {
	cfgPath := filepath.Join(root, repoConfigFile)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("reading %s: file could not be read (inaccessible)", repoConfigFile)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || strictjson.ValidateObject(data) != nil {
		*warnings = append(*warnings, fmt.Sprintf("committed %s is not a valid JSON object; left untouched", repoConfigFile))
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		*warnings = append(*warnings, fmt.Sprintf("committed %s is not a valid JSON object; left untouched", repoConfigFile))
		return nil
	}
	var managed []string
	if rv, ok := raw["reviewSkill"]; ok {
		var enabled bool
		if err := json.Unmarshal(rv, &enabled); err != nil {
			*warnings = append(*warnings, fmt.Sprintf("committed %s has a malformed reviewSkill field; left untouched", repoConfigFile))
			return nil
		}
		managed = append(managed, "reviewSkill")
	}
	if ackRaw, ok := raw[publicRepoAckField]; ok {
		if _, err := parsePublicRepoAcknowledgment(ackRaw); err != nil {
			*warnings = append(*warnings, fmt.Sprintf("committed %s has a malformed %s field; left untouched", repoConfigFile, publicRepoAckField))
			return nil
		}
		managed = append(managed, publicRepoAckField)
	}
	if len(managed) == 0 {
		return nil
	}
	next := make(map[string]json.RawMessage, len(raw))
	for k, v := range raw {
		if k == "reviewSkill" || k == publicRepoAckField {
			continue
		}
		next[k] = v
	}
	managedLabel := strings.Join(managed, ", ")
	if len(next) == 0 {
		path := cfgPath
		*actions = append(*actions, plannedAction{
			description: fmt.Sprintf("remove committed %s (init-managed field(s) %s; no other fields remain)", repoConfigFile, managedLabel),
			apply: func() error {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				return nil
			},
		})
		return nil
	}
	body, err := encodeRepoConfig(next)
	if err != nil {
		return fmt.Errorf("encoding %s: config could not be encoded", repoConfigFile)
	}
	path := cfgPath
	bodyCopy := body
	*actions = append(*actions, plannedAction{
		description: fmt.Sprintf("remove init-managed field(s) %s from committed %s (preserving other fields)", managedLabel, repoConfigFile),
		apply: func() error {
			mode := os.FileMode(0o644)
			if info, statErr := os.Stat(path); statErr == nil {
				mode = info.Mode().Perm()
			}
			return os.WriteFile(path, bodyCopy, mode)
		},
	})
	return nil
}

func remoteNames(r gitutil.Repo) ([]string, error) {
	out, err := r.RunString("remote")
	if err != nil {
		return nil, fmt.Errorf("could not list git remotes (git config read failed)")
	}
	var names []string
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(line)
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// planUninstallNotesConfig removes only the per-clone git-notes wiring init
// added: exact canonical notes fetch refspec entries from every configured
// remote (preserving all other refspecs), exact refs/notes/promptpacket
// entries from notes.rewriteRef (preserving other values), and
// notes.rewriteMode only when it is exactly the init-set concatenate value.
// Other git config is untouched.
func planUninstallNotesConfig(r gitutil.Repo, runGit func(args ...string) ([]byte, []byte, error), warnings *[]string, actions *[]plannedAction) error {
	remotes, err := remoteNames(r)
	if err != nil {
		return err
	}
	for _, remote := range remotes {
		key := "remote." + remote + ".fetch"
		values, verr := r.ConfigGetAll(key)
		if verr != nil {
			return fmt.Errorf("could not read %s (git config read failed)", key)
		}
		kept := make([]string, 0, len(values))
		removed := 0
		for _, v := range values {
			if strings.TrimSpace(v) == notesFetchRefspec {
				removed++
				continue
			}
			kept = append(kept, v)
		}
		for _, v := range kept {
			if isConflictingNotesRefspec(strings.TrimSpace(v)) {
				*warnings = append(*warnings, fmt.Sprintf("remote %s has another non-canonical fetch refspec naming refs/notes/promptpacket; left untouched (only the canonical init-added refspec is removed)", remote))
				break
			}
		}
		if removed == 0 {
			continue
		}
		keyCopy := key
		keptCopy := append([]string(nil), kept...)
		removedCount := removed
		*actions = append(*actions, plannedAction{
			description: fmt.Sprintf("remove canonical notes fetch refspec from %s (%d entr(y/ies); preserving %d other fetch refspec(s))", key, removedCount, len(keptCopy)),
			apply: func() error {
				if _, _, err := runGit("config", "--local", "--unset-all", keyCopy); err != nil {
					return err
				}
				for _, v := range keptCopy {
					if _, _, err := runGit("config", "--local", "--add", keyCopy, v); err != nil {
						return err
					}
				}
				return nil
			},
		})
	}

	rewriteRefs, err := r.ConfigGetAll("notes.rewriteRef")
	if err != nil {
		return fmt.Errorf("could not read notes.rewriteRef (git config read failed)")
	}
	keptRewrite := make([]string, 0, len(rewriteRefs))
	removedRewrite := 0
	for _, v := range rewriteRefs {
		if strings.TrimSpace(v) == notesRewriteRef {
			removedRewrite++
			continue
		}
		keptRewrite = append(keptRewrite, v)
	}
	if removedRewrite > 0 {
		keptCopy := append([]string(nil), keptRewrite...)
		removedCount := removedRewrite
		*actions = append(*actions, plannedAction{
			description: fmt.Sprintf("remove refs/notes/promptpacket from notes.rewriteRef (%d entr(y/ies); preserving %d other value(s))", removedCount, len(keptCopy)),
			apply: func() error {
				if _, _, err := runGit("config", "--local", "--unset-all", "notes.rewriteRef"); err != nil {
					return err
				}
				for _, v := range keptCopy {
					if _, _, err := runGit("config", "--local", "--add", "notes.rewriteRef", v); err != nil {
						return err
					}
				}
				return nil
			},
		})
	}
	modes, modeErr := r.ConfigGetAll("notes.rewriteMode")
	if modeErr != nil {
		return fmt.Errorf("could not inspect notes.rewriteMode (git config read failed)")
	}
	if len(modes) == 1 && strings.TrimSpace(modes[0]) == notesRewriteMode {
		*actions = append(*actions, plannedAction{
			description: fmt.Sprintf("remove notes.rewriteMode %s (init-set value)", notesRewriteMode),
			apply: func() error {
				_, _, err := runGit("config", "--local", "--unset-all", "notes.rewriteMode")
				return err
			},
		})
	}
	return nil
}

// Uninstall reverses only what promptpacket init installed. It is safe and
// idempotent on partially installed or already-clean repositories, respects
// core.hooksPath and linked worktrees, preserves unrelated user files, config
// and git configuration, and NEVER deletes prompt notes or
// refs/notes/promptpacket unless opts.DeleteNotes explicitly requests deleting
// the local ref (local only; no network).
func Uninstall(r gitutil.Repo, opts UninstallOptions) (UninstallResult, error) {
	res := UninstallResult{
		RepoRoot:             r.Root,
		DryRun:               opts.DryRun,
		Actions:              []string{},
		Warnings:             []string{},
		NotesRef:             notesRef,
		NotesRefPreserved:    true,
		DeleteNotesRequested: opts.DeleteNotes,
	}
	hooksDir, err := r.HooksDir()
	if err != nil {
		return res, fmt.Errorf("could not locate the git hooks directory (check core.hooksPath)")
	}
	res.HooksDir = hooksDir
	exists, err := r.NotesRefExists(notesRef)
	if err != nil {
		return res, fmt.Errorf("could not inspect %s (git ref read failed)", notesRef)
	}
	res.NotesRefExists = exists
	runGit := opts.runGit
	if runGit == nil {
		runGit = func(args ...string) ([]byte, []byte, error) {
			return r.Run(args...)
		}
	}

	if opts.DeleteNotes {
		const caveats = "Other clones and remotes may retain notes; a fetch or a stale clone's explicit `promptpacket publish --push` (or `backfill --push`) can resurrect deleted notes; existing commit messages remain without PromptPacket trailers. Remote notes deletion is manual and out of scope."
		switch {
		case opts.DryRun && exists:
			res.Warnings = append(res.Warnings, "--delete-notes explicitly requested (dry run): the local refs/notes/promptpacket ref would be deleted locally only; no deletion is performed in a dry run and no network is used. "+caveats)
		case opts.DryRun && !exists:
			res.Warnings = append(res.Warnings, "--delete-notes explicitly requested (dry run): the local refs/notes/promptpacket ref is not present, so there is nothing that would be deleted; no deletion is performed in a dry run and no network is used. "+caveats)
		case exists:
			res.Warnings = append(res.Warnings, "--delete-notes explicitly requested: only the local refs/notes/promptpacket ref is deleted locally (no network). "+caveats)
		default:
			res.Warnings = append(res.Warnings, "--delete-notes explicitly requested: the local refs/notes/promptpacket ref is not present, so nothing is deleted (no network). "+caveats)
		}
	}

	var actions []plannedAction
	if err := planUninstallHooks(hooksDir, &res.Warnings, &actions); err != nil {
		return res, err
	}
	if err := planUninstallReviewSkills(r.Root, &res.Warnings, &actions); err != nil {
		return res, err
	}
	if err := planUninstallRepoConfig(r.Root, &res.Warnings, &actions); err != nil {
		return res, err
	}
	if err := planUninstallNotesConfig(r, runGit, &res.Warnings, &actions); err != nil {
		return res, err
	}
	if opts.DeleteNotes && exists {
		actions = append(actions, plannedAction{
			description: fmt.Sprintf("delete local notes ref %s (--delete-notes; local ref only, no network)", notesRef),
			apply: func() error {
				_, _, err := runGit("update-ref", "-d", notesRef)
				return err
			},
			onSuccess: func() {
				res.NotesRefDeleted = true
				res.NotesRefPreserved = false
			},
		})
	}

	for _, a := range actions {
		if opts.DryRun {
			res.Actions = append(res.Actions, a.description)
			continue
		}
		if err := a.apply(); err != nil {
			return res, fmt.Errorf("%s: %s", a.description, sanitizeUninstallError(err))
		}
		res.Actions = append(res.Actions, a.description)
		if a.onSuccess != nil {
			a.onSuccess()
		}
	}
	return res, nil
}

// repoLooksInstalled reports whether any init-installed PromptPacket artifact
// remains, so doctor can distinguish an uninstalled/never-initialized
// repository from a broken installed setup without weakening partial-install
// diagnosis. Preserved notes, pending spool, capture watermark and preserved
// unrelated committed config fields are prompt data/config and do not count.
func repoLooksInstalled(r gitutil.Repo) bool {
	hooksDir, err := r.HooksDir()
	if err != nil {
		return true
	}
	for _, spec := range hooks {
		hookPath := filepath.Join(hooksDir, spec.name)
		content, readErr := os.ReadFile(hookPath)
		if readErr == nil {
			// Treat hand-edited sentinel-prefixed hooks as installed-artifact
			// signals too, so doctor does not label a modified managed shim as a
			// clean uninstalled state (uninstall warns about it separately).
			if isManagedHook(content) || looksPromptPacketRelatedHook(content) {
				return true
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return true
		}
		if len(hookBackupPaths(hooksDir, spec.name)) > 0 {
			return true
		}
	}
	if repoConfigHasManagedFields(r.Root) {
		return true
	}
	remotes, err := remoteNames(r)
	if err != nil {
		return true
	}
	for _, remote := range remotes {
		values, verr := r.ConfigGetAll("remote." + remote + ".fetch")
		if verr != nil {
			return true
		}
		for _, v := range values {
			trimmed := strings.TrimSpace(v)
			if trimmed == notesFetchRefspec || isConflictingNotesRefspec(trimmed) {
				return true
			}
		}
	}
	rewriteRefs, err := r.ConfigGetAll("notes.rewriteRef")
	if err != nil {
		return true
	}
	for _, v := range rewriteRefs {
		if strings.TrimSpace(v) == notesRewriteRef {
			return true
		}
	}
	modes, modeErr := r.ConfigGetAll("notes.rewriteMode")
	if modeErr != nil {
		return true
	}
	if len(modes) == 1 && strings.TrimSpace(modes[0]) == notesRewriteMode {
		return true
	}
	for _, t := range skill.Targets() {
		data, serr := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(t.RelativePath)))
		if serr == nil {
			inst := skill.Inspect(data)
			if inst.Managed && inst.ValidHeader && inst.BodyMatches {
				return true
			}
		} else if !errors.Is(serr, os.ErrNotExist) {
			return true
		}
	}
	return false
}
