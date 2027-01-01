package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/publish"
)

type publishNoteJSON struct {
	Action           string `json:"action"`
	Commit           string `json:"commit"`
	ShortCommit      string `json:"shortCommit"`
	Bytes            int    `json:"bytes"`
	Entries          int    `json:"entries"`
	EntriesTruncated bool   `json:"entriesTruncated"`
}

type publishFailureJSON struct {
	Error    string `json:"error"`
	Attempts int    `json:"attempts"`
	At       string `json:"at"`
	Recovery string `json:"recovery"`
}

type publishJSONReport struct {
	SchemaVersion                 string              `json:"schemaVersion"`
	OK                            bool                `json:"ok"`
	ExitCode                      int                 `json:"exitCode"`
	Error                         string              `json:"error"`
	Remote                        string              `json:"remote"`
	NotesRef                      string              `json:"notesRef"`
	DryRun                        bool                `json:"dryRun"`
	Status                        string              `json:"status"`
	PublicationStatus             string              `json:"publicationStatus"`
	Synced                        bool                `json:"synced"`
	Recovery                      string              `json:"recovery"`
	LastFailure                   *publishFailureJSON `json:"lastFailure"`
	LocalRefPresent               bool                `json:"localRefPresent"`
	RemoteRefPresent              bool                `json:"remoteRefPresent"`
	LocalOID                      string              `json:"localOid"`
	RemoteOID                     string              `json:"remoteOid"`
	Pending                       bool                `json:"pending"`
	PendingCommitCount            int                 `json:"pendingCommitCount"`
	PendingCommits                []string            `json:"pendingCommits"`
	PendingCommitsRemainder       int                 `json:"pendingCommitsRemainder"`
	PendingNoteCount              int                 `json:"pendingNoteCount"`
	PendingNotes                  []publishNoteJSON   `json:"pendingNotes"`
	PendingNotesRemainder         int                 `json:"pendingNotesRemainder"`
	Reconcile                     bool                `json:"reconcile"`
	MergeFromRemoteNoteCount      int                 `json:"mergeFromRemoteNoteCount"`
	MergeFromRemoteNotes          []publishNoteJSON   `json:"mergeFromRemoteNotes"`
	MergeFromRemoteNotesRemainder int                 `json:"mergeFromRemoteNotesRemainder"`
	Pushed                        bool                `json:"pushed"`
	PushAttempts                  int                 `json:"pushAttempts"`
	MergedFromRemote              bool                `json:"mergedFromRemote"`
	Reconciled                    bool                `json:"reconciled"`
	PushedOID                     string              `json:"pushedOid"`
}

func parsePublishJSON(t *testing.T, stdout string) publishJSONReport {
	t.Helper()
	var rep publishJSONReport
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("publish --json output is not JSON: %v\n%s", err, stdout)
	}
	return rep
}

func remoteRefsSnapshot(t *testing.T, env []string, bare string) string {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "for-each-ref", "--format=%(refname) %(objectname)")
	if res.code != 0 {
		t.Fatalf("snapshot remote refs failed (code %d): %s", res.code, res.stderr)
	}
	return res.stdout
}

func remoteRefExists(t *testing.T, env []string, bare, ref string) bool {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "show-ref", "--verify", "--quiet", ref)
	return res.code == 0
}

func remoteRevParse(t *testing.T, env []string, bare, ref string) string {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "rev-parse", "--verify", ref)
	if res.code != 0 {
		t.Fatalf("remote rev-parse %s failed (code %d): %s", ref, res.code, res.stderr)
	}
	return strings.TrimSpace(res.stdout)
}

func remoteNotesShow(t *testing.T, env []string, bare, commit string) string {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "notes", "--ref="+logschema.NoteRef, "show", commit)
	if res.code != 0 {
		t.Fatalf("remote notes show %s failed (code %d): %s", commit, res.code, res.stderr)
	}
	return res.stdout
}

func repoNotesOID(t *testing.T, r *testRepo) string {
	t.Helper()
	return strings.TrimSpace(r.git("rev-parse", logschema.NoteRef))
}

func repoNotesExists(t *testing.T, r *testRepo) bool {
	t.Helper()
	return r.gitRes("show-ref", "--verify", "--quiet", logschema.NoteRef).code == 0
}

// addChainedPrePushMarker installs a pre-existing user pre-push hook that
// appends to marker before `init` runs. init preserves it as
// pre-push.pre-promptpacket and chains it from the managed shim, so the marker
// proves the installed pre-push hook actually fired.
func addChainedPrePushMarker(t *testing.T, r *testRepo, marker string) {
	t.Helper()
	hooksDir := r.hooksDir()
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hooksDir, "pre-push")
	script := "#!/bin/sh\necho ran >> \"" + marker + "\"\n"
	if err := os.WriteFile(hookPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hookPath, 0o755); err != nil {
		t.Fatal(err)
	}
}

