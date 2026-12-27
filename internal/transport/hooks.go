package transport

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
)

func warn(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "promptreceipts: warning: "+format+"\n", args...)
}

// loadRuleLayers loads repo/org/local custom rules for the transport defensive
// redaction pass and surfaces every layer warning loudly on stderr. Failures
// are warn-only: built-in rules still run and commits are never blocked.
func loadRuleLayers(r gitutil.Repo, stderr io.Writer) []*redaction.RuleSet {
	loaded := rulelayers.LoadForRepo(r)
	for _, w := range loaded.Warnings {
		warn(stderr, "%s", w)
	}
	return loaded.RuleSets
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func commentPrefixOf(r gitutil.Repo) string {
	if v, err := r.RunString("config", "--get", "core.commentString"); err == nil {
		v = strings.TrimSpace(v)
		if v != "" && v != "auto" {
			return v
		}
	}
	if v, err := r.RunString("config", "--get", "core.commentChar"); err == nil {
		v = strings.TrimSpace(v)
		if v != "" && v != "auto" {
			if runes := []rune(v); len(runes) > 0 {
				return string(runes[0])
			}
		}
	}
	return "#"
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
// (a fixed clock so stale/future-skew filter decisions are deterministic).
func HookCommitMsgWithOptions(r gitutil.Repo, msgFile string, stderr io.Writer, opts HookOptions) error {
	rules := loadRuleLayers(r, stderr)
	entries, _, err := ReadPending(r)
	if err != nil {
		return nil // post-commit reports spool problems (single banner)
	}
	if len(entries) == 0 {
		return nil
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
	filterCfg := loadFilterConfig(r)
	kept, _ := filterPendingEntries(entries, filterCfg.Excluded, now)
	if len(kept) == 0 {
		return nil // post-commit warns about filtered entries and drains
	}
	normalized, _, err := NormalizeEntriesWithRules(kept, rules...)
	if err != nil {
		return nil // post-commit warns rejected entries
	}
	if len(normalized) == 0 {
		return nil
	}
	normalized = AttributeBranchesAt(r, normalized, "", now)
	body, err := logschema.EncodeContainer(normalized)
	if err != nil {
		return err
	}
	trailerLines := BuildTrailerLines(normalized, body)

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
	content := string(original)
	if !HasCommitMessageContent(content, commentPrefixOf(r)) {
		// Empty message: let git abort as usual instead of turning the trailer
		// into a commit message.
		return nil
	}
	stripped := content
	if HasPromptreceiptsTrailer(content) {
		stripped = StripPromptreceiptsTrailers(content)
		if err := os.WriteFile(absMsg, []byte(stripped), info.Mode().Perm()); err != nil {
			return err
		}
	}
	args := []string{"interpret-trailers", "--in-place"}
	for _, line := range trailerLines {
		args = append(args, "--trailer", line)
	}
	args = append(args, absMsg)
	if _, _, err := r.Run(args...); err != nil {
		// Restore the original message and let the commit proceed without a
		// trailer; post-commit still attaches the note and warns about the
		// missing trailer.
		_ = os.WriteFile(absMsg, original, info.Mode().Perm())
		warn(stderr, "could not add promptreceipts trailer to the commit message; commit continues without a trailer")
		return nil
	}
	return nil
}

// HookPostCommit is the git post-commit hook: it attaches the pending redacted
// entries as a git note on HEAD under refs/notes/promptreceipts, drains the
// spool after success, and prints a terminal banner when capture/redaction is
// missing, entries are rejected, or pollution filters skipped entries. It
// never fails a commit.
func HookPostCommit(r gitutil.Repo, stderr io.Writer) error {
	return HookPostCommitWithOptions(r, stderr, HookOptions{})
}

// HookPostCommitWithOptions is HookPostCommit with injectable seams for tests.
func HookPostCommitWithOptions(r gitutil.Repo, stderr io.Writer, opts HookOptions) error {
	rules := loadRuleLayers(r, stderr)
	message, err := r.RunString("log", "-1", "--format=%B", "HEAD")
	if err != nil {
		return err
	}
	entries, exists, readErr := ReadPending(r)
	if readErr != nil {
		warn(stderr, "pending prompt log spool is invalid or unreadable; no prompt log attached to this commit (commit succeeded)")
		return nil
	}
	trailerPresent := HasPromptreceiptsTrailer(message)
	sequenceKind := automatedNoteCopyKind(r)
	var commit string
	var isMerge bool
	if sequenceKind != "" || len(entries) > 0 {
		commit, isMerge, err = headCommitAndMerge(r)
		if err != nil {
			return err
		}
	}
	if len(entries) == 0 {
		if sequenceKind == "rebase" {
			// Git's rebase note rewrite copies source notes after the hook, so
			// a copied trailer without a note already present at hook time is
			// normal; only flag a genuinely missing copied log/trailer pairing.
			hasNote := headNotePresent(r, commit)
			if !trailerPresent && !hasNote {
				warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptreceipts trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
			} else if !trailerPresent && hasNote {
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, false, true))
			}
		} else if sequenceKind != "" {
			hasNote := headNotePresent(r, commit)
			switch {
			case trailerPresent && !hasNote:
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, true, false))
			case !trailerPresent && hasNote:
				warn(stderr, "%s", sequenceCopiedStateWarning(sequenceKind, false, true))
			case !trailerPresent && !hasNote:
				warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptreceipts trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
			}
		} else if !trailerPresent {
			warn(stderr, "no prompt log attached to this commit: no pending entries were captured and no promptreceipts trailer is present (capture/redaction missing or not running; commit succeeded; PR will show no prompt log attached)")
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
	if sequenceKind != "" {
		// Git runs post-commit but not commit-msg for an automatic cherry-pick,
		// revert or rebase-pick commit: attaching pending entries here would
		// misattribute them (and clash with any trailer/note carried or
		// rewritten from the source commit). Skip attach and keep the spool
		// pending for the next ordinary commit.
		warn(stderr, "%s", sequencePendingWarning(sequenceKind, len(entries)))
		hasNote := headNotePresent(r, commit)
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
	filterCfg := loadFilterConfig(r)
	kept, report := filterPendingEntries(entries, filterCfg.Excluded, now)
	if len(kept) == 0 {
		for _, w := range filterWarnings(report, filterCfg) {
			warn(stderr, "%s", w)
		}
		if !HasPromptreceiptsTrailer(message) {
			warn(stderr, "no prompt log attached to this commit: all %d pending entries were skipped by transport filters (commit succeeded)", len(entries))
		}
		// Every entry was intentionally skipped (excluded/orchestrator/stale):
		// drain the spool so skipped entries do not repeat on every commit.
		if err := ConsumePending(r); err != nil {
			warn(stderr, "could not clear pending spool after skipping filtered entries: %v", err)
		}
		return nil
	}
	normalized, redactionSummary, err := NormalizeEntriesWithRules(kept, rules...)
	if err != nil {
		warn(stderr, "pending prompt log entries were rejected; no prompt log attached to this commit: %v (commit succeeded)", err)
		return nil
	}
	if len(normalized) == 0 {
		if !HasPromptreceiptsTrailer(message) {
			warn(stderr, "no prompt log attached to this commit: no pending entries were captured (commit succeeded)")
		}
		return nil
	}
	// Attribution is recomputed here with the post-commit HEAD commit's own
	// reflog event excluded, so it produces identical fields/note body to what
	// commit-msg hashed into the trailer (including the shared future-skew
	// clock guard).
	normalized = AttributeBranchesAt(r, normalized, commit, now)
	body, err := logschema.EncodeContainer(normalized)
	if err != nil {
		warn(stderr, "could not encode prompt log entries; no prompt log attached to this commit: %v (commit succeeded)", err)
		return nil
	}
	existing, exists, err := r.ReadNote(logschema.NoteRef, commit)
	if err != nil {
		warn(stderr, "could not read existing prompt log note on %s; no note attached (commit succeeded)", shortSHA(commit))
		return nil
	}
	noteBody := body
	if exists && len(bytes.TrimSpace(existing)) > 0 {
		// Preserve an existing note (e.g. a re-run or user edit) by
		// concatenating containers, the same shape native notes concatenation
		// produces; the extractor parses the stream and deduplicates triples.
		combined := append(bytes.TrimRight(existing, "\n"), '\n', '\n')
		combined = append(combined, body...)
		noteBody = combined
	}
	if err := r.WriteNote(logschema.NoteRef, commit, noteBody); err != nil {
		warn(stderr, "could not attach prompt log note to commit %s; pending entries were left for the next commit (commit succeeded)", shortSHA(commit))
		return nil
	}
	if err := ConsumePending(r); err != nil {
		warn(stderr, "prompt log note attached to commit %s but the pending spool could not be cleared: %v", shortSHA(commit), err)
	}
	for _, w := range filterWarnings(report, filterCfg) {
		warn(stderr, "%s", w)
	}
	if redactionSummary != "" {
		warn(stderr, "transport redaction replaced sensitive text in pending entries before storing (%s); capture should have redacted already", redactionSummary)
	}
	if branchWarning := branchAttributionWarning(normalized, currentBranchName(r)); branchWarning != "" {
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
		warn(stderr, "prompt log note attached to commit %s but the commit message trailer is missing or does not match; the commit-msg hook may not be installed (run promptreceipts init)", shortSHA(commit))
	}
	return nil
}

// headCommitAndMerge resolves HEAD and reports whether it is a merge commit
// (more than one parent) in a single git invocation.
func headCommitAndMerge(r gitutil.Repo) (string, bool, error) {
	out, err := r.RunString("rev-list", "--parents", "-n", "1", "HEAD")
	if err != nil {
		return "", false, err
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

func headNotePresent(r gitutil.Repo, commit string) bool {
	if commit == "" {
		return false
	}
	_, exists, err := r.ReadNote(logschema.NoteRef, commit)
	if err != nil {
		return false
	}
	return exists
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
		return fmt.Sprintf("this %s commit carries a promptreceipts trailer and note copied from its source commit by Git's rewrite (version-dependent); the hook attached no new note or pending entries (commit succeeded)", kind)
	case hasTrailer && !hasNote:
		return fmt.Sprintf("this %s commit carries a promptreceipts trailer copied from its source commit message; any matching note comes from Git's rewrite (version/notes.rewriteRef dependent) and may appear after this hook, and the hook attached no new note or pending entries (commit succeeded)", kind)
	case !hasTrailer && hasNote:
		return fmt.Sprintf("this %s commit carries a promptreceipts note copied from its source commit by Git's rewrite (version-dependent) without a matching promptreceipts trailer in the commit message; the hook attached no new note or pending entries (commit succeeded)", kind)
	default:
		return ""
	}
}

// prePushActiveEnv guards the nested notes push inside pre-push so it cannot
// recurse into the pre-push hook again.
const prePushActiveEnv = "PROMPTRECEIPTS_PRE_PUSH_ACTIVE"

// HookPrePush pushes refs/notes/promptreceipts to the remote the user is
// pushing to. Warn-only: any failure prints a banner and exits 0 so the branch
// push proceeds. The recursion guard makes the nested push a no-op for this
// hook.
//
// Known limitations (documented in docs/transport.md): Git invokes pre-push for
// `git push --dry-run` with identical arguments/environment/stdin, so the
// nested notes push is a real remote update even on a dry-run; set
// PROMPTRECEIPTS_PRE_PUSH_ACTIVE=1 to skip this helper for one push. The hook
// also runs before the branch is accepted, so a later-rejected branch push may
// still leave the notes ref pushed.
func HookPrePush(r gitutil.Repo, remote string, stderr io.Writer) error {
	if os.Getenv(prePushActiveEnv) != "" {
		return nil
	}
	remote = strings.TrimSpace(remote)
	if remote == "" {
		warn(stderr, "pre-push hook received no remote name; refs/notes/promptreceipts was not pushed (branch push continues)")
		return nil
	}
	exists, err := r.NotesRefExists(logschema.NoteRef)
	if err != nil {
		warn(stderr, "could not inspect %s before pushing; notes were not pushed (branch push continues)", logschema.NoteRef)
		return nil
	}
	if !exists {
		return nil
	}
	extraEnv := []string{
		prePushActiveEnv + "=1",
		"GIT_TERMINAL_PROMPT=0",
	}
	if _, _, err := r.RunWithEnv(extraEnv, "push", "--no-verify", remote, logschema.NoteRef+":"+logschema.NoteRef); err != nil {
		warn(stderr, "failed to push %s to remote %q; branch push continues (push the notes ref manually if needed)", logschema.NoteRef, remote)
		return nil
	}
	return nil
}
