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
	rules := loadRuleLayers(r, stderr)
	entries, _, err := ReadPending(r)
	if err != nil {
		return nil // post-commit reports spool problems (single banner)
	}
	if len(entries) == 0 {
		return nil
	}
	normalized, _, err := NormalizeEntriesWithRules(entries, rules...)
	if err != nil {
		return nil // post-commit warns rejected entries
	}
	if len(normalized) == 0 {
		return nil
	}
	normalized = AttributeBranches(r, normalized, "")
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
// missing or entries are rejected. It never fails a commit.
func HookPostCommit(r gitutil.Repo, stderr io.Writer) error {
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
	if len(entries) == 0 {
		if !HasPromptreceiptsTrailer(message) {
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
	normalized, redactionSummary, err := NormalizeEntriesWithRules(entries, rules...)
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
	commit, err := r.RunString("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	// Attribution is recomputed here with the post-commit HEAD commit's own
	// reflog event excluded, so it produces identical fields/note body to what
	// commit-msg hashed into the trailer.
	normalized = AttributeBranches(r, normalized, commit)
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
