package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/transport"
)

// newSiblingRepo initializes a repository at an explicit path so two repos can
// live side by side in one workspace directory.
func newSiblingRepo(t *testing.T, env []string, dir string) *testRepo {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &testRepo{t: t, dir: dir, env: env}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "Test User")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "commit.gpgsign", "false")
	return r
}

func remoteNoteCommits(t *testing.T, env []string, remote string) []string {
	t.Helper()
	res := runCmdE2E(t, "git", filepath.Dir(remote), env, nil, "--git-dir", remote, "notes", "--ref="+logschema.NoteRef, "list")
	if res.code != 0 {
		t.Fatalf("list remote notes in %s failed (code %d): %s", remote, res.code, res.stderr)
	}
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	if strings.TrimSpace(res.stdout) == "" {
		return nil
	}
	commits := make([]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 && len(fields[1]) >= 40 {
			commits = append(commits, fields[1][:40])
		}
	}
	return commits
}

// TestE2EMultiRepoWorkspaceIsolation runs two fully initialized sibling repos
// in one workspace directory and verifies local settings, hooks, pending
// spools, notes refs, explicit publish, extraction and review tables stay
// isolated per repository.
func TestE2EMultiRepoWorkspaceIsolation(t *testing.T) {
	env := newE2EEnv(t)
	workspace := t.TempDir()
	repoA := newSiblingRepo(t, env, filepath.Join(workspace, "basic-bio-page"))
	repoB := newSiblingRepo(t, env, filepath.Join(workspace, "second-bio-page"))

	remoteA := repoA.addBareRemote("origin")
	remoteB := repoB.addBareRemote("origin")
	repoA.initWired()
	repoB.initWired()

	// Local setting only in repo A: the shared conversation must be skipped
	// and dropped here while repo B still attaches it.
	repoA.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_workspace_shared")

	baseA := repoA.commit("Base commit A", map[string]string{"base-a.txt": "a\n"})
	baseB := repoB.commit("Base commit B", map[string]string{"base-b.txt": "b\n"})

	const promptA = "Synthetic repo A prompt for workspace isolation"
	const promptB = "Synthetic repo B prompt for workspace isolation"
	const promptShared = "Synthetic shared workspace prompt"
	shared := branchEntry("workspace-shared-entry", "opencode", "ses_workspace_shared", 1, promptShared, auditTimestamp(-time.Hour))
	keepA := branchEntry("repo-a-entry", "opencode", "ses_repo_a", 1, promptA, auditTimestamp(-time.Hour))
	keepB := branchEntry("repo-b-entry", "opencode", "ses_repo_b", 1, promptB, auditTimestamp(-time.Hour))

	repoA.writePending(shared, keepA)
	repoB.writePending(shared, keepB)

	shaA, resA := repoA.commitRes("Repo A feature commit", map[string]string{"feature-a.txt": "a\n"})
	if resA.code != 0 {
		t.Fatalf("repo A commit failed (code %d): %s", resA.code, resA.stderr)
	}
	shaB, resB := repoB.commitRes("Repo B feature commit", map[string]string{"feature-b.txt": "b\n"})
	if resB.code != 0 {
		t.Fatalf("repo B commit failed (code %d): %s", resB.code, resB.stderr)
	}
	if shaA == shaB {
		t.Fatalf("sibling commits unexpectedly have the same SHA %s", shaA)
	}

	if !strings.Contains(resA.stderr, "skipped 1 pending entries") || !strings.Contains(resA.stderr, "opencode/ses_workspace_shared") {
		t.Errorf("repo A missing excluded-conversation warning:\n%s", resA.stderr)
	}
	if strings.Contains(resB.stderr, "skipped") || strings.Contains(resB.stderr, "ses_workspace_shared") {
		t.Errorf("repo B unexpectedly skipped the conversation not excluded there:\n%s", resB.stderr)
	}

	entriesA := parseNoteEntries(t, repoA, shaA)
	if len(entriesA) != 1 || entriesA[0].EntryID != "repo-a-entry" || entriesA[0].Prompt != promptA {
		t.Errorf("repo A note entries = %+v, want only repo-a-entry", entriesA)
	}
	entriesB := parseNoteEntries(t, repoB, shaB)
	byID := entriesByID(t, entriesB)
	if len(entriesB) != 2 || byID["workspace-shared-entry"].EntryID == "" || byID["repo-b-entry"].EntryID == "" {
		t.Errorf("repo B note entries = %+v, want shared and repo-b-entry", entriesB)
	}
	if _, leaked := entriesByID(t, entriesB)["repo-a-entry"]; leaked {
		t.Errorf("repo A entry leaked into repo B note")
	}
	if repoA.pendingExists() || repoB.pendingExists() {
		t.Errorf("pending spool remained (repoA=%v repoB=%v)", repoA.pendingExists(), repoB.pendingExists())
	}

	// Branch pushes no longer publish notes implicitly (the pre-push hook is
	// offline); explicit publish publishes each repo's notes ref to its own
	// bare remote only.
	pushA := repoA.gitRes("push", "-q", "origin", "main")
	if pushA.code != 0 {
		t.Fatalf("repo A push failed (code %d): %s", pushA.code, pushA.stderr)
	}
	pushB := repoB.gitRes("push", "-q", "origin", "main")
	if pushB.code != 0 {
		t.Fatalf("repo B push failed (code %d): %s", pushB.code, pushB.stderr)
	}
	if notes := remoteNoteCommits(t, env, remoteA); len(notes) != 0 {
		t.Errorf("remote A notes = %v after normal branch push, want none (no implicit publication)", notes)
	}
	if notes := remoteNoteCommits(t, env, remoteB); len(notes) != 0 {
		t.Errorf("remote B notes = %v after normal branch push, want none (no implicit publication)", notes)
	}
	for label, repo := range map[string]*testRepo{"A": repoA, "B": repoB} {
		pub := repo.cli("publish", "--push")
		if pub.code != 0 {
			t.Fatalf("repo %s explicit publish failed (code %d): %s", label, pub.code, pub.stderr)
		}
	}

	notesInA := remoteNoteCommits(t, env, remoteA)
	if len(notesInA) != 1 || notesInA[0] != shaA {
		t.Errorf("remote A notes = %v, want only %s", notesInA, shaA)
	}
	notesInB := remoteNoteCommits(t, env, remoteB)
	if len(notesInB) != 1 || notesInB[0] != shaB {
		t.Errorf("remote B notes = %v, want only %s", notesInB, shaB)
	}

	// Extraction and review-table in each repo see only its own entries.
	extractRepo := func(r *testRepo, base, sha, wantID, wantPrompt, forbiddenPrompt string) {
		t.Helper()
		res := r.cli("extract", base+".."+sha)
		if res.code != 0 {
			t.Fatalf("extract in %s failed (code %d): %s", r.dir, res.code, res.stderr)
		}
		var got struct {
			State   string            `json:"state"`
			Commits []string          `json:"commits"`
			Entries []logschema.Entry `json:"entries"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &got); err != nil {
			t.Fatalf("extract JSON in %s: %v\n%s", r.dir, err, res.stdout)
		}
		if got.State != "present" || len(got.Commits) != 1 || got.Commits[0] != sha {
			t.Errorf("extract metadata in %s = %+v", r.dir, got)
		}
		for _, e := range got.Entries {
			if e.EntryID == wantID && e.Prompt == wantPrompt {
				continue
			}
			if e.Prompt == forbiddenPrompt || strings.HasPrefix(e.EntryID, "repo-") && e.EntryID != wantID {
				t.Errorf("sibling entry leaked into extraction in %s: %+v", r.dir, e)
			}
		}
		found := false
		for _, e := range got.Entries {
			if e.EntryID == wantID && e.Prompt == wantPrompt {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("extraction in %s missing %s: %+v", r.dir, wantID, got.Entries)
		}
		table := r.cli("review-table", sha)
		if table.code != 0 {
			t.Fatalf("review-table in %s failed (code %d): %s", r.dir, table.code, table.stderr)
		}
		if !strings.Contains(table.stdout, wantPrompt) {
			t.Errorf("review-table in %s missing own prompt %q:\n%s", r.dir, wantPrompt, table.stdout)
		}
		if strings.Contains(table.stdout, forbiddenPrompt) {
			t.Errorf("review-table in %s contains sibling prompt %q:\n%s", r.dir, forbiddenPrompt, table.stdout)
		}
	}
	extractRepo(repoA, baseA, shaA, "repo-a-entry", promptA, promptB)
	extractRepo(repoB, baseB, shaB, "repo-b-entry", promptB, promptA)
}
