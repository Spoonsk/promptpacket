package capture

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// Sync performs one hook-time capture pass for opts.Repo: it reads persisted
// local session data from the providers, filters and attributes prompts to this
// repository, redacts prompt/reasoning text with our engine, maps entries to
// promptreceipts-log/0.2, durably merges new entries into the per-worktree
// pending spool, and only then advances the per-clone watermark.
//
// It makes no network calls, starts no daemon or watcher, and writes no raw
// prompt/reasoning/tool output anywhere. ctx cancellation aborts promptly at
// provider/entry checkpoints.
func Sync(ctx context.Context, opts Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	commonGitDir := strings.TrimSpace(opts.CommonGitDir)
	if commonGitDir == "" {
		commonGitDir = opts.Repo.CommonGitDirContext(ctx)
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
	}
	result := Result{WatermarkPath: WatermarkPath(commonGitDir)}

	wm, wmExists, wmErr := LoadWatermark(commonGitDir)
	result.WatermarkLoaded = wmExists && wmErr == nil
	if wmErr != nil {
		result.WatermarkInvalid = true
		result.Warnings = append(result.Warnings, fmt.Sprintf("capture watermark is invalid or unreadable (%s); reprocessing sessions safely (at-least-once; transport deduplicates)", wmErr.Error()))
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	overrides, overrideWarnings := resolveCopilotOverrides(ctx, opts)
	result.Warnings = append(result.Warnings, overrideWarnings...)
	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	repoRoot := normalizeAbs(opts.Repo.Root)
	pOpts := ProvidersOptions{
		RepoRoot:            repoRoot,
		OpenCodeDBPath:      strings.TrimSpace(opts.OpenCodeDBPath),
		CopilotUserDataDirs: overrides,
		Watermark:           wm,
		Now:                 opts.Now,
	}

	var sessions []CapturedSession
	openCodeRes, openErr := captureOpenCode(ctx, pOpts)
	result.Providers = append(result.Providers, openCodeRes.Info)
	result.Warnings = append(result.Warnings, openCodeRes.Warnings...)
	if openErr != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		result.Warnings = append(result.Warnings, "capture opencode provider failed: "+openErr.Error())
	} else {
		sessions = append(sessions, openCodeRes.Sessions...)
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	copilotRes, copilotErr := captureCopilot(ctx, pOpts)
	result.Providers = append(result.Providers, copilotRes.Info)
	result.Warnings = append(result.Warnings, copilotRes.Warnings...)
	if copilotErr != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		result.Warnings = append(result.Warnings, "capture copilotide provider failed: "+copilotErr.Error())
	} else {
		sessions = append(sessions, copilotRes.Sessions...)
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	// Stateful lists keep each provider session's cursor aligned with the
	// newest redacted entry actually captured from it.
	cursorSessions := make([]CapturedSession, len(sessions))
	copy(cursorSessions, sessions)

	var newEntries []logschema.Entry
	for si := range sessions {
		s := &sessions[si]
		for _, rec := range s.Prompts {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if rec.PromptOrigin == PromptOriginOrchestrator {
				result.ExcludedCount++
				continue
			}
			include, filesChanged, reason := targetPromptForRepo(rec, *s, repoRoot)
			if !include {
				result.ExcludedCount++
				_ = reason
				continue
			}
			entry, ok, redactedCounts, merr := mapPromptEntry(rec, filesChanged, opts)
			if merr != nil {
				// Fail closed: no pending write, no watermark advance, no raw
				// text stored. The caller warns loudly and attaches nothing.
				return result, errors.New("capture failed; no entries were written: " + merr.Error())
			}
			if !ok {
				result.ExcludedCount++
				continue
			}
			_ = redactedCounts
			newEntries = append(newEntries, entry)
			if s.Cursor.Source == "" {
				s.Cursor.Source = s.Source
			}
			if s.Cursor.ConversationID == "" {
				s.Cursor.ConversationID = s.ConversationID
			}
			updateCursorEntry(&s.Cursor, entry.EntryID, entry.Sequence, entry.Timestamp)
			cursorSessions[si] = *s
		}
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	newEntries = logschema.Dedupe(newEntries)
	result.CapturedEntries = len(newEntries)
	if len(newEntries) == 0 {
		return result, nil
	}
	if opts.DryRun {
		return result, nil
	}
	if opts.onBeforePendingWrite != nil {
		if err := opts.onBeforePendingWrite(); err != nil {
			return result, fmt.Errorf("capture pending write aborted: %w", err)
		}
	}

	existing, _, pendingErr := readPendingSpool(opts.PendingPath)
	if pendingErr != nil {
		result.PendingParseError = true
		result.Warnings = append(result.Warnings, "pending spool could not be read or is invalid ("+pendingErr.Error()+"); newly captured entries were not written and the watermark was not advanced")
		result.CapturedEntries = 0
		return result, nil
	}
	result.PendingExisting = len(existing)
	merged, addedUnique, writeErr := durablePendingWrite(opts.PendingPath, existing, newEntries)
	if writeErr != nil {
		result.PendingParseError = writeErr != nil
		return result, fmt.Errorf("capture pending spool write failed; watermark not advanced: %w", writeErr)
	}
	result.PendingWritten = true
	result.PendingEntries = len(merged)
	result.CapturedEntries = addedUnique

	// Advance the watermark only after the pending spool write is durable.
	mergeCursors(wm, cursorSessions, opts.Now)
	if openCodeRes.Info.DBIdentity != nil {
		wm.OpenCodeDB = openCodeRes.Info.DBIdentity
	}
	if err := SaveWatermark(commonGitDir, wm); err != nil {
		result.Warnings = append(result.Warnings, "capture watermark could not be saved; prompts may be captured again next commit (transport deduplicates)")
	} else {
		result.WatermarkUpdated = true
	}
	return result, nil
}

// resolveCopilotOverrides reads the local per-clone config override and merges
// it with explicit Options overrides. Values may optionally carry the
// SpecStory-style "copilotide:" prefix. A config read error is a loud warning
// (warn-only; default discovery still runs), never a commit blocker.
func resolveCopilotOverrides(ctx context.Context, opts Options) ([]string, []string) {
	var warnings []string
	out := make([]string, 0, len(opts.CopilotUserDataDirs)+2)
	add := func(raw string) {
		v := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(v), "copilotide:") {
			v = strings.TrimSpace(v[len("copilotide:"):])
		}
		if v == "" {
			return
		}
		for _, seen := range out {
			if pathsEqual(seen, v) {
				return
			}
		}
		out = append(out, v)
	}
	for _, v := range opts.CopilotUserDataDirs {
		add(v)
	}
	hasRepo := strings.TrimSpace(opts.Repo.Root) != "" || strings.TrimSpace(opts.Repo.GitDir) != ""
	if hasRepo {
		values, err := opts.Repo.ConfigGetAllContext(ctx, CopilotUserDataDirConfigKey)
		if err != nil {
			if ctx.Err() == nil {
				warnings = append(warnings, fmt.Sprintf("could not read %s from local git config; VS Code session override ignored (default discovery still runs)", CopilotUserDataDirConfigKey))
			}
		} else {
			for _, v := range values {
				if strings.TrimSpace(v) == "" {
					warnings = append(warnings, fmt.Sprintf("%s has an empty value; ignored", CopilotUserDataDirConfigKey))
					continue
				}
				add(v)
			}
		}
	}
	return out, warnings
}

// ResolveOpenCodeDBPath returns the OpenCode database path OpenCode itself
// uses: an explicit override, OPENCODE_DB (resolved relative to the data dir
// like OpenCode), else $XDG_DATA_HOME/opencode/opencode.db or
// ~/.local/share/opencode/opencode.db. It mirrors the pinned upstream provider
// path logic. The path is only a session location; reading is read-only.
func ResolveOpenCodeDBPath(explicit string) (path string, inMemory bool, err error) {
	if strings.TrimSpace(explicit) != "" {
		return filepath.Clean(strings.TrimSpace(explicit)), false, nil
	}
	dataDir := ""
	if xdg := strings.TrimSpace(openCodeEnv("XDG_DATA_HOME")); xdg != "" {
		dataDir = filepath.Join(filepath.FromSlash(xdg), "opencode")
	} else {
		home, herr := userHomeDir()
		if herr != nil {
			return "", false, fmt.Errorf("could not resolve home directory for OpenCode session location")
		}
		dataDir = filepath.Join(home, ".local", "share", "opencode")
	}
	override := strings.TrimSpace(openCodeEnv("OPENCODE_DB"))
	switch {
	case override == "":
		return filepath.Join(dataDir, "opencode.db"), false, nil
	case override == ":memory:":
		return "", true, nil
	case filepath.IsAbs(filepath.FromSlash(override)):
		return filepath.Clean(filepath.FromSlash(override)), false, nil
	default:
		return filepath.Join(dataDir, filepath.FromSlash(override)), false, nil
	}
}

// CopilotWorkspaceStorageRoots resolves the VS Code workspaceStorage roots to
// search: configured user-data directory overrides (append User/workspaceStorage,
// or accept a path already ending in workspaceStorage) followed by the OS
// default when no override was configured. Missing configured override roots are
// reported separately so callers can warn loudly as a missing log.
func CopilotWorkspaceStorageRoots(overrides []string) (roots []string, missingOverrides []string, defaultRoot string) {
	addRoot := func(p string) {
		if p == "" {
			return
		}
		for _, seen := range roots {
			if pathsEqual(seen, p) {
				return
			}
		}
		roots = append(roots, p)
	}
	for _, raw := range overrides {
		v := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(v), "copilotide:") {
			v = strings.TrimSpace(v[len("copilotide:"):])
		}
		if v == "" {
			continue
		}
		v = filepath.FromSlash(v)
		var candidate string
		if strings.EqualFold(filepath.Base(v), "workspaceStorage") {
			candidate = filepath.Clean(v)
		} else {
			candidate = filepath.Join(filepath.Clean(v), "User", "workspaceStorage")
		}
		if isReadableDir(candidate) {
			addRoot(candidate)
		} else {
			missingOverrides = append(missingOverrides, candidate)
		}
	}
	defaultRoot = defaultCopilotWorkspaceStorageRoot()
	if len(overrides) == 0 && defaultRoot != "" && isReadableDir(defaultRoot) {
		addRoot(defaultRoot)
	}
	return roots, missingOverrides, defaultRoot
}