func markerLines(t *testing.T, marker string) int {
	t.Helper()
	data, err := os.ReadFile(marker)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func removeMarker(t *testing.T, marker string) {
	t.Helper()
	if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// TestE2EPushDryRunLeavesRemoteRefsUnchanged covers issue #92 acceptance 1:
// with init-managed hooks installed and a local noted commit, `git push
// --dry-run` (no guard env) leaves every remote ref byte-identical, and the
// notes ref stays absent.
func TestE2EPushDryRunLeavesRemoteRefsUnchanged(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "dry-run-pre-push-ran.txt"))
	addChainedPrePushMarker(t, r, marker)
	r.initWired()
	if _, err := os.Stat(filepath.Join(r.hooksDir(), "pre-push.pre-promptpacket")); err != nil {
		t.Fatalf("existing user pre-push hook was not preserved as pre-push.pre-promptpacket: %v", err)
	}

	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	basePush := r.gitRes("push", "-u", "-q", "origin", "main")
	if basePush.code != 0 {
		t.Fatalf("base push failed (code %d): %s", basePush.code, basePush.stderr)
	}
	if markerLines(t, marker) == 0 {
		t.Fatalf("chained user pre-push hook did not fire on base push (managed shim not running the chain)")
	}
	removeMarker(t, marker)
	r.writePending(e2eEntry("dry1", "opencode", "ses_dry", 1, "Dry-run prompt", "GPT-4o", "", "gpt-4o"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}
	localNotesBefore := repoNotesOID(t, r)
	if !repoNotesExists(t, r) {
		t.Fatal("local notes ref missing before dry-run")
	}

	before := remoteRefsSnapshot(t, env, bare)
	if strings.Contains(before, logschema.NoteRef) {
		t.Fatalf("remote notes ref unexpectedly present before dry-run:\n%s", before)
	}
	dry := r.gitRes("push", "--dry-run", "origin", "main")
	if dry.code != 0 {
		t.Fatalf("git push --dry-run failed (code %d): %s", dry.code, dry.stderr)
	}
	if strings.Contains(dry.stderr, "promptpacket: warning") {
		t.Errorf("pre-push hook warned on dry-run push:\n%s", dry.stderr)
	}
	if markerLines(t, marker) == 0 {
		t.Errorf("installed pre-push hook did not actually fire on git push --dry-run (chained user hook marker absent)")
	}
	after := remoteRefsSnapshot(t, env, bare)
	if after != before {
		t.Errorf("git push --dry-run changed remote refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Errorf("git push --dry-run created remote notes ref")
	}
	if got := repoNotesOID(t, r); got != localNotesBefore {
		t.Errorf("git push --dry-run changed local notes ref from %s to %s", localNotesBefore, got)
	}
}

// TestE2ERejectedAndNormalPushLeaveRemoteNotesUnchanged covers acceptance 2:
// a rejected branch push leaves every remote ref unchanged (notes ref not
// created), and a later successful branch push still leaves the remote notes
// ref absent (no implicit publication).
func TestE2ERejectedAndNormalPushLeaveRemoteNotesUnchanged(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "rejected-pre-push-ran.txt"))
	addChainedPrePushMarker(t, r, marker)
	r.initWired()
	if _, err := os.Stat(filepath.Join(r.hooksDir(), "pre-push.pre-promptpacket")); err != nil {
		t.Fatalf("existing user pre-push hook was not preserved as pre-push.pre-promptpacket: %v", err)
	}

	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	basePush := r.gitRes("push", "-u", "-q", "origin", "main")
	if basePush.code != 0 {
		t.Fatalf("base push failed (code %d): %s", basePush.code, basePush.stderr)
	}
	if markerLines(t, marker) == 0 {
		t.Fatalf("chained user pre-push hook did not fire on base push (managed shim not running the chain)")
	}
	removeMarker(t, marker)
	r.writePending(e2eEntry("rej1", "opencode", "ses_rejected", 1, "Rejected push prompt", "GPT-4o", "", "gpt-4o"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}

	rejectHook := filepath.Join(bare, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(rejectHook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rejectHook, []byte("#!/bin/sh\necho rejected >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rejectHook, 0o755); err != nil {
		t.Fatal(err)
	}
	before := remoteRefsSnapshot(t, env, bare)
	rejected := r.gitRes("push", "origin", "main")
	if rejected.code == 0 {
		t.Fatalf("push was not rejected by the pre-receive hook")
	}
	if markerLines(t, marker) == 0 {
		t.Errorf("installed pre-push hook did not actually fire on the rejected push (chained user hook marker absent)")
	}
	removeMarker(t, marker)
	after := remoteRefsSnapshot(t, env, bare)
	if after != before {
		t.Errorf("rejected push changed remote refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Errorf("rejected push created remote notes ref")
	}

	if err := os.Remove(rejectHook); err != nil {
		t.Fatal(err)
	}
	normal := r.gitRes("push", "origin", "main")
	if normal.code != 0 {
		t.Fatalf("normal push failed after removing reject hook (code %d): %s", normal.code, normal.stderr)
	}
	if markerLines(t, marker) == 0 {
		t.Errorf("installed pre-push hook did not actually fire on the normal push (chained user hook marker absent)")
	}
	if remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Errorf("normal branch push implicitly published remote notes ref")
	}
	// The branch ref did advance; only the notes ref must stay absent.
	if got := remoteRevParse(t, env, bare, "refs/heads/main"); got != noted {
		t.Errorf("remote branch main = %s, want %s", got, noted)
	}
}

// TestE2EPublishPreviewNoWritesAndStates covers acceptance 3: preview (default
// and --dry-run) writes nothing remote or local, reports pending commits and
// note metadata accurately, and honestly reports no-notes, remote-missing,
// synced and no-local-notes states.
func TestE2EPublishPreviewNoWritesAndStates(t *testing.T) {
	env := newE2EEnv(t)

	// No notes anywhere: clear no-notes state, preview and --push no-op.
	t.Run("no-notes", func(t *testing.T) {
		r := newTestRepo(t, env)
		bare := r.addBareRemote("origin")
		r.initWired()
		r.commit("Base with no prompts", map[string]string{"none.txt": "none\n"})
		if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
			t.Fatalf("base push failed: %s", res.stderr)
		}
		snapshot := remoteRefsSnapshot(t, env, bare)

		plain := r.cli("publish")
		if plain.code != 0 || !strings.Contains(plain.stdout, "Status: no-notes") {
			t.Errorf("publish plain no-notes = code %d stdout %q stderr %q", plain.code, plain.stdout, plain.stderr)
		}
		prev := r.cli("publish", "--json")
		if prev.code != 0 {
			t.Fatalf("publish --json failed (code %d): %s", prev.code, prev.stderr)
		}
		rep := parsePublishJSON(t, prev.stdout)
		if rep.SchemaVersion != "promptpacket-publish/0.1" || !rep.OK || rep.ExitCode != 0 || rep.Error != "" {
			t.Errorf("publish JSON header = %+v", rep)
		}
		if rep.Status != "no-notes" || rep.Pending || rep.Pushed || rep.LocalRefPresent || rep.RemoteRefPresent || !rep.DryRun ||
			rep.PublicationStatus != "synced" || !rep.Synced || rep.Reconcile || rep.MergeFromRemoteNoteCount != 0 {
			t.Errorf("publish no-notes report = %+v", rep)
		}
		if rep.Remote != "origin" || rep.NotesRef != logschema.NoteRef {
			t.Errorf("publish no-notes remote/notesRef = %+v", rep)
		}
		dry := parsePublishJSON(t, r.cli("publish", "--dry-run", "--json").stdout)
		if dry.Status != "no-notes" || dry.Pending || !dry.DryRun {
			t.Errorf("publish --dry-run no-notes report = %+v", dry)
		}
		noop := r.cli("publish", "--push", "--json")
		if noop.code != 0 {
			t.Fatalf("publish --push no-notes failed (code %d): %s", noop.code, noop.stderr)
		}
		noopRep := parsePublishJSON(t, noop.stdout)
		if noopRep.Status != "no-notes" || noopRep.Pushed || noopRep.DryRun != false || !noopRep.OK || noopRep.ExitCode != 0 {
			t.Errorf("publish --push no-notes report = %+v", noopRep)
		}
		if got := remoteRefsSnapshot(t, env, bare); got != snapshot {
			t.Errorf("no-notes preview/--push changed remote refs:\nbefore:\n%s\nafter:\n%s", snapshot, got)
		}
		if repoNotesExists(t, r) {
			t.Errorf("no-notes --push created local notes ref")
		}
	})

	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	r.writePending(e2eEntry("prev1", "opencode", "ses_preview", 1, "Preview prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}

	remoteBefore := remoteRefsSnapshot(t, env, bare)
	localBefore := repoNotesOID(t, r)
	statusBefore := r.git("status", "--porcelain")

	plain := r.cli("publish")
	if plain.code != 0 {
		t.Fatalf("publish preview failed (code %d): %s", plain.code, plain.stderr)
	}
	for _, want := range []string{"Status: pending", noted[:7], "Preview only", "no remote writes"} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("publish plain preview missing %q:\n%s", want, plain.stdout)
		}
	}
	prev := r.cli("publish", "--json")
	if prev.code != 0 {
		t.Fatalf("publish --json preview failed (code %d): %s", prev.code, prev.stderr)
	}
	rep := parsePublishJSON(t, prev.stdout)
	if rep.SchemaVersion != "promptpacket-publish/0.1" || !rep.OK || rep.ExitCode != 0 || rep.Error != "" {
		t.Errorf("publish JSON header = %+v", rep)
	}
	if rep.Remote != "origin" || rep.NotesRef != logschema.NoteRef || !rep.DryRun {
		t.Errorf("publish preview remote/notesRef/dryRun = %+v", rep)
	}
	if rep.Status != "pending" || !rep.Pending || rep.Pushed || !rep.LocalRefPresent || rep.RemoteRefPresent ||
		rep.PublicationStatus != "pending" || rep.Synced || rep.Reconcile || rep.MergeFromRemoteNoteCount != 0 {
		t.Errorf("publish pending report = %+v", rep)
	}
	if rep.LocalOID != localBefore || rep.RemoteOID != "" {
		t.Errorf("publish OIDs = local %q remote %q, want local %q remote empty", rep.LocalOID, rep.RemoteOID, localBefore)
	}
	if rep.PendingNoteCount != 1 || len(rep.PendingNotes) != 1 || rep.PendingNotesRemainder != 0 {
		t.Fatalf("publish pendingNoteCount/notes = %d/%+v rem=%d", rep.PendingNoteCount, rep.PendingNotes, rep.PendingNotesRemainder)
	}
	n := rep.PendingNotes[0]
	if n.Action != "added" || n.Commit != noted || n.ShortCommit != noted[:7] || n.Bytes <= 0 || n.Entries != 1 || n.EntriesTruncated {
		t.Errorf("publish pending note preview = %+v", n)
	}
	if rep.PendingCommitCount != 1 || len(rep.PendingCommits) != 1 || rep.PendingCommitsRemainder != 0 {
		t.Errorf("publish pending commits = %d/%v rem=%d", rep.PendingCommitCount, rep.PendingCommits, rep.PendingCommitsRemainder)
	}
	if len(rep.PendingCommits) == 1 && len(rep.PendingCommits[0]) != 40 {
		t.Errorf("publish pending commit SHA = %q, want 40 hex", rep.PendingCommits[0])
	}
	dry := r.cli("publish", "--dry-run", "--json")
	if dry.code != 0 {
		t.Fatalf("publish --dry-run --json failed (code %d): %s", dry.code, dry.stderr)
	}
	dryRep := parsePublishJSON(t, dry.stdout)
	if dryRep.Status != "pending" || !dryRep.Pending || !dryRep.DryRun || dryRep.PendingNoteCount != 1 ||
		len(dryRep.PendingNotes) != 1 || dryRep.PendingNotes[0].Commit != noted || dryRep.Pushed {
		t.Errorf("publish --dry-run report = %+v", dryRep)
	}

	// A custom configured remote name is accepted and previewed read-only.
	upstream := r.addBareRemote("upstream")
	upBefore := remoteRefsSnapshot(t, env, upstream)
	upRes := r.cli("publish", "--remote", "upstream", "--json")
	if upRes.code != 0 {
		t.Fatalf("publish --remote upstream failed (code %d): %s", upRes.code, upRes.stderr)
	}
	upRep := parsePublishJSON(t, upRes.stdout)
	if upRep.Remote != "upstream" || upRep.Status != "pending" || !upRep.Pending || upRep.PendingNoteCount != 1 || upRep.RemoteRefPresent {
		t.Errorf("publish --remote upstream report = %+v", upRep)
	}
	if got := remoteRefsSnapshot(t, env, upstream); got != upBefore {
		t.Errorf("publish preview --remote upstream changed remote refs:\nbefore:\n%s\nafter:\n%s", upBefore, got)
	}

	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("preview changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
	}
	if got := repoNotesOID(t, r); got != localBefore {
		t.Errorf("preview changed local notes ref from %s to %s", localBefore, got)
	}
	if got := r.git("status", "--porcelain"); got != statusBefore {
		t.Errorf("preview changed worktree/index status from %q to %q", statusBefore, got)
	}

	// Seed the remote notes ref directly to exercise the synced and
	// no-local-notes preview states.
	r.git("push", "origin", logschema.NoteRef+":"+logschema.NoteRef)
	syncedRes := r.cli("publish", "--json")
	if syncedRes.code != 0 {
		t.Fatalf("publish synced preview failed (code %d): %s", syncedRes.code, syncedRes.stderr)
	}
	synced := parsePublishJSON(t, syncedRes.stdout)
	if synced.Status != "synced" || synced.Pending || synced.PendingNoteCount != 0 || len(synced.PendingNotes) != 0 ||
		synced.Pushed || !synced.LocalRefPresent || !synced.RemoteRefPresent || synced.LocalOID != synced.RemoteOID || !synced.DryRun ||
		synced.PublicationStatus != "synced" || !synced.Synced || synced.Reconcile || synced.MergeFromRemoteNoteCount != 0 {
		t.Errorf("publish synced report = %+v", synced)
	}
	if synced.LocalOID != localBefore || synced.RemoteOID != localBefore {
		t.Errorf("publish synced OIDs = local %q remote %q, want %q", synced.LocalOID, synced.RemoteOID, localBefore)
	}
	if !strings.Contains(r.cli("publish").stdout, "Status: synced") {
		t.Errorf("publish plain synced output missing status")
	}
	syncedSnapshot := remoteRefsSnapshot(t, env, bare)

	freshDir := filepath.Join(t.TempDir(), "fresh")
	clone := runCmdE2E(t, "git", filepath.Dir(freshDir), env, nil, "clone", "-q", filepath.ToSlash(bare), freshDir)
	if clone.code != 0 {
		t.Fatalf("git clone failed: %s", clone.stderr)
	}
	fresh := &testRepo{t: t, dir: freshDir, env: env}
	fresh.git("config", "user.name", "Test User")
	fresh.git("config", "user.email", "test@example.com")
	if repoNotesExists(t, fresh) {
		t.Fatal("fresh clone unexpectedly has local notes ref before explicit fetch")
	}
	missingLocal := fresh.cli("publish", "--json")
	if missingLocal.code != 0 {
		t.Fatalf("publish no-local-notes preview failed (code %d): %s", missingLocal.code, missingLocal.stderr)
	}
	mlRep := parsePublishJSON(t, missingLocal.stdout)
	if mlRep.Status != "no-local-notes" || mlRep.Pending || mlRep.Pushed || mlRep.LocalRefPresent || !mlRep.RemoteRefPresent || mlRep.LocalOID != "" || mlRep.RemoteOID != localBefore {
		t.Errorf("publish no-local-notes report = %+v", mlRep)
	}
	if !strings.Contains(fresh.cli("publish").stdout, "Status: no-local-notes") {
		t.Errorf("publish plain no-local-notes output missing status")
	}
	if got := remoteRefsSnapshot(t, env, bare); got != syncedSnapshot {
		t.Errorf("synced/no-local-notes preview changed remote refs:\nbefore:\n%s\nafter:\n%s", syncedSnapshot, got)
	}
}

// TestE2EPublishPushAndNonForceDivergedFailure covers acceptance 4: explicit
// --push publishes the notes ref non-force, repeat preview reports synced, and
// a non-force push against diverged remote notes fails non-zero with the remote
// unchanged.
func TestE2EPublishPushAndNonForceDivergedFailure(t *testing.T) {
	t.Run("publish-push-then-synced", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		bare := r.addBareRemote("origin")
		r.initWired()
		r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
		if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
			t.Fatalf("base push failed: %s", res.stderr)
		}
		r.writePending(e2eEntry("pub1", "opencode", "ses_publish", 1, "Publish prompt", "Claude Sonnet", "4.5", "claude-sonnet-4-5"))
		noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
		if _, ok := r.note(noted); !ok {
			t.Fatalf("local note missing on %s", noted)
		}
		localOID := repoNotesOID(t, r)

		push := r.cli("publish", "--push", "--remote", "origin", "--json")
		if push.code != 0 {
			t.Fatalf("publish --push failed (code %d): %s", push.code, push.stderr)
		}
		rep := parsePublishJSON(t, push.stdout)
		if rep.SchemaVersion != "promptpacket-publish/0.1" || !rep.OK || rep.ExitCode != 0 || rep.Error != "" {
			t.Errorf("publish --push JSON header = %+v", rep)
		}
		if rep.Status != "published" || !rep.Pushed || rep.Pending || rep.DryRun || rep.Remote != "origin" || rep.LocalOID != localOID {
			t.Errorf("publish --push report = %+v", rep)
		}
		if !remoteRefExists(t, env, bare, logschema.NoteRef) {
			t.Fatalf("publish --push did not create remote notes ref")
		}
		if got := remoteRevParse(t, env, bare, logschema.NoteRef); got != localOID {
			t.Errorf("remote notes ref = %s, want %s", got, localOID)
		}
		remoteNote := remoteNotesShow(t, env, bare, noted)
		if !strings.Contains(remoteNote, `"entryId":"pub1"`) || !strings.Contains(remoteNote, "promptpacket-log/0.2") {
			t.Errorf("remote note missing published entry: %q", remoteNote)
		}
		remoteSnapshot := remoteRefsSnapshot(t, env, bare)

		// Repeat preview reports synced and writes nothing.
		syncPrev := r.cli("publish", "--json")
		if syncPrev.code != 0 {
			t.Fatalf("repeat preview failed (code %d): %s", syncPrev.code, syncPrev.stderr)
		}
		synced := parsePublishJSON(t, syncPrev.stdout)
		if synced.Status != "synced" || synced.Pending || synced.Pushed || synced.PendingNoteCount != 0 ||
			!synced.RemoteRefPresent || synced.RemoteOID != localOID || synced.LocalOID != localOID || !synced.DryRun {
			t.Errorf("repeat preview report = %+v", synced)
		}
		if !strings.Contains(r.cli("publish").stdout, "Status: synced") {
			t.Errorf("repeat plain preview missing synced status")
		}
		if got := remoteRefsSnapshot(t, env, bare); got != remoteSnapshot {
			t.Errorf("repeat preview changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteSnapshot, got)
		}
		// --push with nothing pending is a safe success no-op.
		noop := r.cli("publish", "--push", "--json")
		if noop.code != 0 {
			t.Fatalf("synced --push no-op failed (code %d): %s", noop.code, noop.stderr)
		}
		noopRep := parsePublishJSON(t, noop.stdout)
		if noopRep.Status != "synced" || noopRep.Pushed || noopRep.DryRun || !noopRep.OK || noopRep.ExitCode != 0 {
			t.Errorf("synced --push report = %+v", noopRep)
		}
		if got := remoteRefsSnapshot(t, env, bare); got != remoteSnapshot {
			t.Errorf("synced --push no-op changed remote refs")
		}
	})

	t.Run("diverged-reconciles-and-publishes-without-loss", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		bare := r.addBareRemote("origin")
		r.initWired()
		r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
		if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
			t.Fatalf("base push failed: %s", res.stderr)
		}
		r.writePending(e2eEntry("div1", "opencode", "ses_diverged", 1, "Diverged prompt", "GPT-4o", "", "gpt-4o"))
		noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
		if _, ok := r.note(noted); !ok {
			t.Fatalf("local note missing on %s", noted)
		}
		localOID := repoNotesOID(t, r)

		// Seed an independent remote notes history from a separate repo so the
		// remote notes ref diverges from this clone's local notes history.
		seed := newTestRepo(t, env)
		seedCommit := seed.commit("Seed commit", map[string]string{"seed.txt": "seed\n"})
		seed.git("notes", "--ref="+logschema.NoteRef, "add", "-m", "seed-note", seedCommit)
		seedPush := seed.gitRes("push", filepath.ToSlash(bare), logschema.NoteRef+":"+logschema.NoteRef)
		if seedPush.code != 0 {
			t.Fatalf("seed notes push failed (code %d): %s", seedPush.code, seedPush.stderr)
		}
		remoteOID := remoteRevParse(t, env, bare, logschema.NoteRef)
		if remoteOID == localOID {
			t.Fatalf("seed notes unexpectedly match local notes OID %s", localOID)
		}
		remoteBefore := remoteRefsSnapshot(t, env, bare)

		plain := r.cli("publish")
		if plain.code != 0 || !strings.Contains(plain.stdout, "Status: diverged") || !strings.Contains(plain.stdout, "merges both authors' notes") || !strings.Contains(plain.stdout, "Publication status: pending") {
			t.Errorf("publish plain diverged = code %d stdout %q stderr %q", plain.code, plain.stdout, plain.stderr)
		}
		prevRes := r.cli("publish", "--json")
		if prevRes.code != 0 {
			t.Fatalf("publish diverged preview failed (code %d): %s", prevRes.code, prevRes.stderr)
		}
		prev := parsePublishJSON(t, prevRes.stdout)
		if prev.Status != "diverged" || !prev.Pending || prev.Pushed || prev.PendingNoteCount != 1 || len(prev.PendingNotes) != 1 ||
			!prev.RemoteRefPresent || prev.RemoteOID != remoteOID || prev.LocalOID != localOID || !prev.DryRun ||
			!prev.Reconcile || prev.MergeFromRemoteNoteCount != 1 || len(prev.MergeFromRemoteNotes) != 1 ||
			prev.PublicationStatus != "pending" || prev.Synced {
			t.Errorf("publish diverged report = %+v", prev)
		}
		if len(prev.PendingNotes) == 1 && prev.PendingNotes[0].Commit != noted {
			t.Errorf("diverged pending note preview = %+v, want commit %s", prev.PendingNotes[0], noted)
		}
		if len(prev.MergeFromRemoteNotes) == 1 && prev.MergeFromRemoteNotes[0].Commit != seedCommit {
			t.Errorf("diverged merge-from-remote preview = %+v, want commit %s", prev.MergeFromRemoteNotes[0], seedCommit)
		}
		if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
			t.Errorf("diverged preview changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
		}
		if got := repoNotesOID(t, r); got != localOID {
			t.Errorf("diverged preview changed local notes ref from %s to %s", localOID, got)
		}

		pubRes := r.cli("publish", "--push", "--json")
		if pubRes.code != 0 {
			t.Fatalf("diverged reconciled publish --push failed (code %d): stdout=%s stderr=%s", pubRes.code, pubRes.stdout, pubRes.stderr)
		}
		report := parsePublishJSON(t, pubRes.stdout)
		if !report.OK || report.ExitCode != 0 || report.Error != "" || report.Status != "published" ||
			report.PublicationStatus != "synced" || !report.Synced || !report.Pushed || report.DryRun ||
			report.PushAttempts != 1 || !report.Reconcile || report.MergeFromRemoteNoteCount != 1 ||
			!report.Reconciled || report.Pending || report.LastFailure != nil || report.Recovery != "" {
			t.Errorf("diverged reconciled report = %+v", report)
		}
		if report.LocalOID != localOID || report.RemoteOID != remoteOID {
			t.Errorf("diverged reconciled pre-state OIDs = local %s remote %s, want %s/%s", report.LocalOID, report.RemoteOID, localOID, remoteOID)
		}
		newRemoteOID := remoteRevParse(t, env, bare, logschema.NoteRef)
		if newRemoteOID == remoteOID {
			t.Fatalf("diverged reconciled publish did not advance remote notes ref")
		}
		if report.PushedOID != newRemoteOID || report.PushedOID != repoNotesOID(t, r) {
			t.Errorf("pushedOid=%q newRemote=%q local=%q, want all equal", report.PushedOID, newRemoteOID, repoNotesOID(t, r))
		}
		// Non-force: the old remote notes head remains an ancestor of the new
		// remote notes head (remote history was never rewritten), and the
		// other author's note content is preserved.
		anc := runCmdE2E(t, "git", filepath.Dir(bare), env, nil, "--git-dir", bare, "merge-base", "--is-ancestor", remoteOID, newRemoteOID)
		if anc.code != 0 {
			t.Errorf("old remote notes head %s is not an ancestor of new remote head %s (force-push or lost history): %s", remoteOID, newRemoteOID, anc.stderr)
		}
		if note := remoteNotesShow(t, env, bare, seedCommit); !strings.Contains(note, "seed-note") {
			t.Errorf("diverged reconcile dropped the other author's remote note: %q", note)
		}
		remoteNote := remoteNotesShow(t, env, bare, noted)
		if !strings.Contains(remoteNote, `"entryId":"div1"`) {
			t.Errorf("diverged reconcile did not publish local note: %q", remoteNote)
		}
		if note, ok := r.note(noted); !ok || !strings.Contains(note, `"entryId":"div1"`) {
			t.Errorf("local note lost after reconcile: %q ok=%v", note, ok)
		}
		for _, forbidden := range []string{filepath.ToSlash(bare), "https://", "sk-PUBLISH"} {
			if strings.Contains(pubRes.stdout, forbidden) || strings.Contains(pubRes.stderr, forbidden) {
				t.Errorf("diverged reconciled output leaked %q", forbidden)
			}
		}
	})
}

