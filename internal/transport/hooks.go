package transport

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

func warn(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "promptpacket: warning: "+format+"\n", args...)
}

// hookTimedOut reports whether a hook run hit its internal timeout (or its
// context was canceled). The hook wrapper then prints one value-free timeout
// warning and returns nil so the installed shim exits 0 and the commit/push
// continues. No prompt text, secrets, entry content or config values are ever
// included.
func hookTimedOut(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// contextErr prefers the context error when cancellation killed a git child,
// so callers can distinguish a timeout from an ordinary git failure.
func contextErr(ctx context.Context, err error) error {
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// hookTimeoutWarning is the loud, value-free banner printed when the hard
// internal hook timeout fires. Semantics: the hook stops promptly, the commit
// still succeeds, and no new trailer/note is attached by the timed-out run.
func hookTimeoutWarning(hookName string, timeout time.Duration) string {
	switch hookName {
	case "commit-msg":
		return fmt.Sprintf("commit-msg hook exceeded the %s internal commit-path timeout; this run stopped promptly before writing any promptpacket trailer (the commit message is unchanged and the commit succeeds; warn-only)", timeout)
	default:
		return fmt.Sprintf("post-commit hook exceeded the %s internal commit-path timeout; this run stopped promptly and did not complete the note attach (an existing note is not rewritten by this run, pending entries may remain in the spool for the next commit, and the commit already succeeded; warn-only)", timeout)
	}
}

// loadRuleLayersContext loads repo/org/local custom rules for the transport
// defensive redaction pass and surfaces every layer warning loudly on stderr.
// Warnings remain value-free. Configured required repository/organization
// layers that cannot be loaded or verified also mark the result
// RequiredUnavailable so hook-time capture/attachment is withheld; ordinary
// Git commits still succeed and the pending spool is retained. Org rules are
// served from the per-clone cache only; no network call happens here.
func loadRuleLayersContext(ctx context.Context, r gitutil.Repo, stderr io.Writer) rulelayers.Loaded {
	loaded := rulelayers.LoadForRepoContext(ctx, r)
	for _, w := range loaded.Warnings {
		warn(stderr, "%s", w)
	}
	return loaded
}

// privacyUnavailable reports whether configured required privacy layers are
// not in force and PromptPacket evidence must be withheld. Nil effective means
// pure seam tests with no repository configuration (only loaded rule layers).
func privacyUnavailable(eff *config.Effective, loaded rulelayers.Loaded) bool {
	if eff == nil {
		return loaded.RequiredUnavailable
	}
	return eff.PrivacyLayerUnavailable(loaded)
}

// privacyLayerWithheldWarning is the value-free hook warning when configured
// required privacy layers are not in force. The Git commit itself still
// succeeds; PromptPacket withholds capture/trailer/note and retains the
// pending spool for explicit recovery after the layers are restored.
func privacyLayerWithheldWarning() string {
	return "prompt log withheld: configured repository/org privacy layer is not in force; no prompt log entry, trailer or note written, commit succeeds, pending spool retained; restore connectivity and re-pull policy/rules with promptpacket init, then use promptpacket backfill for missed commits"
}

// loadHookConfig resolves behavior settings for a commit-path hook from local
// files only: built-in defaults -> committed repo config -> per-machine user
// config -> org policy cache (read-only; no network fetch on the hook path).
// Config problems and org-policy-not-in-force warnings are returned to be
// printed loudly; the Effective already carries a safe per-setting fallback
// (built-in default, policy-bounded where a valid policy is in force) so the
// commit never blocks.
//
// Bootstrap limitation: the effective hookTimeoutSeconds is not known until
// config.Load finishes, while locating the shared common git dir for the org
// policy cache needs one local `git rev-parse` child. That single bootstrap
// lookup is bounded by the test-seam HookOptions.Timeout or built-in
// DefaultHookTimeout (5s), whichever is set below; wrappers record their start
// time before calling this, then deduct elapsed time from the configured
// timeout and stop before any hook phase when the remaining budget is already
// exhausted. No network call is made here.
func loadHookConfig(r gitutil.Repo, opts HookOptions) (config.Effective, []string, string) {
	if r.Root == "" && r.GitDir == "" {
		return config.DefaultEffective(), nil, ""
	}
	bootstrap := opts.Timeout
	if bootstrap <= 0 {
		bootstrap = DefaultHookTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), bootstrap)
	common := r.CommonGitDirContext(ctx)
	cancel()
	eff := config.Load(config.LoadOptions{RepoRoot: r.Root, CommonGitDir: common})
	return eff, eff.HookWarnings(), common
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func commentPrefixOfContext(ctx context.Context, r gitutil.Repo) (string, error) {
	if v, err := r.RunStringContext(ctx, "config", "--get", "core.commentString"); err == nil {
		v = strings.TrimSpace(v)
		if v != "" && v != "auto" {
			return v, nil
		}
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if v, err := r.RunStringContext(ctx, "config", "--get", "core.commentChar"); err == nil {
		v = strings.TrimSpace(v)
		if v != "" && v != "auto" {
			if runes := []rune(v); len(runes) > 0 {
				return string(runes[0]), nil
			}
		}
	} else if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "#", nil
}

// HookCommitMsg is the git commit-msg hook: it appends the identifier trailer
// to the commit message before the commit object is created. A post-commit
// hook cannot edit the message without rewriting the commit (hash change and
// recursion), so the trailer is written here and the note attaches in
// post-commit. Everything is warn-only and non-blocking; failures leave the
// message untouched.
func HookCommitMsg(r gitutil.Repo, msgFile string, stderr io.Writer) error {
	return HookCommitMsgWithOptions(r, msgFile, stderr, HookOptions{})
}

// HookCommitMsgWithOptions is HookCommitMsg with injectable seams for tests
// (a fixed clock so stale/future-skew filter decisions are deterministic, a
// timeout override and a phase seam for timeout tests). The run is bounded by
// HookOptions.Timeout when set (>0 test seam) or the effective configured
// hookTimeoutSeconds (built-in default 5s); the attach window and hook timeout
// come from the layered configuration loaded locally in the hook.
func HookCommitMsgWithOptions(r gitutil.Repo, msgFile string, stderr io.Writer, opts HookOptions) error {
	start := time.Now()
	eff, cfgWarnings, common := loadHookConfig(r, opts)
	for _, w := range cfgWarnings {
		warn(stderr, "%s", w)
	}
	timeout := opts.hookTimeoutFor(eff)
	remaining := timeout - time.Since(start)
	if remaining <= 0 {
		warn(stderr, "%s", hookTimeoutWarning("commit-msg", timeout))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), remaining)
	defer cancel()
	opts.effective = &eff
	opts.commonGitDir = common
	err := hookCommitMsg(ctx, r, msgFile, stderr, opts)
	if err == nil {
		return nil
	}
	if hookTimedOut(ctx, err) {
		warn(stderr, "%s", hookTimeoutWarning("commit-msg", timeout))
		return nil
	}
	return err
}

// orchestratorCaptureEnabled resolves the effective orchestratorPromptCapture
// setting for the hook path (nil effective means the built-in false default).
func orchestratorCaptureEnabled(eff *config.Effective) bool {
	if eff != nil {
		return eff.Bool(config.SettingOrchestratorPromptCapture)
	}
	return config.DefaultBool(config.SettingOrchestratorPromptCapture)
}

// reasoningTailCaptureEnabled resolves the effective reasoningTailCapture
// setting for the hook path. The built-in default is true, so an absent
// effective map/key still captures reasoning tails (existing behavior).
func reasoningTailCaptureEnabled(eff *config.Effective) bool {
	if eff != nil {
		if _, ok := eff.ByKey[config.SettingReasoningTailCapture]; ok {
			return eff.Bool(config.SettingReasoningTailCapture)
		}
	}
	return config.DefaultBool(config.SettingReasoningTailCapture)
}

// orchestratorMatcherFor builds the effective direct-child orchestrator
// matcher (ADR 0016) from the layered orchestratorPromptCapture setting, the
// committed repo orchestratorCaptureRules list and the local per-clone
// exact-session key parsed into cfg. Both commit hooks build it identically so
// filtering decisions (and therefore the trailer hash) match. The matcher is
// inactive unless the setting is true AND at least one rule exists; when the
// setting is false cfg carries no local rules (the key was not read).
func orchestratorMatcherFor(eff *config.Effective, cfg FilterConfig) orchestrator.Matcher {
	enabled := orchestratorCaptureEnabled(eff)
	var repoRules []orchestrator.Rule
	if eff != nil {
		repoRules = eff.OrchestratorRules
	}
	return orchestrator.NewMatcher(enabled, orchestrator.CombineRules(repoRules, cfg.OrchestratorLocal.Rules))
}

// hookCommitMsg is the cancellable implementation behind HookCommitMsgWithOptions.
// It only writes the commit message file once, after git interpret-trailers has
// succeeded on the in-memory candidate, so cancellation/timeout leaves the
// message untouched (no partial strip/trailer write).
func hookCommitMsg(ctx context.Context, r gitutil.Repo, msgFile string, stderr io.Writer, opts HookOptions) error {
	if err := opts.step(ctx, "commit-msg:start"); err != nil {
		return err
	}
	loaded := loadRuleLayersContext(ctx, r, stderr)
	if err := ctx.Err(); err != nil {
		return err
	}
	if privacyUnavailable(opts.effective, loaded) {
		warn(stderr, "%s", privacyLayerWithheldWarning())
		return nil
	}
	rules := loaded.RuleSets
	// Hook-time capture runs in commit-msg before the pending spool is read, so
	// newly appended session prompts are captured into this commit's trailer and
	// note. Capture does no network I/O, no daemon/watch, and writes only
	// redacted entries; failures warn loudly and leave the existing spool intact.
	// post-commit never captures: both hooks must see the same pending entries so
	// the commit-msg trailer hash matches the note body.
	if err := opts.step(ctx, "commit-msg:capture"); err != nil {
		return err
	}
	filterCfg := loadFilterConfigContext(ctx, r, orchestratorCaptureEnabled(opts.effective))
	if err := ctx.Err(); err != nil {
		return err
	}
	matcher := orchestratorMatcherFor(opts.effective, filterCfg)
	capRes, capErr := capture.Sync(ctx, capture.Options{
		Repo:                r,
		CommonGitDir:        opts.commonGitDir,
		PendingPath:         PendingPath(r),
		RuleSets:            rules,
		ReasoningTailLength: opts.reasoningTailLength(),
		OmitReasoningTail:   !reasoningTailCaptureEnabled(opts.effective),
		OrchestratorMatcher: matcher,
		Now:                 opts.currentTime(),
	})
	for _, w := range capRes.Warnings {
		warn(stderr, "capture: %s", w)
	}
	if capErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		warn(stderr, "capture did not write prompt entries before this commit; commit continues with any existing pending spool: %v", capErr)
	}
	if err := opts.step(ctx, "commit-msg:captured"); err != nil {
		return err
	}
	if err := opts.step(ctx, "commit-msg:spool"); err != nil {
		return err
	}
	entries, _, err := ReadPendingContext(ctx, r)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil // post-commit reports spool problems (single banner)
	}
	if len(entries) == 0 {
		return nil
	}
	if err := opts.step(ctx, "commit-msg:merge"); err != nil {
		return err
	}
	if mergeInProgress(r) {
		// Git invokes commit-msg but not post-commit for an automatic merge
		// commit, so a trailer here would be a dangling identifier (no note).
		// Skip merge commits uniformly: leave the spool pending for the next
		// non-merge commit.
		warn(stderr, "%s", mergeCommitPendingWarning(len(entries)))
		return nil
	}
	now := opts.currentTime()
	if err := opts.step(ctx, "commit-msg:filter"); err != nil {
		return err
	}
	kept, _ := filterPendingEntriesWithTailOptions(entries, filterCfg.Excluded, now, opts.staleWindowDays(), matcher.Active(), !reasoningTailCaptureEnabled(opts.effective))
	if len(kept) == 0 {
		return nil // post-commit warns about filtered entries and drains
	}
	if err := opts.step(ctx, "commit-msg:normalize"); err != nil {
		return err
	}
	normalized, _, err := NormalizeEntriesWithRulesContext(ctx, kept, rules...)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil // post-commit warns rejected entries
	}
	if len(normalized) == 0 {
		return nil
	}
	if err := opts.step(ctx, "commit-msg:attribute"); err != nil {
		return err
	}
	normalized, err = AttributeBranchesAtContext(ctx, r, normalized, "", now)
	if err != nil {
		return err
	}
	if err := opts.step(ctx, "commit-msg:encode"); err != nil {
		return err
	}
	body, err := logschema.EncodeContainer(normalized)
	if err != nil {
		return err
	}
	trailerLines := BuildTrailerLines(normalized, body)
	if err := opts.step(ctx, "commit-msg:message"); err != nil {
		return err
	}

	absMsg, err := filepath.Abs(msgFile)
	if err != nil {
		return err
	}
	info, err := os.Stat(absMsg)
	if err != nil {
		return err
	}
	original, err := os.ReadFile(absMsg)
	if err != nil {
		return err
	}
	if err := opts.step(ctx, "commit-msg:read-message"); err != nil {
		return err
	}
	content := string(original)
	commentPrefix, err := commentPrefixOfContext(ctx, r)
	if err != nil {
		return err
	}
	if !HasCommitMessageContent(content, commentPrefix) {
		// Empty message: let git abort as usual instead of turning the trailer
		// into a commit message.
		return nil
	}
	if err := opts.step(ctx, "commit-msg:write"); err != nil {
		return err
	}
	candidate := content
	if HasPromptPacketTrailer(content) {
		candidate = StripPromptPacketTrailers(content)
	}
	args := []string{"interpret-trailers"}
	for _, line := range trailerLines {
		args = append(args, "--trailer", line)
	}
	out, _, err := r.RunInputContext(ctx, []byte(candidate), args...)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Let the commit proceed without a trailer; post-commit still attaches
		// the note and warns about the missing trailer.
		warn(stderr, "could not add promptpacket trailer to the commit message; commit continues without a trailer")
		return nil
	}
	if err := opts.step(ctx, "commit-msg:commit"); err != nil {
		return err
	}
	if err := os.WriteFile(absMsg, out, info.Mode().Perm()); err != nil {
		_ = os.WriteFile(absMsg, original, info.Mode().Perm())
		warn(stderr, "could not write the promptpacket trailer to the commit message; commit continues without a trailer")
		return nil
	}
	return nil
}

