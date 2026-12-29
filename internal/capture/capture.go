package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// defaultCaptureProviders returns the built-in provider registry in stable
// order. Adding or replacing a provider only requires implementing Provider and
// listing it here; shared Sync, watermark, doctor and CLI code loop generically
// over the registry.
func defaultCaptureProviders() []Provider {
	return []Provider{openCodeProvider{}, copilotProvider{}, claudeCodeProvider{}}
}

// Sync performs one hook-time capture pass for opts.Repo: it reads persisted
// local session data from the registered providers, filters and attributes
// prompts to this repository, redacts prompt/reasoning text with our engine,
// maps entries to promptpacket-log/0.2, durably merges new entries into the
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

	newEntries, cursorStates, providerStates, err := collectCaptureEntries(ctx, opts, wm, &result)
	if err != nil {
		return result, err
	}
	newEntries = logschema.Dedupe(newEntries)
	result.CapturedEntries = len(newEntries)
	if opts.DryRun {
		return result, nil
	}
	if len(newEntries) == 0 {
		// No new redacted entries means nothing can attach, so a provider's
		// identity/cursor state updates can be persisted without a pending
		// spool write (there is no attach ordering hazard). Only write when
		// the persisted state actually changed; an unchanged provider set
		// leaves the watermark file byte-identical.
		if captureStateChanged(wm, cursorStates, providerStates) {
			mergeCursors(wm, cursorStates, providerStates, opts.Now)
			if err := SaveWatermark(commonGitDir, wm); err != nil {
				result.Warnings = append(result.Warnings, "capture watermark could not be saved; prompts may be captured again next commit (transport deduplicates)")
			} else {
				result.WatermarkUpdated = true
			}
		}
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

func rawJSONEqual(a, b json.RawMessage) bool {
	if len(bytes.TrimSpace(a)) == 0 && len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	if bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b)) {
		return true
	}
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}

// captureStateChanged reports whether provider cursor/identity state from this
// run differs from what is already persisted in the watermark.
func captureStateChanged(wm *Watermark, cursors []ConversationState, providers map[string]json.RawMessage) bool {
	if wm == nil {
		return false
	}
	for name, raw := range providers {
		if strings.TrimSpace(name) == "" || len(raw) == 0 {
			continue
		}
		existing, ok := wm.Providers[name]
		if !ok || !rawJSONEqual(existing, raw) {
			return true
		}
	}
	for _, st := range cursors {
		if st.Source == "" || st.ConversationID == "" {
			continue
		}
		key := conversationKey(st.Source, st.ConversationID)
		prev, ok := wm.Conversations[key]
		if !ok {
			if len(st.Cursor) > 0 || st.ParentID != "" || st.LastEntryID != "" || st.LastSequence != 0 || st.LastTimestamp != "" {
				return true
			}
			continue
		}
		if st.ParentID != "" && st.ParentID != prev.ParentID {
			return true
		}
		if len(st.Cursor) > 0 && !rawJSONEqual(st.Cursor, prev.Cursor) {
			return true
		}
		if st.LastEntryID != "" && st.LastEntryID != prev.LastEntryID {
			return true
		}
		if st.LastSequence != 0 && st.LastSequence != prev.LastSequence {
			return true
		}
		if st.LastTimestamp != "" && st.LastTimestamp != prev.LastTimestamp {
			return true
		}
	}
	return false
}

