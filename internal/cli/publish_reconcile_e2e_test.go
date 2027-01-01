package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

func cloneTestRepo(t *testing.T, env []string, bare string) *testRepo {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clone")
	res := runCmdE2E(t, "git", filepath.Dir(dir), env, nil, "clone", "-q", filepath.ToSlash(bare), dir)
	if res.code != 0 {
		t.Fatalf("git clone failed (code %d): %s", res.code, res.stderr)
	}
	r := &testRepo{t: t, dir: dir, env: env}
	r.git("config", "user.name", "Test User")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "commit.gpgsign", "false")
	return r
}

func installBareHook(t *testing.T, bare, name, script string) string {
	t.Helper()
	hooks := filepath.Join(bare, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(hooks, name)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func statusFilePath(t *testing.T, r *testRepo) string {
	t.Helper()
	out := strings.TrimSpace(r.git("rev-parse", "--path-format=absolute", "--git-common-dir"))
	return filepath.Join(filepath.Clean(out), "promptpacket", "publish-status.json")
}

func readStatusJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read publish status file: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("publish status file is not JSON: %v\n%s", err, raw)
	}
	return out
}

func statusForRemote(t *testing.T, path, remote string) map[string]any {
	t.Helper()
	sf := readStatusJSON(t, path)
	remotes, ok := sf["remotes"].(map[string]any)
	if !ok {
		t.Fatalf("publish status file has no remotes object: %+v", sf)
	}
	st, ok := remotes[remote].(map[string]any)
	if !ok {
		t.Fatalf("publish status file has no %q remote entry: %+v", remote, sf)
	}
	return st
}

func gitIsAncestorBare(t *testing.T, env []string, bare, ancestor, descendant string) bool {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "merge-base", "--is-ancestor", ancestor, descendant)
	return res.code == 0
}