// HookPostCommit is the git post-commit hook: it attaches the pending redacted
// entries as a git note on HEAD under refs/notes/promptpacket, drains the
// spool after success, and prints a terminal banner when capture/redaction is
// missing, entries are rejected, or pollution filters skipped entries. It
// never fails a commit.
func HookPostCommit(r gitutil.Repo, stderr io.Writer) error {
	return HookPostCommitWithOptions(r, stderr, HookOptions{})
}

// HookPostCommitWithOptions is HookPostCommit with injectable seams for tests.
// The run is bounded by HookOptions.Timeout when set (>0 test seam) or the
// effective configured hookTimeoutSeconds (built-in default 5s); the attach
// window and hook timeout come from the layered configuration loaded locally
// in the hook. A timeout warns once and returns nil (exit 0).
func HookPostCommitWithOptions(r gitutil.Repo, stderr io.Writer, opts HookOptions) error {
	start := time.Now()
	eff, cfgWarnings, _ := loadHookConfig(r, opts)
	for _, w := range cfgWarnings {
		warn(stderr, "%s", w)
	}
	timeout := opts.hookTimeoutFor(eff)
	remaining := timeout - time.Since(start)
	if remaining <= 0 {
		warn(stderr, "%s", hookTimeoutWarning("post-commit", timeout))
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), remaining)
	defer cancel()
	opts.effective = &eff
	err := hookPostCommit(ctx, r, stderr, opts)
	if err == nil {
		return nil
	}
	if hookTimedOut(ctx, err) {
		warn(stderr, "%s", hookTimeoutWarning("post-commit", timeout))
		return nil
	}
	return err
}

