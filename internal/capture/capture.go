package capture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// defaultCaptureProviders returns the built-in provider registry in stable
// order. Adding or replacing a provider only requires implementing Provider and
// listing it here; shared Sync, watermark, doctor and CLI code loop generically
// over the registry.
func defaultCaptureProviders() []Provider {
	return []Provider{openCodeProvider{}, copilotProvider{}}
}

// Sync performs one hook-time capture pass for opts.Repo: it reads persisted
// local session data from the registered providers, filters and attributes
// prompts to this repository, redacts prompt/reasoning text with our engine,
// maps entries to promptreceipts-log/0.2, durably merges new entries into the
// per-worktree pending spool, and only then advances the per-clone watermark.
//
// It makes no network calls, starts no daemon or watcher, and writes no raw
// prompt/reasoning/tool output anywhere. ctx cancellation aborts at
// provider/entry checkpoints; blocking local filesystem/SQLite calls are
// bounded (size-capped reads, SQLite busy timeout/query context) but are not
// preempted mid-syscall.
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

	rawRepoRoot := strings.TrimSpace(opts.Repo.Root)
	repoRoot := normalizeAbs(rawRepoRoot)
	providers := opts.Providers
	if len(providers) == 0 {
		providers = defaultCaptureProviders()
	}

	var sessions []CapturedSession
	providerStates := map[string]json.RawMessage{}
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		name := strings.TrimSpace(provider.Name())
		if name == "" {
			result.Warnings = append(result.Warnings, "capture skipped a provider with no name")
			continue
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
		pOpts := ProviderOptions{
			RepoRoot:          repoRoot,
			RawRepoRoot:       rawRepoRoot,
			Repo:              opts.Repo,
			Now:               opts.Now,
			ExplicitLocations: append([]string(nil), opts.ProviderLocations[name]...),
			ProviderState:     cloneRawJSON(wm.Providers[name]),
			Conversations:     conversationStatesForSource(wm, name),
		}
		pres, perr := provider.Capture(ctx, pOpts)
		info := pres.Info
		if info.Source == "" {
			info.Source = name
		}
		result.Providers = append(result.Providers, info)
		result.Warnings = append(result.Warnings, pres.Warnings...)
		if perr != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Warnings = append(result.Warnings, "capture "+name+" provider failed: "+perr.Error())
		} else {
			for i := range pres.Sessions {
				if pres.Sessions[i].Source == "" {
					pres.Sessions[i].Source = name
				}
			}
			sessions = append(sessions, pres.Sessions...)
			if len(pres.State) > 0 {
				providerStates[name] = cloneRawJSON(pres.State)
			}
		}
		if err := ctx.Err(); err != nil {
			return result, err
		}
	}

	var newEntries []logschema.Entry
	cursorStates := make([]ConversationState, 0, len(sessions))
	for si := range sessions {
		s := &sessions[si]
		state := ConversationState{
			Source:         s.Source,
			ConversationID: s.ConversationID,
			ParentID:       s.ParentID,
			Cursor:         cloneRawJSON(s.Cursor),
		}
		for _, rec := range s.Prompts {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			if rec.PromptOrigin == PromptOriginOrchestrator {
				result.ExcludedCount++
				continue
			}
			if rec.Source == "" {
				rec.Source = s.Source
			}
			if rec.ConversationID == "" {
				rec.ConversationID = s.ConversationID
			}
			if rec.ParentConversationID == "" {
				rec.ParentConversationID = s.ParentID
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
			updateCursorEntry(&state, entry.EntryID, entry.Sequence, entry.Timestamp)
		}
		if state.Source != "" && state.ConversationID != "" {
			cursorStates = append(cursorStates, state)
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
	mergeCursors(wm, cursorStates, providerStates, opts.Now)
	if err := SaveWatermark(commonGitDir, wm); err != nil {
		result.Warnings = append(result.Warnings, "capture watermark could not be saved; prompts may be captured again next commit (transport deduplicates)")
	} else {
		result.WatermarkUpdated = true
	}
	return result, nil
}