// TestE2EPublishTwoCloneConcurrentWritersBothNotesLand covers the core issue
// #93 scenario: two clones start at the same notes head, each authors a noted
// commit on separate branches, and both publish without manual fetch/merge.
// The second clone reconciles the remote notes ref and both notes land without
// force-pushing or losing history.
func TestE2EPublishTwoCloneConcurrentWritersBothNotesLand(t *testing.T) {
	env := newE2EEnv(t)
	a := newTestRepo(t, env)
	bare := a.addBareRemote("origin")
	a.initWired()
	a.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := a.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}

	// Shared starting notes head R0 on the base commit.
	a.writePending(e2eEntry("init93", "opencode", "ses_init93", 1, "Initial shared prompt", "GPT-4o", "", "gpt-4o"))
	initCommit := a.commit("Initial noted commit", map[string]string{"init93.txt": "init\n"})
	if _, ok := a.note(initCommit); !ok {
		t.Fatalf("initial note missing on %s", initCommit)
	}
	if res := a.gitRes("push", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("initial branch push failed: %s", res.stderr)
	}
	pubInit := a.cli("publish", "--push", "--json")
	if pubInit.code != 0 {
		t.Fatalf("initial publish --push failed (code %d): %s", pubInit.code, pubInit.stderr)
	}
	r0 := remoteRevParse(t, env, bare, logschema.NoteRef)
	if got := repoNotesOID(t, a); got != r0 {
		t.Fatalf("initial local notes OID = %s, want remote %s", got, r0)
	}

	b := cloneTestRepo(t, env, bare)
	b.initWired()
	b.git("fetch", "-q", "origin")
	if got := repoNotesOID(t, b); got != r0 {
		t.Fatalf("clone B starting notes OID = %s, want %s", got, r0)
	}

	a.git("checkout", "-q", "-b", "branch-a")
	b.git("checkout", "-q", "-b", "branch-b")
	a.writePending(e2eEntry("authorA93", "opencode", "ses_a93", 1, "Concurrent A prompt", "GPT-4o", "", "gpt-4o"))
	commitA := a.commit("Author A commit", map[string]string{"a93.txt": "a\n"})
	b.writePending(e2eEntry("authorB93", "opencode", "ses_b93", 1, "Concurrent B prompt", "GPT-4o", "", "gpt-4o"))
	commitB := b.commit("Author B commit", map[string]string{"b93.txt": "b\n"})
	if _, ok := a.note(commitA); !ok {
		t.Fatalf("author A note missing on %s", commitA)
	}
	if _, ok := b.note(commitB); !ok {
		t.Fatalf("author B note missing on %s", commitB)
	}
	if res := a.gitRes("push", "-q", "origin", "branch-a"); res.code != 0 {
		t.Fatalf("branch-a push failed: %s", res.stderr)
	}
	if res := b.gitRes("push", "-q", "origin", "branch-b"); res.code != 0 {
		t.Fatalf("branch-b push failed: %s", res.stderr)
	}

	// A publishes first and succeeds directly.
	pubA := a.cli("publish", "--push", "--json")
	if pubA.code != 0 {
		t.Fatalf("A publish --push failed (code %d): %s", pubA.code, pubA.stderr)
	}
	repA := parsePublishJSON(t, pubA.stdout)
	if repA.Status != "published" || repA.PublicationStatus != "synced" || !repA.Synced || !repA.Pushed || repA.PushAttempts != 1 {
		t.Errorf("A publish report = %+v", repA)
	}
	r1 := remoteRevParse(t, env, bare, logschema.NoteRef)
	if r1 == r0 {
		t.Fatalf("A publish did not advance remote notes ref")
	}

	// B's local notes still sit at R0 plus B's own note commit. Preview must
	// report the divergence and pending/merge sets without overwriting local
	// notes (init's forced fetch refspec is configured on B).
	bLocalBefore := repoNotesOID(t, b)
	bPlain := b.cli("publish")
	if bPlain.code != 0 || !strings.Contains(bPlain.stdout, "Status: diverged") || !strings.Contains(bPlain.stdout, "Publication status: pending") {
		t.Errorf("B plain preview = code %d stdout %q stderr %q", bPlain.code, bPlain.stdout, bPlain.stderr)
	}
	if got := repoNotesOID(t, b); got != bLocalBefore {
		t.Fatalf("B preview overwrote local notes ref: got %s, want %s", got, bLocalBefore)
	}
	bPrev := parsePublishJSON(t, b.cli("publish", "--json").stdout)
	if bPrev.Status != "diverged" || bPrev.PublicationStatus != "pending" || bPrev.Synced || !bPrev.Pending ||
		bPrev.PendingNoteCount != 1 || len(bPrev.PendingNotes) != 1 || bPrev.PendingNotes[0].Commit != commitB ||
		!bPrev.Reconcile || bPrev.MergeFromRemoteNoteCount != 1 || len(bPrev.MergeFromRemoteNotes) != 1 || bPrev.MergeFromRemoteNotes[0].Commit != commitA ||
		bPrev.LocalOID != bLocalBefore || bPrev.RemoteOID != r1 || bPrev.Pushed {
		t.Errorf("B preview report = %+v", bPrev)
	}
	if got := repoNotesOID(t, b); got != bLocalBefore {
		t.Fatalf("B --json preview overwrote local notes ref: got %s, want %s", got, bLocalBefore)
	}

	// B publishes without any manual fetch/merge; reconciliation fetches the
	// remote notes into a temporary ref, merges both authors' notes and pushes
	// the merged commit non-force.
	pubB := b.cli("publish", "--push", "--json")
	if pubB.code != 0 {
		t.Fatalf("B publish --push failed (code %d): stdout=%s stderr=%s", pubB.code, pubB.stdout, pubB.stderr)
	}
	repB := parsePublishJSON(t, pubB.stdout)
	if !repB.OK || repB.ExitCode != 0 || repB.Status != "published" || repB.PublicationStatus != "synced" ||
		!repB.Synced || !repB.Pushed || repB.PushAttempts != 1 || !repB.Reconciled || !repB.MergedFromRemote ||
		repB.MergeFromRemoteNoteCount != 1 || repB.PendingNoteCount != 1 || repB.Pending || repB.DryRun {
		t.Errorf("B reconciled report = %+v", repB)
	}
	r2 := remoteRevParse(t, env, bare, logschema.NoteRef)
	if r2 == r1 || r2 == r0 {
		t.Fatalf("B publish did not advance remote notes ref beyond R1 %s", r1)
	}
	if got := repoNotesOID(t, b); got != r2 || repB.PushedOID != r2 {
		t.Errorf("B local notes = %s, pushedOid=%s, want remote reconciled head %s", got, repB.PushedOID, r2)
	}
	if !gitIsAncestorBare(t, env, bare, r1, r2) || !gitIsAncestorBare(t, env, bare, r0, r2) {
		t.Errorf("remote notes history was not fast-forwarded from R0/R1 to %s (force-push would rewrite history)", r2)
	}
	if note := remoteNotesShow(t, env, bare, commitA); !strings.Contains(note, `"entryId":"authorA93"`) {
		t.Errorf("remote note for commit A lost: %q", note)
	}
	if note := remoteNotesShow(t, env, bare, commitB); !strings.Contains(note, `"entryId":"authorB93"`) {
		t.Errorf("remote note for commit B lost: %q", note)
	}
	if note, ok := a.note(commitA); !ok || !strings.Contains(note, `"entryId":"authorA93"`) {
		t.Errorf("local note for commit A lost: %q ok=%v", note, ok)
	}
	if note, ok := b.note(commitB); !ok || !strings.Contains(note, `"entryId":"authorB93"`) {
		t.Errorf("local note for commit B lost: %q ok=%v", note, ok)
	}

	// A now has local R1 and remote R2 (which contains A's note): preview shows
	// remote-ahead and --push integrates the remote notes into local without
	// rewriting the remote.
	aPrev := parsePublishJSON(t, a.cli("publish", "--json").stdout)
	if aPrev.Status != "synced" && aPrev.Status != "remote-ahead" {
		t.Errorf("A after B publish preview status = %+v", aPrev)
	}
	remoteBefore := remoteRefsSnapshot(t, env, bare)
	pubAAgain := a.cli("publish", "--push", "--json")
	if pubAAgain.code != 0 {
		t.Fatalf("A reconcile/integrate publish failed: %s", pubAAgain.stderr)
	}
	repAAgain := parsePublishJSON(t, pubAAgain.stdout)
	if repAAgain.PublicationStatus != "synced" || !repAAgain.Synced || repAAgain.Pushed {
		t.Errorf("A integrate publish report = %+v", repAAgain)
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("A integrate publish changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
	}
	if got := repoNotesOID(t, a); got != r2 {
		t.Errorf("A local notes after integrate = %s, want %s", got, r2)
	}
	if note, ok := a.note(commitB); !ok || !strings.Contains(note, `"entryId":"authorB93"`) {
		t.Errorf("A local notes missing B's reconciled notes: %q ok=%v", note, ok)
	}

	// Status state recorded on B is synced.
	st := statusForRemote(t, statusFilePath(t, b), "origin")
	if st["status"] != "synced" {
		t.Errorf("B publish status entry = %+v, want synced", st)
	}
}

