package backfill

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/extract"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

type fixedProvider struct {
	sessions []capture.CapturedSession
}

func (p fixedProvider) Name() string { return capture.SourceCopilot }
func (p fixedProvider) Capture(context.Context, capture.ProviderOptions) (capture.ProviderResult, error) {
	return capture.ProviderResult{
		Sessions: p.sessions,
		Info:     capture.ProviderInfo{Source: capture.SourceCopilot, Present: true},
	}, nil
}
func (p fixedProvider) Inspect(context.Context, capture.ProviderOptions) (capture.ProviderInspection, error) {
	return capture.ProviderInspection{Source: capture.SourceCopilot, Present: true}, nil
}

func testGit(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func testCommit(t *testing.T, dir, file, content, message string, when time.Time) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, nil, "add", file)
	date := when.UTC().Format(time.RFC3339)
	env := []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
	testGit(t, dir, env, "-c", "user.name=Backfill Test", "-c", "user.email=backfill@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
	return testGit(t, dir, nil, "rev-parse", "HEAD")
}

func newBackfillRepo(t *testing.T) (gitutil.Repo, string, string, time.Time) {
	t.Helper()
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	testCommit(t, dir, "base.txt", "base\n", "Base commit", base)
	testGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	shaA := testCommit(t, dir, "a.txt", "a\n", "First feature commit", base.Add(time.Minute))
	shaB := testCommit(t, dir, "b.txt", "b\n", "Second feature commit", base.Add(2*time.Minute))
	return gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}, shaA, shaB, base
}

func entriesForTest(base time.Time, rawSecret string) []capture.CapturedSession {
	dir := ""
	return []capture.CapturedSession{{
		Source:         capture.SourceCopilot,
		ConversationID: "session-1",
		WorkspaceRoots: []string{dir},
		Direct:         true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "entry-1", Sequence: 1, Timestamp: base.Add(10 * time.Second), Prompt: "First prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "entry-2", Sequence: 2, Timestamp: base.Add(50 * time.Second), Prompt: "Second prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "entry-3", Sequence: 3, Timestamp: base.Add(70 * time.Second), Prompt: "Third prompt with " + rawSecret, Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "entry-4", Sequence: 4, Timestamp: base.Add(115 * time.Second), Prompt: "Fourth prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}
}

func TestRunBackfillsNotesRedactsAndUpdatesWatermark(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	secret := "sk-BACKFILLsyntheticSecret123456"
	provider := fixedProvider{sessions: entriesForTest(base, secret)}
	opts := Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	}
	// Dry run plans without writing notes or the watermark.
	opts.DryRun = true
	dry, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if dry.CommitsAttached != 2 || dry.EntriesAttached != 4 || len(dry.Attachments) != 2 {
		t.Fatalf("dry result = %+v", dry)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, shaA); exists {
		t.Fatalf("dry run wrote a note")
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Fatalf("dry run wrote a watermark")
	}

	opts.DryRun = false
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if res.CommitsAttached != 2 || res.EntriesAttached != 4 || res.DryRun {
		t.Fatalf("result = %+v", res)
	}
	for _, sha := range []string{shaA, shaB} {
		body, exists, err := repo.ReadNote(logschema.NoteRef, sha)
		if err != nil || !exists {
			t.Fatalf("note for %s exists=%v err=%v", sha, exists, err)
		}
		if strings.Contains(string(body), secret) {
			t.Fatalf("note for %s leaked raw secret: %s", sha, body)
		}
		if sha == shaB && !strings.Contains(string(body), "[REDACTED:") {
			t.Fatalf("note for %s missing redaction placeholder: %s", sha, body)
		}
	}
	extracted, err := extract.ForRange(repo, "main..HEAD")
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if extracted.State != extract.StatePresent || len(extracted.Entries) != 4 {
		t.Fatalf("extract = state %q entries %d", extracted.State, len(extracted.Entries))
	}
	// Commit messages and hashes are unchanged by note-only backfill.
	if msg := testGit(t, repo.Root, nil, "log", "-1", "--format=%B", shaB); strings.Contains(msg, "PromptPacket-") {
		t.Errorf("backfill rewrote commit message with trailer: %q", msg)
	}
	wm, exists, wmErr := capture.LoadWatermark(repo.GitDir)
	if wmErr != nil || !exists {
		t.Fatalf("watermark exists=%v err=%v", exists, wmErr)
	}
	if got := wm.Conversations["copilot/session-1"]; got.LastEntryID != "entry-4" || got.LastSequence != 4 {
		t.Errorf("watermark state = %+v", got)
	}

	// Idempotent: a second run leaves existing notes alone.
	res2, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("second backfill: %v", err)
	}
	if res2.EntriesAttached != 0 || res2.CommitsAlreadyLogged != 2 || len(res2.Attachments) != 0 {
		t.Errorf("second run = %+v", res2)
	}
}