func hookPostCommit(ctx context.Context, r gitutil.Repo, stderr io.Writer, opts HookOptions) error {
	if err := opts.step(ctx, "post-commit:start"); err != nil {
		return err
	}
	loaded := loadRuleLayersContext(ctx, r, stderr)
	if err := ctx.Err(); err != nil {
		return err
	}
	if privacyUnavailable(opts.effective, loaded) {
		warn(stderr, "%s", privacyLayerWithheldWarning())
		return nil
	}
	rules := loaded.RuleSets
	if err := opts.step(ctx, "post-commit:message"); err != nil {
		return err
	}
	message, err := r.RunStringContext(ctx, "log", "-1", "--format=%B", "HEAD")
	if err != nil {
		return contextErr(ctx, err)
	}
	if err := opts.step(ctx, "post-commit:spool"); err != nil {
		return err
	}
	entries, exists, readErr := ReadPendingContext(ctx, r)
	if readErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		warn(stderr, "pending prompt log spool is invalid or unreadable; no prompt log attached to this commit (commit succeeded)")
		return nil
	}
	if err := opts.step(ctx, "post-commit:spool-read"); err != nil {
		return err
	}
	trailerPresent := HasPromptPacketTrailer(message)
	sequenceKind := automatedNoteCopyKind(r)
	var commit string
	var isMerge bool
	if sequenceKind != "" || len(entries) > 0 {
		if err := opts.step(ctx, "post-commit:head"); err != nil {
			return err
		}
		commit, isMerge, err = headCommitAndMergeContext(ctx, r)
		if err != nil {
			return contextErr(ctx, err)
		}
	}
	if len(entries) == 0 {
		if sequenceKind == "rebase" {
			// Git's rebase note rewrite copies source notes after the hook, so
			// a copied trailer without a note already present at hook time is
			// normal; only flag a genuinely missing copied log/trailer pairing.
			hasNote, err := headNotePresentContext(ctx, r, commit)
			if err != nil {
				return err
			}
			if !trailerPresent && !hasNote {
				warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptpacket trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
			} else if !trailerPresent && hasNote {
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, false, true))
			}
		} else if sequenceKind != "" {
			hasNote, err := headNotePresentContext(ctx, r, commit)
			if err != nil {
				return err
			}
			switch {
			case trailerPresent && !hasNote:
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, true, false))
			case !trailerPresent && hasNote:
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, false, true))
			case !trailerPresent && !hasNote:
				warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptpacket trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
			}
		} else if !trailerPresent {
			warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptpacket trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
		}
		// A valid zero-entry spool (`{"entries":[]}` or blank) is drained so a
		// stale empty file does not persist and repeat warnings forever.
		if exists {
			if err := ConsumePending(r); err != nil {
				warn(stderr, "could not clear empty pending spool: %v", err)
			}
		}
		return nil
	}
	if err := opts.step(ctx, "post-commit:sequence"); err != nil {
		return err
	}
	if sequenceKind != "" {
		// Git runs post-commit but not commit-msg for an automatic cherry-pick,
		// revert or rebase-pick commit: attaching pending entries here would
		// misattribute them (and clash with any trailer/note carried or
		// rewritten from the source commit). Skip attach and keep the spool
		// pending for the next ordinary commit.
		warn(stderr, "%s", sequencePendingWarning(sequenceKind, len(entries)))
		hasNote, err := headNotePresentContext(ctx, r, commit)
		if err != nil {
			return err
		}
		if w := sequenceCopiedStateWarning(sequenceKind, trailerPresent, hasNote); w != "" {
			warn(stderr, "%s", w)
		}
		return nil
	}
	if isMerge && !trailerPresent {
		// Merge commit created after a conflict resolution (`git commit` runs
		// commit-msg and post-commit, unlike automatic `git merge` which runs
		// commit-msg only). commit-msg skipped the trailer; skip the note too
		// and keep the spool pending so commit-msg/post-commit agree and no
		// prompt is misattributed or lost.
		warn(stderr, "%s", mergeCommitPendingWarning(len(entries)))
		return nil
	}
	now := opts.currentTime()
	if err := opts.step(ctx, "post-commit:filter"); err != nil {
		return err
	}
	filterCfg := loadFilterConfigContext(ctx, r, orchestratorCaptureEnabled(opts.effective))
	if err := ctx.Err(); err != nil {
		return err
	}
	matcher := orchestratorMatcherFor(opts.effective, filterCfg)
	kept, report := filterPendingEntriesWithTailOptions(entries, filterCfg.Excluded, now, opts.staleWindowDays(), matcher.Active(), !reasoningTailCaptureEnabled(opts.effective))
	if len(kept) == 0 {
		for _, w := range filterWarnings(report, filterCfg) {
			warn(stderr, "%s", w)
		}
		if !HasPromptPacketTrailer(message) {
			warn(stderr, "no prompt log attached to this commit: all %d pending entries were skipped by transport filters (commit succeeded)", len(entries))
		}
		// Every entry was intentionally skipped (excluded/orchestrator/stale):
		// drain the spool so skipped entries do not repeat on every commit.
		if err := ConsumePending(r); err != nil {
			warn(stderr, "could not clear pending spool after skipping filtered entries: %v", err)
		}
		return nil
	}
	if err := opts.step(ctx, "post-commit:normalize"); err != nil {
		return err
	}
	normalized, redactionSummary, err := NormalizeEntriesWithRulesContext(ctx, kept, rules...)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		warn(stderr, "pending prompt log entries were rejected; no prompt log attached to this commit: %v (commit succeeded)", err)
		return nil
	}
	if len(normalized) == 0 {
		if !HasPromptPacketTrailer(message) {
			warn(stderr, "no prompt log attached to this commit: no pending entries were captured (commit succeeded)")
		}
		return nil
	}
	// Attribution is recomputed here with the post-commit HEAD commit's own
	// reflog event excluded, so it produces identical fields/note body to what
	// commit-msg hashed into the trailer (including the shared future-skew
	// clock guard).
	if err := opts.step(ctx, "post-commit:attribute"); err != nil {
		return err
	}
	normalized, err = AttributeBranchesAtContext(ctx, r, normalized, commit, now)
	if err != nil {
		return err
	}
	if err := opts.step(ctx, "post-commit:encode"); err != nil {
		return err
	}
	body, err := logschema.EncodeContainer(normalized)
	if err != nil {
		warn(stderr, "could not encode prompt log entries; no prompt log attached to this commit: %v (commit succeeded)", err)
		return nil
	}
	if err := opts.step(ctx, "post-commit:read-note"); err != nil {
		return err
	}
	existing, noteExists, err := r.ReadNoteContext(ctx, logschema.NoteRef, commit)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		warn(stderr, "could not read existing prompt log note on %s; no note attached (commit succeeded)", shortSHA(commit))
		return nil
	}
	noteBody := body
	if noteExists && len(bytes.TrimSpace(existing)) > 0 {
		// Preserve an existing note (e.g. a re-run or user edit) by
		// concatenating containers, the same shape native notes concatenation
		// produces; the extractor parses the stream and deduplicates triples.
		combined := append(bytes.TrimRight(existing, "\n"), '\n', '\n')
		combined = append(combined, body...)
		noteBody = combined
	}
	commitBranch, err := currentBranchNameContext(ctx, r)
	if err != nil {
		return err
	}
	if err := opts.step(ctx, "post-commit:write-note"); err != nil {
		return err
	}
	// Commit point: the note write is the only mutation that must not be
	// interrupted once started; if cancellation kills git the note is not
	// written and the spool remains for the next commit.
	if err := r.WriteNoteContext(ctx, logschema.NoteRef, commit, noteBody); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		warn(stderr, "could not attach prompt log note to commit %s; pending entries were left for the next commit (commit succeeded)", shortSHA(commit))
		return nil
	}
	// After a successful note write, drain the spool and print value-free
	// warnings without additional timeout checkpoints so a note never lands
	// without clearing the consumed spool.
	if err := ConsumePending(r); err != nil {
		warn(stderr, "prompt log note attached to commit %s but the pending spool could not be cleared: %v", shortSHA(commit), err)
	}
	for _, w := range filterWarnings(report, filterCfg) {
		warn(stderr, "%s", w)
	}
	if redactionSummary != "" {
		warn(stderr, "transport redaction replaced sensitive text in pending entries before storing (%s); capture should have redacted already", redactionSummary)
	}
	if branchWarning := branchAttributionWarning(normalized, commitBranch); branchWarning != "" {
		warn(stderr, "%s", branchWarning)
	}
	trailers := ParseTrailers(message)
	expectedHash := logschema.HashNoteBody(body)
	matched := false
	for _, h := range trailers[TrailerHash] {
		if h == expectedHash {
			matched = true
			break
		}
	}
	if !matched {
		warn(stderr, "prompt log note attached to commit %s but the commit message trailer is missing or does not match; the commit-msg hook may not be installed (run promptpacket init)", shortSHA(commit))
	}
	return nil
}

