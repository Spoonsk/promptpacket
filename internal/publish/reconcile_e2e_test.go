package publish

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

func pubTestGit(t *testing.T, dir string, stdin []byte, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func pubTestGitResult(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		return strings.TrimSpace(string(out)), 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return strings.TrimSpace(string(out)), ee.ExitCode()
	}
	t.Fatalf("git %s failed to run: %v", strings.Join(args, " "), err)
	return "", -1
}

func pubTestEntry(entryID, session, prompt string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       entryID,
		Conversation:  logschema.Conversation{Source: "opencode", ID: session},
		Sequence:      1,
		Timestamp:     "2027-01-01T00:00:00.000Z",
		Prompt:        prompt,
		Model:         logschema.Model{Name: "GPT-4o", RawID: "gpt-4o"},
	}
}

func pubTestRepo(t *testing.T, dir string) gitutil.Repo {
	t.Helper()
	return gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}
}

func pubTestCommit(t *testing.T, dir, file, content, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	pubTestGit(t, dir, nil, "add", file)
	pubTestGit(t, dir, nil, "commit", "-q", "-m", msg)
	return pubTestGit(t, dir, nil, "rev-parse", "HEAD")
}

func pubTestAddNote(t *testing.T, dir, commit string, entry logschema.Entry) {
	t.Helper()
	body, err := logschema.EncodeContainer([]logschema.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	pubTestGit(t, dir, body, "notes", "--ref="+logschema.NoteRef, "add", "-f", "-F", "-", commit)
}

func pubTestParseNote(t *testing.T, body string) []logschema.Entry {
	t.Helper()
	entries, err := logschema.ParseStream([]byte(body))
	if err != nil {
		t.Fatalf("note body is not a readable container stream: %v\n%s", err, body)
	}
	return entries
}

func pubTestEntryIDs(entries []logschema.Entry) map[string]bool {
	out := map[string]bool{}
	for _, e := range entries {
		out[e.EntryID] = true
	}
	return out
}

func TestMergeNoteBodiesPreservesBothAuthorsDeterministically(t *testing.T) {
	aBody, err := logschema.EncodeContainer([]logschema.Entry{pubTestEntry("a1", "ses_a", "Author A prompt")})
	if err != nil {
		t.Fatal(err)
	}
	bBody, err := logschema.EncodeContainer([]logschema.Entry{pubTestEntry("b1", "ses_b", "Author B prompt")})
	if err != nil {
		t.Fatal(err)
	}
	ab := mergeNoteBodies(aBody, bBody)
	ba := mergeNoteBodies(bBody, aBody)
	if !bytes.Equal(ab, ba) {
		t.Fatalf("mergeNoteBodies is not order-independent:\nab=%q\nba=%q", ab, ba)
	}
	entries := pubTestParseNote(t, string(ab))
	ids := pubTestEntryIDs(entries)
	if len(entries) != 2 || !ids["a1"] || !ids["b1"] {
		t.Errorf("merged same-commit note entries = %+v, want both a1 and b1 preserved", entries)
	}
	// Identical containers are deduplicated; concatenation-style inputs keep
	// every distinct container.
	existing := append(append([]byte{}, aBody...), append([]byte("\n"), bBody...)...)
	mergedConcat := mergeNoteBodies(existing, bBody)
	entriesConcat := pubTestParseNote(t, string(mergedConcat))
	idsConcat := pubTestEntryIDs(entriesConcat)
	if len(entriesConcat) != 2 || !idsConcat["a1"] || !idsConcat["b1"] {
		t.Errorf("concat merge entries = %+v, want both a1 and b1 preserved", entriesConcat)
	}
	if got := mergeNoteBodies(aBody, aBody); !bytes.Equal(got, aBody) {
		t.Errorf("identical note body changed by merge")
	}
	// Non-container notes fall back to deterministic concatenation preserving
	// both bodies verbatim.
	rawA := []byte("plain author A note\n")
	rawB := []byte("plain author B note\n")
	rawMerged := mergeNoteBodies(rawA, rawB)
	if !bytes.Contains(rawMerged, []byte("plain author A note")) || !bytes.Contains(rawMerged, []byte("plain author B note")) {
		t.Errorf("raw merge dropped a note body: %q", rawMerged)
	}
	if !bytes.Equal(rawMerged, mergeNoteBodies(rawB, rawA)) {
		t.Errorf("raw merge is not deterministic")
	}
}

func TestNotesPushArgsNeverForce(t *testing.T) {
	args := notesPushArgs("origin")
	if len(args) != 4 || args[0] != "push" || args[1] != "--no-verify" || args[2] != "origin" || args[3] != logschema.NoteRef+":"+logschema.NoteRef {
		t.Fatalf("notesPushArgs = %v", args)
	}
	for _, a := range args {
		lower := strings.ToLower(a)
		if strings.Contains(lower, "--force") || strings.Contains(lower, "force-with-lease") ||
			strings.Contains(lower, "--delete") || strings.HasPrefix(a, "+") {
			t.Errorf("notes push argument %q could force/delete the notes ref", a)
		}
	}
	if !strings.HasSuffix(args[3], ":"+logschema.NoteRef) || strings.HasPrefix(args[3], "+") {
		t.Errorf("notes push refspec %q is not a non-force push to the same notes ref", args[3])
	}
}

// TestPublishRetryAfterCollisionReconcilesWithoutLoss is a real-git E2E test:
// after publication has fetched the remote notes head, another author's notes
// commit advances the remote ref before the push attempt; the first push is
// genuinely rejected (non-fast-forward) and the bounded retry refetches,
// re-merges both authors' notes and publishes without manual surgery or loss.
func TestPublishRetryAfterCollisionReconcilesWithoutLoss(t *testing.T) {
	base := t.TempDir()
	bare := filepath.Join(base, "remote.git")
	pubTestGit(t, base, nil, "init", "-q", "--bare", "-b", "main", bare)

	repoA := filepath.Join(base, "a")
	pubTestGit(t, base, nil, "init", "-q", "-b", "main", repoA)
	pubTestGit(t, repoA, nil, "config", "user.name", "Author A")
	pubTestGit(t, repoA, nil, "config", "user.email", "a@example.com")
	pubTestGit(t, repoA, nil, "remote", "add", "origin", filepath.ToSlash(bare))
	baseCommit := pubTestCommit(t, repoA, "base.txt", "base\n", "Base")
	pubTestGit(t, repoA, nil, "push", "-q", "origin", "main")

	// Initial shared notes head R0.
	pubTestAddNote(t, repoA, baseCommit, pubTestEntry("base1", "ses_base", "Base prompt"))
	pubTestGit(t, repoA, nil, "push", "-q", "origin", logschema.NoteRef+":"+logschema.NoteRef)
	r0 := pubTestGit(t, repoA, nil, "--git-dir", bare, "rev-parse", "--verify", logschema.NoteRef)

	// Clone B with init-like forced notes fetch refspec and start at R0.
	repoB := filepath.Join(base, "b")
	pubTestGit(t, base, nil, "clone", "-q", filepath.ToSlash(bare), repoB)
	pubTestGit(t, repoB, nil, "config", "user.name", "Author B")
	pubTestGit(t, repoB, nil, "config", "user.email", "b@example.com")
	pubTestGit(t, repoB, nil, "config", "--add", "remote.origin.fetch", "+"+logschema.NoteRef+":"+logschema.NoteRef)
	pubTestGit(t, repoB, nil, "fetch", "-q", "origin")
	if got := pubTestGit(t, repoB, nil, "rev-parse", "--verify", logschema.NoteRef); got != r0 {
		t.Fatalf("clone B notes head = %s, want %s", got, r0)
	}

	// Author A creates a branch commit and its local note (not pushed yet).
	pubTestGit(t, repoA, nil, "checkout", "-q", "-b", "branch-a")
	commitA := pubTestCommit(t, repoA, "a.txt", "a\n", "Branch A commit")
	pubTestAddNote(t, repoA, commitA, pubTestEntry("authorA-1", "ses_a", "Author A prompt"))
	pubTestGit(t, repoA, nil, "push", "-q", "origin", "branch-a")
	r1LocalA := pubTestGit(t, repoA, nil, "rev-parse", logschema.NoteRef)

	// Author B creates a different branch commit and its local note (parent R0).
	pubTestGit(t, repoB, nil, "checkout", "-q", "-b", "branch-b", "origin/main")
	commitB := pubTestCommit(t, repoB, "b.txt", "b\n", "Branch B commit")
	pubTestAddNote(t, repoB, commitB, pubTestEntry("authorB-1", "ses_b", "Author B prompt"))
	pubTestGit(t, repoB, nil, "push", "-q", "origin", "branch-b")
	localB := pubTestGit(t, repoB, nil, "rev-parse", logschema.NoteRef)

	callbacks := 0
	repo := pubTestRepo(t, repoB)
	res, err := Run(context.Background(), Options{
		Repo:   repo,
		Remote: "origin",
		Push:   true,
		beforePush: func(attempt int) error {
			callbacks++
			if attempt == 1 {
				// Another author advances the remote notes ref after publish
				// fetched R0 and before the first push attempt, making the
				// non-force push genuinely non-fast-forward/rejected.
				pubTestGit(t, repoA, nil, "push", "-q", "origin", logschema.NoteRef+":"+logschema.NoteRef)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("publish with collision retry failed: %v (result %+v)", err, res)
	}
	if callbacks != 2 || res.PushAttempts != 2 {
		t.Errorf("push attempts: callbacks=%d result=%d, want 2 (retry after genuine collision)", callbacks, res.PushAttempts)
	}
	if res.Status != "published" || res.PublicationStatus != "synced" || !res.Synced || !res.Pushed || !res.Reconciled ||
		!res.MergedFromRemote || res.MergeFromRemoteNoteCount != 1 || res.PendingNoteCount != 1 {
		t.Errorf("collision retry result = %+v", res)
	}
	r1 := pubTestGit(t, repoA, nil, "--git-dir", bare, "rev-parse", "--verify", logschema.NoteRef)
	if r1 == r0 || r1 == r1LocalA {
		t.Errorf("remote notes head after reconcile = %s, expected merged commit beyond R1 %s", r1, r1LocalA)
	}
	finalLocal := pubTestGit(t, repoB, nil, "rev-parse", "--verify", logschema.NoteRef)
	if finalLocal != r1 {
		t.Errorf("local notes ref = %s, want remote reconciled head %s", finalLocal, r1)
	}
	if res.PushedOID != r1 {
		t.Errorf("pushedOid = %q, want %s", res.PushedOID, r1)
	}
	// Non-force: the remote's pre-existing heads R0 and the colliding R1 both
	// remain ancestors of the final remote head (remote history never rewritten);
	// B's local unpublished head is also an ancestor of the merged head.
	for _, ancestor := range []string{r0, r1LocalA, localB} {
		pubTestGit(t, repoA, nil, "--git-dir", bare, "merge-base", "--is-ancestor", ancestor, r1)
	}
	noteA, _ := pubTestGitResult(t, repoA, "--git-dir", bare, "notes", "--ref="+logschema.NoteRef, "show", commitA)
	noteB, _ := pubTestGitResult(t, repoA, "--git-dir", bare, "notes", "--ref="+logschema.NoteRef, "show", commitB)
	entriesA := pubTestParseNote(t, noteA)
	entriesB := pubTestParseNote(t, noteB)
	if ids := pubTestEntryIDs(entriesA); !ids["authorA-1"] {
		t.Errorf("remote note for A commit lost author A entry: %+v", entriesA)
	}
	if ids := pubTestEntryIDs(entriesB); !ids["authorB-1"] {
		t.Errorf("remote note for B commit lost author B entry: %+v", entriesB)
	}
	// Temp internal refs are cleaned up and the recorded status is synced.
	if temp := pubTestGit(t, repoB, nil, "for-each-ref", "--format=%(refname)", "refs/promptpacket/"); temp != "" {
		t.Errorf("temporary publish refs left behind: %q", temp)
	}
	statusPath := PublishStatusPath(repo.CommonGitDir())
	raw, serr := os.ReadFile(statusPath)
	if serr != nil {
		t.Fatalf("publish status file missing: %v", serr)
	}
	for _, want := range []string{`"status": "synced"`, `"attempts": 2`, r1} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("publish status file missing %q:\n%s", want, raw)
		}
	}
}

func TestPublishNoLocalNotesIntegratesRemoteWithoutRemoteWrite(t *testing.T) {
	base := t.TempDir()
	bare := filepath.Join(base, "remote.git")
	pubTestGit(t, base, nil, "init", "-q", "--bare", "-b", "main", bare)
	authorDir := filepath.Join(base, "author")
	pubTestGit(t, base, nil, "init", "-q", "-b", "main", authorDir)
	pubTestGit(t, authorDir, nil, "config", "user.name", "Author")
	pubTestGit(t, authorDir, nil, "config", "user.email", "author@example.com")
	pubTestGit(t, authorDir, nil, "remote", "add", "origin", filepath.ToSlash(bare))
	commit := pubTestCommit(t, authorDir, "a.txt", "a\n", "Commit")
	pubTestGit(t, authorDir, nil, "push", "-q", "origin", "main")
	pubTestAddNote(t, authorDir, commit, pubTestEntry("remote-only-1", "ses_remote", "Remote prompt"))
	pubTestGit(t, authorDir, nil, "push", "-q", "origin", logschema.NoteRef+":"+logschema.NoteRef)
	r0 := pubTestGit(t, authorDir, nil, "--git-dir", bare, "rev-parse", "--verify", logschema.NoteRef)

	// Fresh clone has no local notes ref (plain clone does not fetch notes).
	freshDir := filepath.Join(base, "fresh")
	pubTestGit(t, base, nil, "clone", "-q", filepath.ToSlash(bare), freshDir)
	pubTestGit(t, freshDir, nil, "config", "user.name", "Fresh")
	pubTestGit(t, freshDir, nil, "config", "user.email", "fresh@example.com")
	repo := pubTestRepo(t, freshDir)
	if exists, err := repo.NotesRefExists(logschema.NoteRef); err != nil || exists {
		t.Fatalf("fresh clone unexpectedly has local notes ref (exists=%v err=%v)", exists, err)
	}
	res, err := Run(context.Background(), Options{Repo: repo, Remote: "origin", Push: true})
	if err != nil {
		t.Fatalf("fresh clone publish --push failed: %v (%+v)", err, res)
	}
	if res.Status != "synced" || res.PublicationStatus != "synced" || !res.Synced || res.Pushed ||
		!res.MergedFromRemote || !res.Reconcile || res.MergeFromRemoteNoteCount != 1 || res.Pending {
		t.Errorf("fresh clone integrate result = %+v", res)
	}
	if got := pubTestGit(t, freshDir, nil, "rev-parse", "--verify", logschema.NoteRef); got != r0 {
		t.Errorf("fresh clone local notes ref = %s, want integrated remote head %s", got, r0)
	}
	if got := pubTestGit(t, freshDir, nil, "--git-dir", bare, "rev-parse", "--verify", logschema.NoteRef); got != r0 {
		t.Errorf("fresh clone integrate changed remote notes ref to %s, want %s (no remote write needed)", got, r0)
	}
	body, exists, rerr := repo.ReadNote(logschema.NoteRef, commit)
	if rerr != nil || !exists {
		t.Fatalf("fresh clone integrated note missing: exists=%v err=%v", exists, rerr)
	}
	ids := pubTestEntryIDs(pubTestParseNote(t, string(body)))
	if !ids["remote-only-1"] {
		t.Errorf("fresh clone integrated note entries = %+v", ids)
	}
}

func TestPlanMergeNormalizesMixedNoteLayouts(t *testing.T) {
	target := strings.Repeat("ab", 20)
	flat := target
	fanout := target[:2] + "/" + target[2:]
	blob := strings.Repeat("1", 40)
	localTree := map[string]treeEntry{flat: {mode: "100644", oid: blob, path: flat}}
	remoteTree := map[string]treeEntry{fanout: {mode: "100644", oid: blob, path: fanout}}
	merged, notes, err := planMerge(context.Background(), gitutil.Repo{}, localTree, remoteTree, false)
	if err != nil {
		t.Fatalf("planMerge mixed layouts: %v", err)
	}
	if len(merged) != 1 || len(notes) != 1 {
		t.Fatalf("planMerge mixed layouts produced duplicate entries: merged=%+v notes=%+v", merged, notes)
	}
	chosenPath := fanout
	if flat < fanout {
		chosenPath = flat
	}
	entry, ok := merged[chosenPath]
	if !ok || entry.oid != blob || noteTarget(chosenPath) != target {
		t.Errorf("planMerge mixed layouts chose %+v, want one normalized entry at %q for target %s", merged, chosenPath, target)
	}
}

func TestPublishSweepsStaleTempRefsOnly(t *testing.T) {
	base := t.TempDir()
	bare := filepath.Join(base, "remote.git")
	pubTestGit(t, base, nil, "init", "-q", "--bare", "-b", "main", bare)
	repoDir := filepath.Join(base, "repo")
	pubTestGit(t, base, nil, "init", "-q", "-b", "main", repoDir)
	pubTestGit(t, repoDir, nil, "config", "user.name", "Author")
	pubTestGit(t, repoDir, nil, "config", "user.email", "author@example.com")
	pubTestGit(t, repoDir, nil, "remote", "add", "origin", filepath.ToSlash(bare))
	commit := pubTestCommit(t, repoDir, "a.txt", "a\n", "Commit")
	pubTestAddNote(t, repoDir, commit, pubTestEntry("sweep1", "ses_sweep", "Sweep prompt"))
	localHead := pubTestGit(t, repoDir, nil, "rev-parse", "--verify", logschema.NoteRef)
	repo := pubTestRepo(t, repoDir)

	staleRef := TempRefPrefix + "999999-1"
	freshRef := TempRefPrefix + "999999-2"
	userRef := "refs/promptpacket/user-keep"
	pubTestGit(t, repoDir, nil, "update-ref", staleRef, commit)
	pubTestGit(t, repoDir, nil, "update-ref", freshRef, commit)
	pubTestGit(t, repoDir, nil, "update-ref", userRef, commit)
	common := repo.CommonGitDir()
	stalePath := filepath.Join(common, filepath.FromSlash(staleRef))
	oldTime := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatalf("age stale temp ref: %v", err)
	}

	res, err := Run(context.Background(), Options{Repo: repo, Remote: "origin", Push: false})
	if err != nil {
		t.Fatalf("preview with stale temp refs failed: %v", err)
	}
	if res.Status != "pending" || res.LocalOID != localHead {
		t.Errorf("preview result = %+v", res)
	}
	refs := pubTestGit(t, repoDir, nil, "for-each-ref", "--format=%(refname)", "refs/promptpacket/")
	refSet := map[string]bool{}
	for _, line := range strings.Split(refs, "\n") {
		if line != "" {
			refSet[line] = true
		}
	}
	if refSet[staleRef] {
		t.Errorf("stale internal temp ref %s was not swept", staleRef)
	}
	if !refSet[freshRef] {
		t.Errorf("fresh internal temp ref %s was swept despite being younger than stale age", freshRef)
	}
	if !refSet[userRef] {
		t.Errorf("non-temp user ref %s was swept (sweep must touch only %s refs)", userRef, TempRefPrefix)
	}
	if got := pubTestGit(t, repoDir, nil, "rev-parse", "--verify", logschema.NoteRef); got != localHead {
		t.Errorf("sweep changed local notes ref from %s to %s", localHead, got)
	}
}

func TestPublishPreviewLeavesLocalNotesRefUntouchedWithInitRefspec(t *testing.T) {
	base := t.TempDir()
	bare := filepath.Join(base, "remote.git")
	pubTestGit(t, base, nil, "init", "-q", "--bare", "-b", "main", bare)
	repoDir := filepath.Join(base, "repo")
	pubTestGit(t, base, nil, "init", "-q", "-b", "main", repoDir)
	pubTestGit(t, repoDir, nil, "config", "user.name", "Author")
	pubTestGit(t, repoDir, nil, "config", "user.email", "author@example.com")
	pubTestGit(t, repoDir, nil, "remote", "add", "origin", filepath.ToSlash(bare))
	baseCommit := pubTestCommit(t, repoDir, "base.txt", "base\n", "Base")
	pubTestGit(t, repoDir, nil, "push", "-q", "origin", "main")
	pubTestAddNote(t, repoDir, baseCommit, pubTestEntry("a1", "ses_a", "Author prompt"))
	pubTestGit(t, repoDir, nil, "push", "-q", "origin", logschema.NoteRef+":"+logschema.NoteRef)
	// Configure the same forced notes fetch refspec init installs; preview must
	// not let a fetch overwrite the local unpushed notes ref.
	pubTestGit(t, repoDir, nil, "config", "--add", "remote.origin.fetch", "+"+logschema.NoteRef+":"+logschema.NoteRef)

	// Advance the local notes ref with an unpublished note while remote stays
	// behind, then preview: the local ref must remain the unpublished head.
	pubTestGit(t, repoDir, nil, "checkout", "-q", "-b", "feature")
	commitNew := pubTestCommit(t, repoDir, "new.txt", "new\n", "New commit")
	pubTestAddNote(t, repoDir, commitNew, pubTestEntry("local-unpublished", "ses_b", "Local prompt"))
	localHead := pubTestGit(t, repoDir, nil, "rev-parse", "--verify", logschema.NoteRef)
	res, err := Run(context.Background(), Options{Repo: pubTestRepo(t, repoDir), Remote: "origin", Push: false})
	if err != nil {
		t.Fatalf("preview failed: %v", err)
	}
	if res.Status != "pending" || res.PublicationStatus != "pending" || res.Synced || res.Pushed {
		t.Errorf("preview result = %+v", res)
	}
	if res.LocalOID != localHead {
		t.Errorf("preview localOID = %s, want unpublished head %s", res.LocalOID, localHead)
	}
	if got := pubTestGit(t, repoDir, nil, "rev-parse", "--verify", logschema.NoteRef); got != localHead {
		t.Fatalf("preview overwrote local notes ref: got %s, want %s (forced fetch refspec leaked)", got, localHead)
	}
	if temp := pubTestGit(t, repoDir, nil, "for-each-ref", "--format=%(refname)", "refs/promptpacket/"); temp != "" {
		t.Errorf("preview left temporary publish refs behind: %q", temp)
	}
	if _, statErr := os.Stat(filepath.Join(repoDir, ".git", "FETCH_HEAD")); !os.IsNotExist(statErr) {
		t.Errorf("preview wrote FETCH_HEAD (status=%v), want preview to leave it untouched", statErr)
	}
}