func TestRunBackfillsRedactedReasoningTail(t *testing.T) {
	repo, shaA, _, base := newBackfillRepo(t)
	secret := "sk-REASONINGsyntheticSecret123456"
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-reason", Direct: true,
		Prompts: []capture.PromptRecord{{
			Source: capture.SourceCopilot, ConversationID: "session-reason", EntryID: "turn-0", Sequence: 1,
			Timestamp: base.Add(10 * time.Second), Prompt: "Prompt with reasoning", Model: "gpt-6-luna",
			Reasoning: "lead reasoning " + secret + " final reasoning tail marker", PromptOrigin: capture.PromptOriginHuman,
		}},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		ReasoningTailLength: 80, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill reasoning: %v", err)
	}
	if res.EntriesAttached != 1 {
		t.Fatalf("result = %+v", res)
	}
	body, exists, err := repo.ReadNote(logschema.NoteRef, shaA)
	if err != nil || !exists {
		t.Fatalf("note exists=%v err=%v", exists, err)
	}
	entries, perr := logschema.ParseStream(body)
	if perr != nil || len(entries) != 1 {
		t.Fatalf("note entries = %+v err=%v", entries, perr)
	}
	tail := entries[0].ReasoningTail
	if tail == "" || len([]rune(tail)) > 80 || strings.Contains(tail, secret) || !strings.Contains(tail, "[REDACTED:") || !strings.Contains(tail, "final reasoning tail marker") {
		t.Errorf("reasoningTail = %q", tail)
	}
}

func TestRunSkipsExistingNoteAndRespectsExclusions(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	testGit(t, repo.Root, nil, "config", "--local", "--add", "promptpacket.excludeConversation", "copilot/excluded-session")
	provider := fixedProvider{sessions: []capture.CapturedSession{
		{
			Source: capture.SourceCopilot, ConversationID: "session-1", Direct: true,
			Prompts: []capture.PromptRecord{
				{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "kept-a", Sequence: 1, Timestamp: base.Add(10 * time.Second), Prompt: "Kept for A", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
				{Source: capture.SourceCopilot, ConversationID: "excluded-session", EntryID: "excluded-b", Sequence: 1, Timestamp: base.Add(70 * time.Second), Prompt: "Excluded prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
				{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "kept-b", Sequence: 2, Timestamp: base.Add(80 * time.Second), Prompt: "Kept for B", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			},
		},
	}}
	existing := []byte(`{"entries":[]}` + "\n")
	if err := repo.WriteNote(logschema.NoteRef, shaA, existing); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if res.CommitsAlreadyLogged != 1 || res.CommitsAttached != 1 || res.EntriesAttached != 1 {
		t.Fatalf("result = %+v", res)
	}
	bodyA, _, _ := repo.ReadNote(logschema.NoteRef, shaA)
	if string(bodyA) != string(existing) {
		t.Errorf("existing note overwritten: %q", bodyA)
	}
	bodyB, _, _ := repo.ReadNote(logschema.NoteRef, shaB)
	entriesB, perr := logschema.ParseStream(bodyB)
	if perr != nil || len(entriesB) != 1 || entriesB[0].EntryID != "kept-b" {
		t.Errorf("note B entries = %+v err=%v", entriesB, perr)
	}
	if res.EntriesSkipped != 2 {
		t.Errorf("skipped = %d, want 2 (existing-note bucket + excluded)", res.EntriesSkipped)
	}
}

func TestRunDoesNotAdvanceWatermarkPastFuturePrompt(t *testing.T) {
	repo, shaA, _, base := newBackfillRepo(t)
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-1", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "in-range", Sequence: 1, Timestamp: base.Add(10 * time.Second), Prompt: "In range prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "after-head", Sequence: 2, Timestamp: base.Add(5 * time.Minute), Prompt: "After head prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if res.EntriesAttached != 1 || res.EntriesSkipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if body, exists, _ := repo.ReadNote(logschema.NoteRef, shaA); !exists || !strings.Contains(string(body), "In range prompt") {
		t.Errorf("note A = %s exists=%v", body, exists)
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("watermark advanced even though a scanned prompt was newer than the range end")
	}
}

func TestRunDoesNotAdvanceWatermarkWhenEntriesSkipped(t *testing.T) {
	repo, shaA, _, base := newBackfillRepo(t)
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-1", Direct: true,
		Prompts: []capture.PromptRecord{
			// Older than the range base (main): skipped, not attached.
			{Source: capture.SourceCopilot, ConversationID: "session-1", EntryID: "pre-range", Sequence: 1, Timestamp: base.Add(-10 * time.Second), Prompt: "Pre-range prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if res.EntriesAttached != 0 || res.EntriesSkipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, shaA); exists {
		t.Errorf("unexpected note on commit A")
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("watermark advanced even though the scanned entry was skipped")
	}
}

func TestRunPushPublishesNotesRef(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	testGit(t, filepath.Dir(remote), nil, "init", "-q", "--bare", remote)
	testGit(t, repo.Root, nil, "remote", "add", "origin", remote)
	testGit(t, repo.Root, nil, "push", "-q", "origin", "main", "feature")
	provider := fixedProvider{sessions: entriesForTest(base, "sk-BACKFILLsyntheticSecret123456")}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, Push: true, Remote: "origin",
	})
	if err != nil {
		t.Fatalf("backfill push: %v", err)
	}
	if !res.Pushed || res.PushRemote != "origin" || res.CommitsAttached != 2 {
		t.Fatalf("result = %+v", res)
	}
	listed := testGit(t, repo.Root, nil, "--git-dir", remote, "notes", "--ref", logschema.NoteRef, "list")
	for _, sha := range []string{shaA, shaB} {
		if !strings.Contains(listed, sha) {
			t.Errorf("remote notes missing %s: %q", sha, listed)
		}
	}
}