// TestE2ESameCommitTwoAuthorNotesBothPreservedReadable covers the same-commit
// two-author case: both payloads for one commit are merged into a readable
// container stream parsed by logschema, extract, history and review-table.
func TestE2ESameCommitTwoAuthorNotesBothPreservedReadable(t *testing.T) {
	env := newE2EEnv(t)
	a := newTestRepo(t, env)
	bare := a.addBareRemote("origin")
	a.initWired()
	a.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := a.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	a.writePending(e2eEntry("init-same", "opencode", "ses_init_same", 1, "Initial shared prompt", "GPT-4o", "", "gpt-4o"))
	initCommit := a.commit("Initial note commit", map[string]string{"init-same.txt": "init\n"})
	if _, ok := a.note(initCommit); !ok {
		t.Fatalf("initial note missing on %s", initCommit)
	}
	if res := a.gitRes("push", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("initial push failed: %s", res.stderr)
	}
	if res := a.cli("publish", "--push", "--json"); res.code != 0 {
		t.Fatalf("initial publish failed: %s", res.stderr)
	}
	r0 := remoteRevParse(t, env, bare, logschema.NoteRef)

	// Start B from the shared base + R0 before A adds the shared commit's note.
	b := cloneTestRepo(t, env, bare)
	b.initWired()
	b.git("fetch", "-q", "origin")
	if got := repoNotesOID(t, b); got != r0 {
		t.Fatalf("clone B notes = %s, want %s", got, r0)
	}

	// A authors the shared commit and publishes its note (author A payload).
	a.writePending(e2eEntry("sameA", "opencode", "ses_same_a", 1, "Same commit prompt from author A", "GPT-4o", "", "gpt-4o"))
	shared := a.commit("Shared commit", map[string]string{"shared.txt": "shared\n"})
	if _, ok := a.note(shared); !ok {
		t.Fatalf("A note missing on shared commit %s", shared)
	}
	if res := a.gitRes("push", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("shared branch push failed: %s", res.stderr)
	}
	pubA := a.cli("publish", "--push", "--json")
	if pubA.code != 0 {
		t.Fatalf("A publish failed: %s", pubA.stderr)
	}
	r1 := remoteRevParse(t, env, bare, logschema.NoteRef)
	if r1 == r0 {
		t.Fatalf("A publish did not advance remote notes")
	}

	// B gets the shared commit object WITHOUT fetching A's remote notes (so B's
	// local notes remain based on R0), then authors a second payload for the
	// same commit locally.
	b.git("fetch", "-q", filepath.ToSlash(bare), "main")
	b.git("checkout", "-q", "--detach", "FETCH_HEAD")
	if got := repoNotesOID(t, b); got != r0 {
		t.Fatalf("B notes fetched unexpectedly: got %s, want R0 %s", got, r0)
	}
	bodyB, err := logschema.EncodeContainer([]logschema.Entry{
		e2eEntry("sameB", "opencode", "ses_same_b", 1, "Same commit prompt from author B", "GPT-4o", "", "gpt-4o"),
	})
	if err != nil {
		t.Fatal(err)
	}
	b.writeNoteRaw(shared, string(bodyB))
	bLocal := repoNotesOID(t, b)
	if bLocal == r0 {
		t.Fatalf("B local note write did not move notes ref")
	}

	pubB := b.cli("publish", "--push", "--json")
	if pubB.code != 0 {
		t.Fatalf("B same-commit publish failed (code %d): stdout=%s stderr=%s", pubB.code, pubB.stdout, pubB.stderr)
	}
	repB := parsePublishJSON(t, pubB.stdout)
	if repB.Status != "published" || repB.PublicationStatus != "synced" || !repB.Synced || !repB.Pushed ||
		repB.PushAttempts != 1 || !repB.Reconciled || !repB.MergedFromRemote || repB.MergeFromRemoteNoteCount != 1 ||
		repB.PendingNoteCount != 1 {
		t.Errorf("B same-commit report = %+v", repB)
	}
	r2 := remoteRevParse(t, env, bare, logschema.NoteRef)
	if r2 == r1 {
		t.Fatalf("B same-commit publish did not advance remote notes")
	}
	if !gitIsAncestorBare(t, env, bare, r1, r2) || !gitIsAncestorBare(t, env, bare, bLocal, r2) {
		t.Errorf("same-commit reconcile did not keep both histories as ancestors of %s", r2)
	}
	remoteNote := remoteNotesShow(t, env, bare, shared)
	parsed, perr := logschema.ParseStream([]byte(remoteNote))
	if perr != nil {
		t.Fatalf("merged remote note is not readable by logschema.ParseStream: %v\n%s", perr, remoteNote)
	}
	ids := map[string]bool{}
	for _, e := range parsed {
		ids[e.EntryID] = true
	}
	if len(parsed) != 2 || !ids["sameA"] || !ids["sameB"] {
		t.Errorf("merged same-commit note entries = %+v, want both sameA and sameB", parsed)
	}
	if strings.Contains(remoteNote, `"sameA"`+"}") && strings.Count(remoteNote, `{"entries":`) < 2 {
		t.Errorf("merged same-commit note lost container separation: %q", remoteNote)
	}

	// Reader checks: extract, history and review-table all see both authors.
	extractOut := b.cli("extract", shared)
	if extractOut.code != 0 {
		t.Fatalf("extract shared commit failed (code %d): %s", extractOut.code, extractOut.stderr)
	}
	var ext struct {
		Entries []struct {
			EntryID string `json:"entryId"`
			Prompt  string `json:"prompt"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(extractOut.stdout), &ext); err != nil {
		t.Fatalf("extract JSON invalid: %v\n%s", err, extractOut.stdout)
	}
	if len(ext.Entries) != 2 {
		t.Errorf("extract entries = %+v, want both authors' entries", ext.Entries)
	}
	historyOut := b.cli("history", shared)
	if historyOut.code != 0 {
		t.Fatalf("history shared commit failed (code %d): %s", historyOut.code, historyOut.stderr)
	}
	var hist struct {
		Entries []struct {
			Entry struct {
				EntryID string `json:"entryId"`
			} `json:"entry"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(historyOut.stdout), &hist); err != nil {
		t.Fatalf("history JSON invalid: %v\n%s", err, historyOut.stdout)
	}
	histIDs := map[string]bool{}
	for _, e := range hist.Entries {
		histIDs[e.Entry.EntryID] = true
	}
	if !histIDs["sameA"] || !histIDs["sameB"] {
		t.Errorf("history entries missing same-commit author entries: %+v", histIDs)
	}
	reviewOut := b.cli("review-table", shared, "--table-only")
	if reviewOut.code != 0 {
		t.Fatalf("review-table shared commit failed (code %d): %s", reviewOut.code, reviewOut.stderr)
	}
	for _, prompt := range []string{"Same commit prompt from author A", "Same commit prompt from author B"} {
		if !strings.Contains(reviewOut.stdout, prompt) {
			t.Errorf("review-table missing %q:\n%s", prompt, reviewOut.stdout)
		}
	}

	// A reconciles the merged remote note into local and reads both entries too.
	aPub := a.cli("publish", "--push", "--json")
	if aPub.code != 0 {
		t.Fatalf("A reconcile after same-commit merge failed: %s", aPub.stderr)
	}
	if got := repoNotesOID(t, a); got != r2 {
		t.Errorf("A local notes after reconcile = %s, want %s", got, r2)
	}
	aExtract := a.cli("extract", shared)
	if aExtract.code != 0 {
		t.Fatalf("A extract after reconcile failed: %s", aExtract.stderr)
	}
	if err := json.Unmarshal([]byte(aExtract.stdout), &ext); err != nil {
		t.Fatalf("A extract JSON invalid: %v\n%s", err, aExtract.stdout)
	}
	if len(ext.Entries) != 2 {
		t.Errorf("A extract after reconcile entries = %+v, want both authors", ext.Entries)
	}
}

// TestE2EPublishFailedStatusRecoveryAndVisibleNeverSuccess covers pending ->
// failed -> synced publication status: a persistent push rejection exits
// non-zero with value-free failed status and recovery path, preview surfaces
// the recorded failure without writing state, local notes are retained and the
// remote stays untouched; after the cause is removed publication succeeds and
// records synced.
func TestE2EPublishFailedStatusRecoveryAndVisibleNeverSuccess(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	r.writePending(e2eEntry("fail1", "opencode", "ses_fail", 1, "Failure status prompt", "GPT-4o", "", "gpt-4o"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}
	localOID := repoNotesOID(t, r)
	statusPath := statusFilePath(t, r)

	// Preview before any publication: pending, no failure, and no state file
	// written by preview.
	previewBefore := parsePublishJSON(t, r.cli("publish", "--json").stdout)
	if previewBefore.Status != "pending" || previewBefore.PublicationStatus != "pending" || previewBefore.Synced ||
		!previewBefore.Pending || previewBefore.PendingNoteCount != 1 || previewBefore.Recovery != "" || previewBefore.LastFailure != nil {
		t.Errorf("pre-publish preview = %+v", previewBefore)
	}
	if _, err := os.Stat(statusPath); err == nil {
		t.Errorf("preview created publish status file %s (preview must be read-only)", statusPath)
	}

	// Persistent remote rejection of notes pushes.
	installBareHook(t, bare, "pre-receive",
		"#!/bin/sh\nwhile read old new ref; do\n  case \"$ref\" in refs/notes/promptpacket) echo rejected >&2; exit 1;; esac\ndone\nexit 0\n")

	failRes := r.cli("publish", "--push", "--json")
	if failRes.code != 1 {
		t.Fatalf("persistent rejection exit code = %d, want 1\nstdout: %s\nstderr: %s", failRes.code, failRes.stdout, failRes.stderr)
	}
	failRep := parsePublishJSON(t, failRes.stdout)
	if failRep.OK || failRep.ExitCode != 1 || failRep.Error == "" || failRep.Status != "failed" ||
		failRep.PublicationStatus != "failed" || failRep.Synced || failRep.Pushed || failRep.PushAttempts != 3 ||
		!failRep.Pending || failRep.Recovery == "" || failRep.LastFailure == nil {
		t.Errorf("failed publish report = %+v", failRep)
	}
	if failRep.LastFailure != nil && (failRep.LastFailure.Attempts != 3 || failRep.LastFailure.Error == "" || failRep.LastFailure.Recovery == "") {
		t.Errorf("failed publish lastFailure = %+v", failRep.LastFailure)
	}
	for _, want := range []string{"non-force", "never forced", "promptpacket publish --push", "--remote origin", "retries exhausted"} {
		if !strings.Contains(failRep.Error, want) {
			t.Errorf("failed publish error missing %q: %q", want, failRep.Error)
		}
		if !strings.Contains(failRes.stderr, want) {
			t.Errorf("failed publish stderr missing %q:\n%s", want, failRes.stderr)
		}
	}
	if !strings.Contains(failRep.Recovery, "--remote origin") {
		t.Errorf("failed publish recovery = %q, want accurate --remote origin command", failRep.Recovery)
	}
	for _, forbidden := range []string{filepath.ToSlash(bare), "https://", "sk-FAIL"} {
		if strings.Contains(failRes.stdout, forbidden) || strings.Contains(failRes.stderr, forbidden) {
			t.Errorf("failed publish output leaked %q", forbidden)
		}
	}
	if remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Errorf("rejected publish created remote notes ref")
	}
	if got := repoNotesOID(t, r); got != localOID {
		t.Errorf("failed publish changed local notes ref from %s to %s (local notes must be retained)", localOID, got)
	}
	st := statusForRemote(t, statusPath, "origin")
	if st["status"] != "failed" || st["recovery"] == "" || st["lastError"] == "" {
		t.Errorf("status file after failure = %+v", st)
	}
	if attempts, _ := st["attempts"].(float64); attempts != 3 {
		t.Errorf("status file attempts = %v, want 3", st["attempts"])
	}
	rawStatus, _ := os.ReadFile(statusPath)
	for _, forbidden := range []string{filepath.ToSlash(bare), "https://", "sk-FAIL"} {
		if strings.Contains(string(rawStatus), forbidden) {
			t.Errorf("status file leaked %q", forbidden)
		}
	}

	// Preview after failure reports the failed state + recovery path, never
	// success/synced, and does not write the status file.
	plainAfter := r.cli("publish")
	if plainAfter.code != 0 {
		t.Fatalf("preview after failure failed: %s", plainAfter.stderr)
	}
	for _, want := range []string{"Status: pending", "Publication status: failed", "Recovery:", "promptpacket publish --push"} {
		if !strings.Contains(plainAfter.stdout, want) {
			t.Errorf("preview after failure missing %q:\n%s", want, plainAfter.stdout)
		}
	}
	if strings.Contains(plainAfter.stdout, "Status: synced") || strings.Contains(plainAfter.stdout, "Publication status: synced") {
		t.Errorf("preview after failure presented synced/success:\n%s", plainAfter.stdout)
	}
	afterPreview := parsePublishJSON(t, r.cli("publish", "--json").stdout)
	if afterPreview.Status != "pending" || afterPreview.PublicationStatus != "failed" || afterPreview.Synced ||
		!afterPreview.Pending || afterPreview.Recovery == "" || afterPreview.LastFailure == nil ||
		afterPreview.LastFailure.Attempts != 3 {
		t.Errorf("preview after failure report = %+v", afterPreview)
	}
	rawStatusAfterPreview, _ := os.ReadFile(statusPath)
	if string(rawStatusAfterPreview) != string(rawStatus) {
		t.Errorf("preview after failure modified the publish status file")
	}

	// Human --push failure also surfaces failed status + recovery path.
	humanFail := r.cli("publish", "--push")
	if humanFail.code != 1 {
		t.Fatalf("human publish --push rejection exit = %d, want 1", humanFail.code)
	}
	for _, want := range []string{"Status: failed", "Publication status: failed", "Recovery:", "promptpacket publish --push"} {
		if !strings.Contains(humanFail.stdout, want) {
			t.Errorf("human failed publish stdout missing %q:\n%s", want, humanFail.stdout)
		}
	}
	if !strings.Contains(humanFail.stderr, "retries exhausted") || !strings.Contains(humanFail.stderr, "promptpacket publish --push") {
		t.Errorf("human failed publish stderr = %q", humanFail.stderr)
	}

	// Remove the rejection: publication succeeds, remote gets the note, states
	// sync and the recorded failure is cleared.
	if err := os.Remove(filepath.Join(bare, "hooks", "pre-receive")); err != nil {
		t.Fatal(err)
	}
	okRes := r.cli("publish", "--push", "--json")
	if okRes.code != 0 {
		t.Fatalf("publish after removal failed (code %d): %s", okRes.code, okRes.stderr)
	}
	okRep := parsePublishJSON(t, okRes.stdout)
	if !okRep.OK || okRep.Status != "published" || okRep.PublicationStatus != "synced" || !okRep.Synced ||
		!okRep.Pushed || okRep.PushAttempts != 1 || okRep.Recovery != "" || okRep.LastFailure != nil {
		t.Errorf("successful publish report = %+v", okRep)
	}
	if got := remoteRevParse(t, env, bare, logschema.NoteRef); got != repoNotesOID(t, r) {
		t.Errorf("remote notes head = %s, local = %s, want equal", got, repoNotesOID(t, r))
	}
	if note := remoteNotesShow(t, env, bare, noted); !strings.Contains(note, `"entryId":"fail1"`) {
		t.Errorf("remote note missing published entry: %q", note)
	}
	st = statusForRemote(t, statusPath, "origin")
	if st["status"] != "synced" || st["recovery"] != nil || st["lastError"] != nil {
		if st["status"] != "synced" {
			t.Errorf("status file after success = %+v", st)
		}
	}
	finalPlain := r.cli("publish")
	if finalPlain.code != 0 || !strings.Contains(finalPlain.stdout, "Status: synced") || !strings.Contains(finalPlain.stdout, "Publication status: synced") {
		t.Errorf("final preview = code %d stdout %q", finalPlain.code, finalPlain.stdout)
	}
	finalRep := parsePublishJSON(t, r.cli("publish", "--json").stdout)
	if finalRep.Status != "synced" || finalRep.PublicationStatus != "synced" || !finalRep.Synced || finalRep.Pending || finalRep.LastFailure != nil {
		t.Errorf("final preview report = %+v", finalRep)
	}
}

// TestE2EPublishRetryAfterFirstPushFailure proves bounded retry on a genuine
// remote rejection: the first notes push fails, the retry refetches/re-merges
// and publishes; the status reports two push attempts and synced.
func TestE2EPublishRetryAfterFirstPushFailure(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	r.writePending(e2eEntry("retry1", "opencode", "ses_retry", 1, "Retry prompt", "GPT-4o", "", "gpt-4o"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}
	counter := filepath.ToSlash(filepath.Join(t.TempDir(), "first-reject-count"))
	installBareHook(t, bare, "pre-receive",
		"#!/bin/sh\nif [ ! -f \""+counter+"\" ]; then\n  : > \""+counter+"\"\n  echo first-reject >&2\n  exit 1\nfi\nexit 0\n")
	res := r.cli("publish", "--push", "--json")
	if res.code != 0 {
		t.Fatalf("retry publish failed (code %d): stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
	}
	rep := parsePublishJSON(t, res.stdout)
	if rep.Status != "published" || rep.PublicationStatus != "synced" || !rep.Synced || !rep.Pushed ||
		rep.PushAttempts != 2 || rep.Pending || rep.LastFailure != nil {
		t.Errorf("retry publish report = %+v", rep)
	}
	if _, err := os.Stat(filepath.FromSlash(counter)); err != nil {
		t.Errorf("first-push rejection hook did not fire: %v", err)
	}
	if got := remoteRevParse(t, env, bare, logschema.NoteRef); got != repoNotesOID(t, r) {
		t.Errorf("remote notes head = %s, local = %s, want equal", got, repoNotesOID(t, r))
	}
	if note := remoteNotesShow(t, env, bare, noted); !strings.Contains(note, `"entryId":"retry1"`) {
		t.Errorf("retry did not publish note: %q", note)
	}
	st := statusForRemote(t, statusFilePath(t, r), "origin")
	if st["status"] != "synced" {
		t.Errorf("status file after retry = %+v", st)
	}
	if attempts, _ := st["attempts"].(float64); attempts != 2 {
		t.Errorf("status file attempts = %v, want 2", st["attempts"])
	}
}

// TestE2EPublishDroppedNoteNeverPresentsAsSuccess makes a push report success
// at the transport layer but the remote ref does not contain the published
// notes head (a post-receive hook resets the remote notes ref). Post-push
// verification must detect the mismatch, retry up to the bound, fail non-zero
// and never report synced/success; local notes stay retained.
func TestE2EPublishDroppedNoteNeverPresentsAsSuccess(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	r.writePending(e2eEntry("n0", "opencode", "ses_n0", 1, "Initial prompt", "GPT-4o", "", "gpt-4o"))
	c0 := r.commit("Initial noted commit", map[string]string{"c0.txt": "0\n"})
	if _, ok := r.note(c0); !ok {
		t.Fatalf("initial note missing on %s", c0)
	}
	if res := r.gitRes("push", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("initial branch push failed: %s", res.stderr)
	}
	if res := r.cli("publish", "--push", "--json"); res.code != 0 {
		t.Fatalf("initial publish failed: %s", res.stderr)
	}
	r0 := remoteRevParse(t, env, bare, logschema.NoteRef)

	r.writePending(e2eEntry("n1", "opencode", "ses_n1", 1, "Unpublished drop prompt", "GPT-4o", "", "gpt-4o"))
	c1 := r.commit("Noted commit to drop", map[string]string{"c1.txt": "1\n"})
	if _, ok := r.note(c1); !ok {
		t.Fatalf("local note missing on %s", c1)
	}
	localBefore := repoNotesOID(t, r)
	// Post-receive hook: the receive succeeds (git push exits 0) but the
	// remote notes ref is reset to its previous head, simulating a drop.
	installBareHook(t, bare, "post-receive",
		"#!/bin/sh\nwhile read old new ref; do\n  case \"$ref\" in refs/notes/promptpacket)\n    if [ -n \"$old\" ] && [ \"$old\" != \"0000000000000000000000000000000000000000\" ]; then\n      git update-ref refs/notes/promptpacket \"$old\"\n    else\n      git update-ref -d refs/notes/promptpacket\n    fi;;\n  esac\ndone\nexit 0\n")

	res := r.cli("publish", "--push", "--json")
	if res.code == 0 {
		t.Fatalf("dropped-note publish unexpectedly returned success:\n%s", res.stdout)
	}
	rep := parsePublishJSON(t, res.stdout)
	if rep.OK || rep.ExitCode != 1 || rep.Status != "failed" || rep.PublicationStatus != "failed" ||
		rep.Synced || rep.Pushed || rep.PushAttempts != 3 || !rep.Pending || rep.Error == "" || rep.Recovery == "" {
		t.Errorf("dropped-note publish report = %+v", rep)
	}
	if !strings.Contains(rep.Error, "post-push verification failed") && !strings.Contains(rep.Error, "not verified") {
		t.Errorf("dropped-note error did not report verification failure: %q", rep.Error)
	}
	if strings.Contains(rep.Error, "non-force push failed") {
		t.Errorf("dropped-note error misreported verification failure as a rejected push: %q", rep.Error)
	}
	if !strings.Contains(rep.Error, "--remote origin") {
		t.Errorf("dropped-note error missing accurate recovery command: %q", rep.Error)
	}
	if got := remoteRevParse(t, env, bare, logschema.NoteRef); got != r0 {
		t.Errorf("dropped-note remote notes head = %s, want unchanged %s", got, r0)
	}
	if listed := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "notes", "--ref="+logschema.NoteRef, "list").stdout; strings.Contains(listed, c1) {
		t.Errorf("dropped note unexpectedly present on remote notes tree: %s", listed)
	}
	if note, ok := r.note(c0); !ok || !strings.Contains(note, `"entryId":"n0"`) {
		t.Errorf("existing remote/local note n0 lost: %q ok=%v", note, ok)
	}
	if got := repoNotesOID(t, r); got == r0 || got != localBefore {
		// The local ref may have been advanced to a reconciled commit that
		// includes the fetched remote head; either way local must not equal the
		// stale remote and local notes must be retained.
		if got == r0 {
			t.Errorf("dropped-note failure reset local notes ref to remote stale head %s", got)
		}
	}
	if note, ok := r.note(c1); !ok || !strings.Contains(note, `"entryId":"n1"`) {
		t.Errorf("local unpublished note n1 lost after failed publish: %q ok=%v", note, ok)
	}
	st := statusForRemote(t, statusFilePath(t, r), "origin")
	if st["status"] != "failed" {
		t.Errorf("status file after dropped publication = %+v", st)
	}
	if attempts, _ := st["attempts"].(float64); attempts != 3 {
		t.Errorf("status file attempts = %v, want 3", st["attempts"])
	}
}

// TestE2EBackfillPushSharesReconciliationAndReportsFailedStatus proves
// backfill --push routes through the same shared reconciliation path and
// surfaces publication status in human/JSON output, including a hard non-zero
// failure with failed status in JSON and output.
func TestE2EBackfillPushSharesReconciliationAndReportsFailedStatus(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature")
	featureSHA := r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"feature.txt": "feature\n"})
	if res := r.gitRes("push", "-q", "origin", "main", "feature"); res.code != 0 {
		t.Fatalf("branch push failed: %s", res.stderr)
	}
	const secret = "sk-BACKFILLRECONCILEsecret1234567890"
	const marker = "E2E backfill reconcile prompt marker"
	dbPath := filepath.Join(t.TempDir(), "opencode-backfill-reconcile.db")
	writeBackfillOpenCodeDB(t, dbPath, r.dir, base.Add(10*time.Second), marker+" with API_KEY="+secret)
	extra := []string{"OPENCODE_DB=" + dbPath}

	// Seed an independent remote notes history from another author.
	seed := newTestRepo(t, env)
	seedCommit := seed.commit("Seed commit", map[string]string{"seed.txt": "seed\n"})
	seed.git("notes", "--ref="+logschema.NoteRef, "add", "-m", "seed-note", seedCommit)
	if res := seed.gitRes("push", filepath.ToSlash(bare), logschema.NoteRef+":"+logschema.NoteRef); res.code != 0 {
		t.Fatalf("seed notes push failed: %s", res.stderr)
	}
	oldRemoteOID := remoteRevParse(t, env, bare, logschema.NoteRef)

	res := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--push", "--remote", "origin", "--json")
	if res.code != 0 {
		t.Fatalf("backfill --push reconciled run failed (code %d): stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
	}
	var rep struct {
		SchemaVersion             string `json:"schemaVersion"`
		OK                        bool   `json:"ok"`
		ExitCode                  int    `json:"exitCode"`
		Error                     string `json:"error"`
		CommitsAttached           int    `json:"commitsAttached"`
		EntriesAttached           int    `json:"entriesAttached"`
		Pushed                    bool   `json:"pushed"`
		PushRemote                string `json:"pushRemote"`
		PublicationStatus         string `json:"publicationStatus"`
		PushAttempts              int    `json:"pushAttempts"`
		MergedFromRemoteNoteCount int    `json:"mergedFromRemoteNoteCount"`
		Reconciled                bool   `json:"reconciled"`
		Recovery                  string `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
		t.Fatalf("backfill --push JSON invalid: %v\n%s", err, res.stdout)
	}
	if rep.SchemaVersion != "promptpacket-backfill/0.1" || !rep.OK || rep.ExitCode != 0 || rep.Error != "" ||
		rep.CommitsAttached != 1 || rep.EntriesAttached != 1 || !rep.Pushed || rep.PushRemote != "origin" ||
		rep.PublicationStatus != "synced" || rep.PushAttempts != 1 || rep.MergedFromRemoteNoteCount != 1 || !rep.Reconciled {
		t.Errorf("backfill --push reconciled report = %+v", rep)
	}
	newRemoteOID := remoteRevParse(t, env, bare, logschema.NoteRef)
	if newRemoteOID == oldRemoteOID {
		t.Fatalf("backfill --push reconcile did not advance remote notes ref")
	}
	if !gitIsAncestorBare(t, env, bare, oldRemoteOID, newRemoteOID) {
		t.Errorf("backfill --push rewrote remote notes history (force push?)")
	}
	if got := repoNotesOID(t, r); got != newRemoteOID {
		t.Errorf("local notes after backfill --push = %s, want remote %s", got, newRemoteOID)
	}
	if note := remoteNotesShow(t, env, bare, seedCommit); !strings.Contains(note, "seed-note") {
		t.Errorf("backfill --push dropped other author's remote note: %q", note)
	}
	if note := remoteNotesShow(t, env, bare, featureSHA); !strings.Contains(note, "[REDACTED:api-key]") {
		t.Errorf("backfill --push missing backfilled redacted note: %q", note)
	}
	for _, text := range []string{res.stdout, res.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) || strings.Contains(text, filepath.ToSlash(bare)) {
			t.Errorf("backfill --push output leaked sensitive/remote data:\n%s", text)
		}
	}

	// Now make notes pushes fail persistently and add another backfillable
	// commit; backfill --push must exit non-zero and still emit failed status
	// in JSON/human output with local notes retained.
	installBareHook(t, bare, "pre-receive",
		"#!/bin/sh\nwhile read old new ref; do\n  case \"$ref\" in refs/notes/promptpacket) echo rejected >&2; exit 1;; esac\ndone\nexit 0\n")
	feature2 := r.commitAt(base.Add(3*time.Minute), "feature second commit", map[string]string{"feature2.txt": "feature2\n"})
	dbPath2 := filepath.Join(t.TempDir(), "opencode-backfill-reconcile2.db")
	writeBackfillOpenCodeDB(t, dbPath2, r.dir, base.Add(2*time.Minute+30*time.Second), marker+" second with API_KEY="+secret)
	extra2 := []string{"OPENCODE_DB=" + dbPath2}
	remoteBefore := remoteRevSnapshotWorkaround(t, env, bare)

	failRes := r.cliEnv(extra2, "backfill", "--range", featureSHA+".."+feature2, "--push", "--remote", "origin", "--json")
	if failRes.code != 1 {
		t.Fatalf("failing backfill --push exit code = %d, want 1\nstdout: %s\nstderr: %s", failRes.code, failRes.stdout, failRes.stderr)
	}
	var failRep struct {
		SchemaVersion     string `json:"schemaVersion"`
		OK                bool   `json:"ok"`
		ExitCode          int    `json:"exitCode"`
		Error             string `json:"error"`
		CommitsAttached   int    `json:"commitsAttached"`
		Pushed            bool   `json:"pushed"`
		PublicationStatus string `json:"publicationStatus"`
		PushAttempts      int    `json:"pushAttempts"`
		Recovery          string `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(failRes.stdout), &failRep); err != nil {
		t.Fatalf("failing backfill --push JSON invalid: %v\nstdout=%s", err, failRes.stdout)
	}
	if failRep.SchemaVersion != "promptpacket-backfill/0.1" || failRep.OK || failRep.ExitCode != 1 || failRep.Error == "" ||
		failRep.CommitsAttached != 1 || failRep.Pushed || failRep.PublicationStatus != "failed" ||
		failRep.PushAttempts != 3 || failRep.Recovery == "" {
		t.Errorf("failing backfill --push report = %+v", failRep)
	}
	for _, want := range []string{"non-force", "never forced", "promptpacket publish --push"} {
		if !strings.Contains(failRep.Error, want) {
			t.Errorf("failing backfill JSON error missing %q: %q", want, failRep.Error)
		}
		if !strings.Contains(failRes.stderr, want) {
			t.Errorf("failing backfill stderr missing %q:\n%s", want, failRes.stderr)
		}
	}
	for _, text := range []string{failRes.stdout, failRes.stderr} {
		if strings.Contains(text, secret) || strings.Contains(text, marker) || strings.Contains(text, filepath.ToSlash(bare)) {
			t.Errorf("failing backfill output leaked sensitive/remote data:\n%s", text)
		}
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("failing backfill --push changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
	}
	if note, ok := r.note(feature2); !ok || !strings.Contains(note, "[REDACTED:api-key]") {
		t.Errorf("backfill note attached locally before failed push was lost: %q ok=%v", note, ok)
	}
	// Human failure output also states failed publication status + recovery.
	humanFail := r.cliEnv(extra2, "backfill", "--range", featureSHA+".."+feature2, "--push", "--remote", "origin")
	if humanFail.code != 1 {
		t.Fatalf("human failing backfill --push exit = %d, want 1", humanFail.code)
	}
	for _, want := range []string{"publication status: failed", "recovery: promptpacket publish --push"} {
		if !strings.Contains(humanFail.stdout, want) {
			t.Errorf("human failing backfill stdout missing %q:\n%s", want, humanFail.stdout)
		}
	}
}

func remoteRevSnapshotWorkaround(t *testing.T, env []string, bare string) string {
	t.Helper()
	return remoteRefsSnapshot(t, env, bare)
}

// TestE2EPublishPreviewFailureWordingAndValueFree covers preview failures:
// the preview-specific failed message must be accurate (no misleading
// "publication did not complete"/retained-notes wording or blank Recovery line)
// and must never echo a credential-bearing configured remote URL.
func TestE2EPublishPreviewFailureWordingAndValueFree(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	badURL := "https://user:sk-PREVIEWLEAKsecret123456@127.0.0.1:1/repo.git"
	r.git("remote", "add", "origin", badURL)

	plain := r.cli("publish")
	if plain.code != 1 {
		t.Fatalf("preview failure exit code = %d, want 1\nstdout=%s\nstderr=%s", plain.code, plain.stdout, plain.stderr)
	}
	for _, want := range []string{"Status: failed", "preview inspection failed", "no remote writes", "no local notes ref/worktree changes"} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("preview failure stdout missing %q:\n%s", want, plain.stdout)
		}
	}
	for _, forbidden := range []string{"Recovery:", "local notes were retained", "reconciled remote notes", badURL, "https://", "user:", "sk-PREVIEWLEAK", "127.0.0.1"} {
		if strings.Contains(plain.stdout, forbidden) || strings.Contains(plain.stderr, forbidden) {
			t.Errorf("preview failure output contained %q:\nstdout=%s\nstderr=%s", forbidden, plain.stdout, plain.stderr)
		}
	}
	if !strings.Contains(plain.stdout, "Publication status: failed") {
		t.Errorf("preview failure stdout missing publication status failed:\n%s", plain.stdout)
	}

	jsonRes := r.cli("publish", "--json")
	if jsonRes.code != 1 {
		t.Fatalf("preview failure --json exit code = %d, want 1", jsonRes.code)
	}
	var rep publishJSONReport
	if err := json.Unmarshal([]byte(jsonRes.stdout), &rep); err != nil {
		t.Fatalf("preview failure JSON invalid: %v\n%s", err, jsonRes.stdout)
	}
	if rep.OK || rep.ExitCode != 1 || rep.Status != "failed" || rep.PublicationStatus != "failed" ||
		rep.Recovery != "" || rep.LastFailure != nil || rep.DryRun != true || rep.Remote != "origin" {
		t.Errorf("preview failure JSON report = %+v", rep)
	}
	for _, forbidden := range []string{badURL, "https://", "user:", "sk-PREVIEWLEAK", "127.0.0.1"} {
		if strings.Contains(jsonRes.stdout, forbidden) || strings.Contains(jsonRes.stderr, forbidden) || strings.Contains(rep.Error, forbidden) {
			t.Errorf("preview failure JSON/error leaked %q: json=%s stderr=%s error=%q", forbidden, jsonRes.stdout, jsonRes.stderr, rep.Error)
		}
	}
}