// headCommitAndMergeContext resolves HEAD and reports whether it is a merge
// commit (more than one parent) in a single git invocation.
func headCommitAndMergeContext(ctx context.Context, r gitutil.Repo) (string, bool, error) {
	out, err := r.RunStringContext(ctx, "rev-list", "--parents", "-n", "1", "HEAD")
	if err != nil {
		return "", false, contextErr(ctx, err)
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return "", false, fmt.Errorf("could not resolve HEAD")
	}
	return fields[0], len(fields) > 2, nil
}

// mergeInProgress reports whether a merge commit is being created (MERGE_HEAD
// exists in this worktree's git dir). Squash merges do not write MERGE_HEAD,
// so ordinary squash commits still attach pending entries normally.
func mergeInProgress(r gitutil.Repo) bool {
	_, err := os.Stat(filepath.Join(r.GitDir, "MERGE_HEAD"))
	return err == nil
}

func mergeCommitPendingWarning(count int) string {
	return fmt.Sprintf("%d pending prompt entries were not attached to this merge commit; merge commits are skipped so prompts are not misattributed, and the spool remains pending for the next non-merge commit (commit succeeded)", count)
}

// automatedNoteCopyKind reports whether post-commit is running for an
// automatic cherry-pick, revert or rebase-pick commit created by Git without
// commit-msg. Git writes the automatic action to this worktree's HEAD reflog
// (`cherry-pick: ...`, `revert: ...`, `rebase (pick): ...` / `rebase
// (continue): ...`); a manual `git commit` (including conflict resolution)
// writes a `commit...:` action, so it returns "" and attaches normally. State
// files/directories are a fallback for hook timing variations or missing reflog.
func automatedNoteCopyKind(r gitutil.Repo) string {
	action := latestReflogAction(r)
	switch {
	case strings.HasPrefix(action, "cherry-pick:"):
		return "cherry-pick"
	case strings.HasPrefix(action, "revert:"):
		return "revert"
	case strings.HasPrefix(action, "rebase"):
		return "rebase"
	case strings.HasPrefix(action, "commit"):
		return ""
	}
	if rebaseInProgress(r) {
		return "rebase"
	}
	if _, err := os.Stat(filepath.Join(r.GitDir, "CHERRY_PICK_HEAD")); err == nil {
		return "cherry-pick"
	}
	if _, err := os.Stat(filepath.Join(r.GitDir, "REVERT_HEAD")); err == nil {
		return "revert"
	}
	return ""
}