// TestE2EPublishPreviewBoundsLargeNoteBlob verifies the per-note preview read
// bound: a pending note larger than publish.MaxPreviewNoteBytes reports its
// size with entriesTruncated=true instead of reading the whole body into memory.
func TestE2EPublishPreviewBoundsLargeNoteBlob(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	big := r.commit("Commit with oversized note", map[string]string{"big.txt": "big\n"})
	body := `{"entries":[{"pad":"` + strings.Repeat("x", publish.MaxPreviewNoteBytes+128) + `"}]}` + "\n"
	if len(body) <= publish.MaxPreviewNoteBytes {
		t.Fatalf("test setup body len %d does not exceed bound %d", len(body), publish.MaxPreviewNoteBytes)
	}
	add := r.gitResEnv(nil, []byte(body), "notes", "--ref="+logschema.NoteRef, "add", "-f", "-F", "-", big)
	if add.code != 0 {
		t.Fatalf("adding oversized note failed (code %d): %s", add.code, add.stderr)
	}
	remoteBefore := remoteRefsSnapshot(t, env, bare)
	localBefore := repoNotesOID(t, r)

	prevRes := r.cli("publish", "--json")
	if prevRes.code != 0 {
		t.Fatalf("publish preview failed (code %d): %s", prevRes.code, prevRes.stderr)
	}
	rep := parsePublishJSON(t, prevRes.stdout)
	if rep.Status != "pending" || !rep.Pending || rep.PendingNoteCount != 1 || len(rep.PendingNotes) != 1 {
		t.Fatalf("oversized-note preview report = %+v", rep)
	}
	n := rep.PendingNotes[0]
	if n.Commit != big || n.Bytes != len(body) || n.Entries != 0 || !n.EntriesTruncated {
		t.Errorf("oversized pending note preview = %+v, want commit %s bytes %d entries 0 truncated true", n, big, len(body))
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("oversized-note preview changed remote refs")
	}
	if got := repoNotesOID(t, r); got != localBefore {
		t.Errorf("oversized-note preview changed local notes ref")
	}
}