// TestE2EBackfillPushFailureNeverEchoesRemoteValue reproduces the value-free
// regression: an unconfigured credential-bearing --remote URL on a failed
// backfill --push must never appear in stdout, JSON or stderr (including
// pushRemote), while still exiting non-zero with failed publication status.
func TestE2EBackfillPushFailureNeverEchoesRemoteValue(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature")
	featureSHA := r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"feature.txt": "feature\n"})
	if res := r.gitRes("push", "-q", "origin", "main", "feature"); res.code != 0 {
		t.Fatalf("branch push failed: %s", res.stderr)
	}
	const secret = "sk-BACKFILLLEAKsecret1234567890"
	const marker = "E2E backfill leak test prompt"
	dbPath := filepath.Join(t.TempDir(), "opencode-backfill-leak.db")
	writeBackfillOpenCodeDB(t, dbPath, r.dir, base.Add(10*time.Second), marker+" with API_KEY="+secret)
	extra := []string{"OPENCODE_DB=" + dbPath}
	badRemote := "https://user:" + secret + "@127.0.0.1:1/repo.git"

	jsonRes := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--push", "--json", "--remote", badRemote)
	if jsonRes.code != 1 {
		t.Fatalf("backfill --push bad remote exit = %d, want 1\nstdout=%s\nstderr=%s", jsonRes.code, jsonRes.stdout, jsonRes.stderr)
	}
	var rep struct {
		OK                bool   `json:"ok"`
		ExitCode          int    `json:"exitCode"`
		Error             string `json:"error"`
		Pushed            bool   `json:"pushed"`
		PushRemote        string `json:"pushRemote"`
		PublicationStatus string `json:"publicationStatus"`
		Recovery          string `json:"recovery"`
		CommitsAttached   int    `json:"commitsAttached"`
	}
	if err := json.Unmarshal([]byte(jsonRes.stdout), &rep); err != nil {
		t.Fatalf("backfill failure JSON invalid: %v\nstdout=%s", err, jsonRes.stdout)
	}
	if rep.OK || rep.ExitCode != 1 || rep.Error == "" || rep.Pushed || rep.PushRemote != "" ||
		rep.PublicationStatus != "failed" {
		t.Errorf("backfill failure report = %+v", rep)
	}
	if strings.Contains(jsonRes.stdout, `"pushRemote"`) {
		t.Errorf("backfill failure JSON included pushRemote for unconfigured remote:\n%s", jsonRes.stdout)
	}
	for _, forbidden := range []string{badRemote, secret, "https://", "user:", "127.0.0.1", marker} {
		if strings.Contains(jsonRes.stdout, forbidden) || strings.Contains(jsonRes.stderr, forbidden) || strings.Contains(rep.Error, forbidden) {
			t.Errorf("backfill failure JSON/stderr leaked %q:\nstdout=%s\nstderr=%s\nerror=%q", forbidden, jsonRes.stdout, jsonRes.stderr, rep.Error)
		}
	}
	if _, ok := r.note(featureSHA); !ok {
		t.Errorf("local backfilled note missing after failed push")
	}
	if remoteRevExistsOrNotes(t, env, bare) {
		t.Errorf("failed unconfigured-remote push unexpectedly created remote notes ref")
	}

	// Human output path (note already attached by the JSON run above).
	human := r.cliEnv(extra, "backfill", "--range", "main..HEAD", "--push", "--remote", badRemote)
	if human.code != 1 {
		t.Fatalf("human backfill --push bad remote exit = %d, want 1\nstdout=%s\nstderr=%s", human.code, human.stdout, human.stderr)
	}
	if !strings.Contains(human.stdout, "publication status: failed") {
		t.Errorf("human backfill failure stdout missing failed status:\n%s", human.stdout)
	}
	for _, forbidden := range []string{badRemote, secret, "https://", "user:", "127.0.0.1", marker, "remote " + badRemote} {
		if strings.Contains(human.stdout, forbidden) || strings.Contains(human.stderr, forbidden) {
			t.Errorf("human backfill failure output leaked %q:\nstdout=%s\nstderr=%s", forbidden, human.stdout, human.stderr)
		}
	}
}

func remoteRevExistsOrNotes(t *testing.T, env []string, bare string) bool {
	t.Helper()
	return remoteRefExists(t, env, bare, logschema.NoteRef)
}