// collectCaptureEntries runs the configured providers and maps their raw
// sessions to redacted promptpacket-log/0.2 entries. wm nil means a full scan
// (no watermark cursors or provider state supplied to providers).
func collectCaptureEntries(ctx context.Context, opts Options, wm *Watermark, result *Result) (newEntries []logschema.Entry, cursorStates []ConversationState, providerStates map[string]json.RawMessage, err error) {
	rawRepoRoot := strings.TrimSpace(opts.Repo.Root)
	repoRoot := normalizeAbs(rawRepoRoot)
	providers := opts.Providers
	if len(providers) == 0 {
		providers = defaultCaptureProviders()
	}

	var sessions []CapturedSession
	providerStates = map[string]json.RawMessage{}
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
			return nil, nil, nil, err
		}
		var providerState json.RawMessage
		var conversations map[string]ConversationState
		if wm != nil {
			providerState = cloneRawJSON(wm.Providers[name])
			conversations = conversationStatesForSource(wm, name)
		}
		pOpts := ProviderOptions{
			RepoRoot:            repoRoot,
			RawRepoRoot:         rawRepoRoot,
			Repo:                opts.Repo,
			Now:                 opts.Now,
			ExplicitLocations:   append([]string(nil), opts.ProviderLocations[name]...),
			ProviderState:       providerState,
			Conversations:       conversations,
			OrchestratorMatcher: opts.OrchestratorMatcher,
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
				return nil, nil, nil, ctx.Err()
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
			return nil, nil, nil, err
		}
	}

	cursorStates = make([]ConversationState, 0, len(sessions))
	for si := range sessions {
		s := &sessions[si]
		state := ConversationState{
			Source:         s.Source,
			ConversationID: s.ConversationID,
			ParentID:       s.ParentID,
			Cursor:         cloneRawJSON(s.Cursor),
		}
		matchedOrchestrator := 0
		for _, rec := range s.Prompts {
			if err := ctx.Err(); err != nil {
				return nil, nil, nil, err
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
			if rec.PromptOrigin == PromptOriginOrchestrator {
				// Structural identification (ADR 0016): a prompt from a direct
				// child session (ParentID set) is orchestrator-classified. It is
				// captured only when the record still carries structural child
				// linkage (session parent id or explicit record parent id) AND the
				// effective opt-in matcher is active and selects this direct child
				// by structural metadata (source, session id, title, responding
				// agent) or match-all. Requiring linkage prevents a future provider
				// that folds subagent messages into a top-level conversation from
				// being opted in by match-all/source; grandchild hierarchy is
				// never returned by providers, so deeper levels stay excluded.
				structuralChild := strings.TrimSpace(s.ParentID) != "" || strings.TrimSpace(rec.ParentConversationID) != ""
				if !structuralChild || !opts.OrchestratorMatcher.Matches(rec.Source, rec.ConversationID, s.Title, rec.Agent) {
					result.ExcludedCount++
					continue
				}
				rec.OrchestratorOptIn = true
				matchedOrchestrator++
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
				return nil, nil, nil, errors.New("capture failed; no entries were written: " + merr.Error())
			}
			if !ok {
				result.ExcludedCount++
				continue
			}
			_ = redactedCounts
			newEntries = append(newEntries, entry)
			updateCursorEntry(&state, entry.EntryID, entry.Sequence, entry.Timestamp)
		}
		// Direct-child sessions that matched no rule are not watermarked/cursored
		// so a later opt-in rule can still capture them; matched child sessions
		// carry their own conversation cursor like any other captured session.
		if s.ParentID != "" && matchedOrchestrator == 0 {
			continue
		}
		if state.Source != "" && state.ConversationID != "" {
			cursorStates = append(cursorStates, state)
		}
	}
	if ctx.Err() != nil {
		return nil, nil, nil, ctx.Err()
	}
	return newEntries, cursorStates, providerStates, nil
}

// BackfillScan is the result of a full, cursor-independent capture scan used
// by backfill. Entries are already redacted and schema-validated; they can be
// attached to existing commits as notes. CommitWatermark advances the normal
// capture watermark after notes have been written so subsequent hooks do not
// re-emit the same prompts.
type BackfillScan struct {
	Result            Result
	Entries           []logschema.Entry
	cursorStates      []ConversationState
	providerStates    map[string]json.RawMessage
	maxEntryTimestamp time.Time
}

// FullScan performs a read-only full scan of all configured harness sources,
// ignoring any existing capture watermark cursors. It maps and redacts every
// human prompt relevant to this repository and returns the entries for
// backfill; it writes neither the pending spool nor the watermark.
func FullScan(ctx context.Context, opts Options) (BackfillScan, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return BackfillScan{}, err
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	commonGitDir := strings.TrimSpace(opts.CommonGitDir)
	if commonGitDir == "" {
		commonGitDir = opts.Repo.CommonGitDirContext(ctx)
		if ctx.Err() != nil {
			return BackfillScan{}, ctx.Err()
		}
	}
	scan := BackfillScan{
		Result:         Result{WatermarkPath: WatermarkPath(commonGitDir)},
		providerStates: map[string]json.RawMessage{},
	}
	entries, cursorStates, providerStates, err := collectCaptureEntries(ctx, opts, nil, &scan.Result)
	if err != nil {
		return scan, err
	}
	entries = logschema.Dedupe(entries)
	scan.Entries = entries
	scan.cursorStates = cursorStates
	scan.providerStates = providerStates
	scan.Result.CapturedEntries = len(entries)
	for _, e := range entries {
		if ts, perr := time.Parse(time.RFC3339Nano, e.Timestamp); perr == nil {
			if scan.maxEntryTimestamp.IsZero() || ts.UTC().After(scan.maxEntryTimestamp) {
				scan.maxEntryTimestamp = ts.UTC()
			}
		}
	}
	return scan, nil
}

// MaxEntryTimestamp returns the newest redacted entry timestamp seen by the
// full scan (zero when there are no entries).
func (s BackfillScan) MaxEntryTimestamp() time.Time {
	return s.maxEntryTimestamp
}

// CommitWatermark merges the full scan's provider cursors into the per-clone
// capture watermark and saves it. Call only after backfilled notes have been
// written successfully.
func (s BackfillScan) CommitWatermark(commonGitDir string, now time.Time) error {
	if len(s.cursorStates) == 0 && len(s.providerStates) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	wm, _, err := LoadWatermark(commonGitDir)
	if err != nil {
		return err
	}
	mergeCursors(wm, s.cursorStates, s.providerStates, now)
	return SaveWatermark(commonGitDir, wm)
}