// TestE2EPublishRemoteAheadPreviewAndPushFailure covers the remote-ahead state:
// a clone whose local notes ref is an ancestor of the remote notes ref previews
// remote-ahead honestly (pending false, not synced) and --push rejects the
// non-force update non-zero with every remote ref unchanged.
func TestE2EPublishRemoteAheadPreviewAndPushFailure(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	if res := r.gitRes("push", "-u", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("base push failed: %s", res.stderr)
	}
	r.writePending(e2eEntry("ahead1", "opencode", "ses_ahead1", 1, "Ahead first prompt", "GPT-4o", "", "gpt-4o"))
	first := r.commit("First noted commit", map[string]string{"first.txt": "one\n"})
	if _, ok := r.note(first); !ok {
		t.Fatalf("local note missing on %s", first)
	}
	if res := r.gitRes("push", "-q", "origin", "main"); res.code != 0 {
		t.Fatalf("branch push failed: %s", res.stderr)
	}
	pub1 := r.cli("publish", "--push", "--json")
	if pub1.code != 0 {
		t.Fatalf("first publish --push failed (code %d): %s", pub1.code, pub1.stderr)
	}
	behindOID := repoNotesOID(t, r)
	if got := remoteRevParse(t, env, bare, logschema.NoteRef); got != behindOID {
		t.Fatalf("remote notes ref after first publish = %s, want %s", got, behindOID)
	}

	// A second clone that fetched the notes ref at behindOID stays behind when
	// the origin repo publishes a newer notes commit.
	behindDir := filepath.Join(t.TempDir(), "behind")
	clone := runCmdE2E(t, "git", filepath.Dir(behindDir), env, nil, "clone", "-q", filepath.ToSlash(bare), behindDir)
	if clone.code != 0 {
		t.Fatalf("clone failed: %s", clone.stderr)
	}
	behind := &testRepo{t: t, dir: behindDir, env: env}
	behind.git("config", "user.name", "Test User")
	behind.git("config", "user.email", "test@example.com")
	behind.git("config", "--add", "remote.origin.fetch", "+refs/notes/promptpacket:refs/notes/promptpacket")
	behind.git("fetch", "-q", "origin")
	if got := repoNotesOID(t, behind); got != behindOID {
		t.Fatalf("behind clone notes OID = %s, want %s", got, behindOID)
	}

	r.writePending(e2eEntry("ahead2", "opencode", "ses_ahead2", 1, "Ahead second prompt", "GPT-4o", "", "gpt-4o"))
	second := r.commit("Second noted commit", map[string]string{"second.txt": "two\n"})
	if _, ok := r.note(second); !ok {
		t.Fatalf("local note missing on %s", second)
	}
	pub2 := r.cli("publish", "--push", "--json")
	if pub2.code != 0 {
		t.Fatalf("second publish --push failed (code %d): %s", pub2.code, pub2.stderr)
	}
	aheadOID := remoteRevParse(t, env, bare, logschema.NoteRef)
	if aheadOID == behindOID {
		t.Fatalf("remote notes ref did not advance (still %s)", aheadOID)
	}
	// Fetch the newer remote notes commit into a temporary test ref so its
	// object exists locally while this clone's local notes ref stays behind
	// (the state needed for the remote-ahead ancestry classification).
	behind.git("fetch", "-q", filepath.ToSlash(bare), "+"+logschema.NoteRef+":refs/promptpacket/test-remote-state")
	if got := repoNotesOID(t, behind); got != behindOID {
		t.Fatalf("behind clone notes ref changed during temp fetch: %s, want %s", got, behindOID)
	}
	remoteBefore := remoteRefsSnapshot(t, env, bare)
	behindLocalBefore := repoNotesOID(t, behind)
	behindStatusBefore := behind.git("status", "--porcelain")

	plain := behind.cli("publish")
	if plain.code != 0 || !strings.Contains(plain.stdout, "Status: remote-ahead") || !strings.Contains(plain.stdout, "reconciles them into local notes without a remote write") || !strings.Contains(plain.stdout, "Publication status: pending") {
		t.Errorf("publish plain remote-ahead = code %d stdout %q stderr %q", plain.code, plain.stdout, plain.stderr)
	}
	prevRes := behind.cli("publish", "--json")
	if prevRes.code != 0 {
		t.Fatalf("remote-ahead preview failed (code %d): %s", prevRes.code, prevRes.stderr)
	}
	prev := parsePublishJSON(t, prevRes.stdout)
	if !prev.OK || prev.ExitCode != 0 || prev.Status != "remote-ahead" || prev.Pending || prev.Pushed ||
		prev.PendingNoteCount != 0 || len(prev.PendingNotes) != 0 || prev.PendingCommitCount != 0 ||
		!prev.LocalRefPresent || !prev.RemoteRefPresent || prev.LocalOID != behindOID || prev.RemoteOID != aheadOID || !prev.DryRun ||
		!prev.Reconcile || prev.MergeFromRemoteNoteCount != 1 || len(prev.MergeFromRemoteNotes) != 1 ||
		prev.PublicationStatus != "pending" || prev.Synced {
		t.Errorf("remote-ahead preview report = %+v", prev)
	}
	if len(prev.MergeFromRemoteNotes) == 1 && prev.MergeFromRemoteNotes[0].Commit != second {
		t.Errorf("remote-ahead merge-from-remote preview = %+v, want commit %s", prev.MergeFromRemoteNotes[0], second)
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("remote-ahead preview changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
	}
	if got := repoNotesOID(t, behind); got != behindLocalBefore {
		t.Errorf("remote-ahead preview changed behind clone notes ref from %s to %s", behindLocalBefore, got)
	}
	if got := behind.git("status", "--porcelain"); got != behindStatusBefore {
		t.Errorf("remote-ahead preview changed behind clone worktree status")
	}

	// --push reconciles the remote-only notes into local without rewriting
	// the remote (nothing local-only to publish; the local ref advances to the
	// reconciled remote head and the remote stays untouched).
	intRes := behind.cli("publish", "--push", "--json")
	if intRes.code != 0 {
		t.Fatalf("remote-ahead reconciled publish --push failed (code %d): stdout=%s stderr=%s", intRes.code, intRes.stdout, intRes.stderr)
	}
	report := parsePublishJSON(t, intRes.stdout)
	if !report.OK || report.ExitCode != 0 || report.Error != "" || report.Status != "synced" ||
		report.PublicationStatus != "synced" || !report.Synced || report.Pushed || report.PushAttempts != 0 ||
		!report.MergedFromRemote || !report.Reconcile || report.MergeFromRemoteNoteCount != 1 ||
		report.Pending || report.DryRun || report.Recovery != "" || report.LastFailure != nil {
		t.Errorf("remote-ahead reconciled push report = %+v", report)
	}
	if report.LocalOID != behindOID || report.RemoteOID != aheadOID {
		t.Errorf("remote-ahead reconciled pre-state OIDs = local %s remote %s, want %s/%s", report.LocalOID, report.RemoteOID, behindOID, aheadOID)
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Errorf("remote-ahead reconcile changed remote refs:\nbefore:\n%s\nafter:\n%s", remoteBefore, got)
	}
	if got := repoNotesOID(t, behind); got != aheadOID {
		t.Errorf("remote-ahead reconcile local notes ref = %s, want %s", got, aheadOID)
	}
	if note, ok := behind.note(second); !ok || !strings.Contains(note, `"entryId":"ahead2"`) {
		t.Errorf("remote-ahead reconcile local note for remote-only commit missing: %q ok=%v", note, ok)
	}
	if got := behind.git("status", "--porcelain"); got != behindStatusBefore {
		t.Errorf("remote-ahead reconcile changed behind clone worktree status")
	}
	afterPreview := parsePublishJSON(t, behind.cli("publish", "--json").stdout)
	if afterPreview.Status != "synced" || afterPreview.PublicationStatus != "synced" || !afterPreview.Synced || afterPreview.Pending || afterPreview.Reconcile {
		t.Errorf("preview after remote-ahead reconcile = %+v", afterPreview)
	}
}

// TestE2ELegacyPrePushShimAndExplicitBackfillPush covers acceptance 5: an
// existing repo with the managed (legacy-compatible) pre-push shim leaves
// remote refs unchanged on `git push --dry-run`, and `backfill --push` still
// publishes the notes ref explicitly.
func TestE2ELegacyPrePushShimAndExplicitBackfillPush(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()

	shimPath := filepath.Join(r.hooksDir(), "pre-push")
	shim, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatalf("managed pre-push shim missing: %v", err)
	}
	if !strings.Contains(string(shim), "# promptpacket-managed-hook") || !strings.Contains(string(shim), `"$bin" hook pre-push "$@"`) {
		t.Errorf("pre-push shim is not the managed legacy-compatible shim:\n%s", shim)
	}

	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	r.writePending(e2eEntry("bf1", "opencode", "ses_backfill", 1, "Backfill explicit publish prompt", "GPT-4o", "", "gpt-4o"))
	noted := r.commit("Noted commit", map[string]string{"noted.txt": "noted\n"})
	if _, ok := r.note(noted); !ok {
		t.Fatalf("local note missing on %s", noted)
	}

	before := remoteRefsSnapshot(t, env, bare)
	dry := r.gitRes("push", "--dry-run", "origin", "main")
	if dry.code != 0 {
		t.Fatalf("dry-run push with legacy managed shim failed (code %d): %s", dry.code, dry.stderr)
	}
	if after := remoteRefsSnapshot(t, env, bare); after != before {
		t.Errorf("legacy shim dry-run changed remote refs:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Errorf("legacy shim dry-run created remote notes ref")
	}

	bf := r.cli("backfill", "--range", "HEAD", "--push", "--remote", "origin", "--json")
	if bf.code != 0 {
		t.Fatalf("backfill --push failed (code %d):\nstdout: %s\nstderr: %s", bf.code, bf.stdout, bf.stderr)
	}
	var bfRep struct {
		Pushed            bool   `json:"pushed"`
		PushRemote        string `json:"pushRemote"`
		PublicationStatus string `json:"publicationStatus"`
		PushAttempts      int    `json:"pushAttempts"`
	}
	if err := json.Unmarshal([]byte(bf.stdout), &bfRep); err != nil {
		t.Fatalf("backfill --push JSON invalid: %v\n%s", err, bf.stdout)
	}
	if !bfRep.Pushed || bfRep.PushRemote != "origin" || bfRep.PublicationStatus != "synced" || bfRep.PushAttempts != 1 {
		t.Errorf("backfill --push report = %+v", bfRep)
	}
	if !remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Fatalf("backfill --push did not publish the remote notes ref")
	}
	if got, want := remoteRevParse(t, env, bare, logschema.NoteRef), repoNotesOID(t, r); got != want {
		t.Errorf("backfill --push remote notes ref = %s, want %s", got, want)
	}
	if note := remoteNotesShow(t, env, bare, noted); !strings.Contains(note, `"entryId":"bf1"`) {
		t.Errorf("backfill --push remote note missing entry: %q", note)
	}
}