func latestReflogAction(r gitutil.Repo) string {
	data, err := os.ReadFile(filepath.Join(r.GitDir, "logs", "HEAD"))
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		_, action, ok := strings.Cut(line, "\t")
		if !ok {
			return ""
		}
		return action
	}
	return ""
}

func rebaseInProgress(r gitutil.Repo) bool {
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if info, err := os.Stat(filepath.Join(r.GitDir, dir)); err == nil && info.IsDir() {
			return true
		}
	}
	_, err := os.Stat(filepath.Join(r.GitDir, "REBASE_HEAD"))
	return err == nil
}

func headNotePresentContext(ctx context.Context, r gitutil.Repo, commit string) (bool, error) {
	if commit == "" {
		return false, nil
	}
	_, exists, err := r.ReadNoteContext(ctx, logschema.NoteRef, commit)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	return exists, nil
}

func sequencePendingWarning(kind string, count int) string {
	return fmt.Sprintf("%d pending prompt entries were not attached to this automatic %s commit; git runs post-commit without commit-msg for automatic %s commits, so the spool remains pending for the next ordinary commit (commit succeeded)", count, kind, kind)
}

// sequenceCopiedStateWarning is conditional on what is actually present on the
// commit at hook time. Git versions differ on whether cherry-pick/revert copies
// notes with notes.rewriteRef (and note copying may land after this hook), so
// the wording never claims a note is absent for certain or that notes are never
// copied.
func sequenceCopiedStateWarning(kind string, hasTrailer, hasNote bool) string {
	switch {
	case hasTrailer && hasNote:
		return fmt.Sprintf("this %s commit carries a promptpacket trailer and note copied from its source commit by Git's rewrite (version-dependent); the hook attached no new note or pending entries (commit succeeded)", kind)
	case hasTrailer && !hasNote:
		return fmt.Sprintf("this %s commit carries a promptpacket trailer copied from its source commit message; any matching note comes from Git's rewrite (version/notes.rewriteRef dependent) and may appear after this hook, and the hook attached no new note or pending entries (commit succeeded)", kind)
	case !hasTrailer && hasNote:
		return fmt.Sprintf("this %s commit carries a promptpacket note copied from its source commit by Git's rewrite (version-dependent) without a matching promptpacket trailer in the commit message; the hook attached no new note or pending entries (commit succeeded)", kind)
	default:
		return ""
	}
}

// HookPrePush is the git pre-push hook entry point kept for compatibility
// with installed shims (including legacy managed shims from older versions).
//
// The pre-push hook performs NO implicit remote writes, ever: it does not push
// notes, does not contact the network and never mutates any remote ref, so a
// normal push, a `git push --dry-run` and a later-rejected branch push all
// leave every remote ref (including refs/notes/promptpacket) unchanged. Notes
// are published only by the explicit, previewable `promptpacket publish --push`
// command (or explicit `promptpacket backfill --push`), never implicitly from a
// branch push. Warn-only: always returns nil so a push is never blocked.
//
// The remote argument and writer are accepted for shim compatibility; the
// obsolete PROMPTPACKET_PRE_PUSH_ACTIVE recursion guard is no longer needed
// (the variable is harmless/ignored if set).
func HookPrePush(r gitutil.Repo, remote string, stderr io.Writer) error {
	return nil
}