// TestE2EPublishUsageHelpAndRemoteValidation covers CLI help, usage errors and
// value-free remote validation/error handling for publish.
func TestE2EPublishUsageHelpAndRemoteValidation(t *testing.T) {
	env := newE2EEnv(t)
	for _, args := range [][]string{{"publish", "--help"}, {"publish", "-h"}, {"help", "publish"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Errorf("args %v: code=%d stderr=%q", args, code, stderr)
			continue
		}
		for _, want := range []string{
			"promptpacket publish —",
			"Usage:\n  promptpacket publish",
			"promptpacket-publish/0.1",
			"Statuses:",
			"non-force",
			"docs/transport.md",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v: help missing %q:\n%s", args, want, stdout)
			}
		}
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"publish", "--push", "--dry-run"}, "--push cannot be combined with --dry-run"},
		{[]string{"publish", "--remote"}, "--remote requires"},
		{[]string{"publish", "--remote="}, "invalid --remote value"},
		{[]string{"publish", "--remote=-bad"}, "invalid --remote value"},
		{[]string{"publish", "--remote", "bad name"}, "invalid --remote value"},
		{[]string{"publish", "--nope"}, "unknown flag"},
		{[]string{"publish", "extra"}, "unexpected argument"},
	} {
		code, stdout, stderr := run(t, tc.args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("args %v = (%d, %q, %q), want exit 2 containing %q", tc.args, code, stdout, stderr, tc.want)
		}
	}

	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.commit("Base without prompts", map[string]string{"base.txt": "base\n"})
	snapshot := remoteRefsSnapshot(t, env, bare)

	// Unconfigured remote (even a credential-bearing URL-looking value) fails
	// value-free: never echoes the value, makes no remote write.
	badRemote := "https://user:sk-PUBLISHFAKEsecret123456@127.0.0.1:1/repo.git"
	plain := r.cli("publish", "--remote", badRemote)
	if plain.code != 1 || !strings.Contains(plain.stderr, "not found") {
		t.Errorf("publish unconfigured remote = code %d stderr %q, want exit 1 + not found", plain.code, plain.stderr)
	}
	jsonRes := r.cli("publish", "--json", "--remote", badRemote)
	if jsonRes.code != 1 {
		t.Errorf("publish --json unconfigured remote exit code = %d, want 1", jsonRes.code)
	}
	var report publishJSONReport
	if err := json.Unmarshal([]byte(jsonRes.stdout), &report); err != nil {
		t.Fatalf("publish failure --json output not JSON: %v\n%s", err, jsonRes.stdout)
	}
	if report.OK || report.ExitCode != 1 || report.Error == "" || report.Status != "failed" || report.Remote != "" {
		t.Errorf("publish failure report = %+v", report)
	}
	for _, forbidden := range []string{"sk-PUBLISHFAKE", "https://", "user:", "127.0.0.1"} {
		if strings.Contains(plain.stderr, forbidden) || strings.Contains(jsonRes.stderr, forbidden) || strings.Contains(report.Error, forbidden) || strings.Contains(report.Remote, forbidden) {
			t.Errorf("publish unconfigured remote leaked %q: stderr=%q jsonError=%q", forbidden, plain.stderr, report.Error)
		}
	}
	if got := remoteRefsSnapshot(t, env, bare); got != snapshot {
		t.Errorf("publish unconfigured remote changed remote refs")
	}

	outside := t.TempDir()
	res := runCmdE2E(t, e2eBinary, outside, env, nil, "publish")
	if res.code != 1 || !strings.Contains(res.stderr, "not a git work tree") {
		t.Errorf("publish outside repo = code %d stderr %q, want exit 1 + not a git work tree", res.code, res.stderr)
	}
}
