package backfill

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/extract"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/redaction"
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

func TestRunBackfillsDefaultReasoningTailLength2000WordBoundary(t *testing.T) {
	repo, shaA, _, base := newBackfillRepo(t)
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-default-tail", Direct: true,
		Prompts: []capture.PromptRecord{{
			Source: capture.SourceCopilot, ConversationID: "session-default-tail", EntryID: "turn-0", Sequence: 1,
			Timestamp: base.Add(10 * time.Second), Prompt: "Prompt with long reasoning", Model: "gpt-6-luna",
			Reasoning: strings.Repeat("alpha ", 400), PromptOrigin: capture.PromptOriginHuman,
		}},
	}}}
	defaultLength := config.DefaultInt(config.SettingReasoningTailLength)
	if defaultLength != 2000 {
		t.Fatalf("default reasoningTailLength = %d, want 2000", defaultLength)
	}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		ReasoningTailLength: defaultLength, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill default reasoning length: %v", err)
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
	wantTail := strings.Repeat("alpha ", 333)
	if entries[0].ReasoningTail != wantTail {
		t.Errorf("backfilled default reasoningTail = %d runes, want 1998-rune word-boundary tail", len([]rune(entries[0].ReasoningTail)))
	}
	if len([]rune(entries[0].ReasoningTail)) > defaultLength {
		t.Errorf("backfilled reasoningTail runes = %d, exceeds default 2000", len([]rune(entries[0].ReasoningTail)))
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

func TestRunDefensiveRedactionWithCustomRulesAndExistingNotePreserved(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	custom := "INTERNALTOKEN_ABCDEFGH1234"
	rulesBody := fmt.Sprintf(`{"schemaVersion":%q,"rules":[{"id":"internal-token","pattern":"INTERNALTOKEN_[A-Za-z0-9]{8,}","type":"token"}]}`, redaction.RulesSchemaVersion)
	set, err := redaction.ParseRulesBytes([]byte(rulesBody))
	if err != nil {
		t.Fatalf("parse custom rules: %v", err)
	}
	existing := []byte(`{"entries":[]}` + "\n")
	if err := repo.WriteNote(logschema.NoteRef, shaA, existing); err != nil {
		t.Fatal(err)
	}
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-rules", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-rules", EntryID: "a", Sequence: 1, Timestamp: base.Add(10 * time.Second), Prompt: "Prompt in SHA A with " + custom, Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-rules", EntryID: "b", Sequence: 2, Timestamp: base.Add(70 * time.Second), Prompt: "Prompt in SHA B with " + custom, Model: "gpt-6-luna", Reasoning: "reasoning in SHA B with " + custom, PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		ReasoningTailLength: 120, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
		RuleSets: []*redaction.RuleSet{set},
	})
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if res.CommitsAlreadyLogged != 1 || res.CommitsAttached != 1 || res.EntriesAttached != 1 || res.EntriesSkipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	bodyA, _, _ := repo.ReadNote(logschema.NoteRef, shaA)
	if string(bodyA) != string(existing) {
		t.Errorf("existing note overwritten: %q", bodyA)
	}
	bodyB, _, _ := repo.ReadNote(logschema.NoteRef, shaB)
	if strings.Contains(string(bodyB), custom) {
		t.Errorf("backfilled note leaked custom-rule secret: %s", bodyB)
	}
	if !strings.Contains(string(bodyB), "[REDACTED:") {
		t.Errorf("backfilled note missing custom-rule placeholder: %s", bodyB)
	}
	entries, perr := logschema.ParseStream(bodyB)
	if perr != nil || len(entries) != 1 {
		t.Fatalf("note B entries = %+v err=%v", entries, perr)
	}
	if strings.Contains(entries[0].ReasoningTail, custom) || !strings.Contains(entries[0].ReasoningTail, "[REDACTED:") {
		t.Errorf("reasoning tail not redacted with custom rule: %q", entries[0].ReasoningTail)
	}
}

func TestRunSkipsMergeCommitAndCarriesPromptsToNextOrdinaryCommit(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	baseSHA := testCommit(t, dir, "base.txt", "base\n", "Base", base)
	testGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	testCommit(t, dir, "f.txt", "f\n", "Feature commit", base.Add(10*time.Second))
	testGit(t, dir, nil, "checkout", "-q", "main")
	testCommit(t, dir, "m.txt", "m\n", "Main commit", base.Add(20*time.Second))
	mergeEnv := []string{
		"GIT_AUTHOR_DATE=" + base.Add(30*time.Second).Format(time.RFC3339),
		"GIT_COMMITTER_DATE=" + base.Add(30*time.Second).Format(time.RFC3339),
	}
	testGit(t, dir, mergeEnv, "merge", "-q", "--no-ff", "-m", "Merge feature", "feature")
	mergeSHA := testGit(t, dir, nil, "rev-parse", "HEAD")
	afterSHA := testCommit(t, dir, "after.txt", "after\n", "After merge", base.Add(40*time.Second))
	repo := gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-merge", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-merge", EntryID: "m1", Sequence: 1, Timestamp: base.Add(25 * time.Second), Prompt: "Prompt between main and merge", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: baseSHA + "..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill merge: %v", err)
	}
	if res.CommitsAttached != 1 || res.EntriesAttached != 1 || res.Attachments[0].Commit != afterSHA {
		t.Fatalf("result = %+v (merge %s after %s)", res, mergeSHA, afterSHA)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, mergeSHA); exists {
		t.Errorf("merge commit unexpectedly got a note")
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, afterSHA); !exists {
		t.Errorf("ordinary commit after merge did not receive the carried prompt")
	}
}

func TestRunRootCommitHasNoLowerBoundAndSingleCommitUsesParentBound(t *testing.T) {
	// Root commit: no parent => no lower time bound, so an older prompt is eligible.
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	rootSHA := testCommit(t, dir, "root.txt", "root\n", "Root", base.Add(time.Hour))
	repo := gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-root", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-root", EntryID: "r1", Sequence: 1, Timestamp: base, Prompt: "Root prompt before commit", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill root: %v", err)
	}
	if res.CommitsAttached != 1 || res.EntriesAttached != 1 {
		t.Fatalf("root result = %+v", res)
	}
	if body, exists, _ := repo.ReadNote(logschema.NoteRef, rootSHA); !exists || !strings.Contains(string(body), "Root prompt before commit") {
		t.Errorf("root note = %s exists=%v", body, exists)
	}

	// Single commit with a parent: parent commit time is the lower bound.
	repo2, shaA, shaB, base2 := newBackfillRepo(t)
	provider2 := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-single", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-single", EntryID: "pre", Sequence: 1, Timestamp: base2.Add(30 * time.Second), Prompt: "Before parent bound", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
			{Source: capture.SourceCopilot, ConversationID: "session-single", EntryID: "in", Sequence: 2, Timestamp: base2.Add(90 * time.Second), Prompt: "Inside parent-to-HEAD window", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res2, err := Run(context.Background(), Options{
		Repo: repo2, CommonGitDir: repo2.GitDir, Range: "HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider2},
	})
	if err != nil {
		t.Fatalf("backfill single commit: %v", err)
	}
	if res2.CommitsAttached != 1 || res2.EntriesAttached != 1 || res2.EntriesSkipped != 1 {
		t.Fatalf("single commit result = %+v", res2)
	}
	if _, exists, _ := repo2.ReadNote(logschema.NoteRef, shaA); exists {
		t.Errorf("parent commit should not receive note on --range HEAD")
	}
	bodyB, existsB, _ := repo2.ReadNote(logschema.NoteRef, shaB)
	if !existsB || !strings.Contains(string(bodyB), "Inside parent-to-HEAD window") || strings.Contains(string(bodyB), "Before parent bound") {
		t.Errorf("HEAD note = %s exists=%v", bodyB, existsB)
	}
}

func TestRunShallowMissingParentFailsLoudly(t *testing.T) {
	src := t.TempDir()
	testGit(t, src, nil, "init", "-q", "-b", "main")
	testGit(t, src, nil, "config", "user.name", "Backfill Test")
	testGit(t, src, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	testCommit(t, src, "a.txt", "a\n", "One", base)
	testCommit(t, src, "b.txt", "b\n", "Two", base.Add(time.Minute))
	url := "file://" + filepath.ToSlash(src)
	if runtime.GOOS == "windows" {
		url = "file:///" + filepath.ToSlash(src)
	}
	cloneDir := filepath.Join(t.TempDir(), "shallow-clone")
	testGit(t, filepath.Dir(cloneDir), nil, "-c", "protocol.file.allow=always", "clone", "-q", "--depth", "1", url, cloneDir)
	repo := gitutil.Repo{Root: cloneDir, GitDir: filepath.Join(cloneDir, ".git")}
	provider := fixedProvider{}
	_, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err == nil {
		t.Fatal("shallow clone with missing parent unexpectedly succeeded with an unbounded window")
	}
	if !strings.Contains(err.Error(), "could not read parent commit time") {
		t.Errorf("error = %q, want value-free missing-parent diagnostic", err.Error())
	}
	if strings.Contains(err.Error(), src) || strings.Contains(err.Error(), cloneDir) {
		t.Errorf("error leaked paths: %q", err.Error())
	}
}

func TestRunSkipsStaleEntries(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-5 * 24 * time.Hour).Truncate(time.Second)
	testCommit(t, dir, "base.txt", "base\n", "Base", base)
	testGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	featureSHA := testCommit(t, dir, "f.txt", "f\n", "Feature far later", base.Add(72*time.Hour))
	repo := gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-stale", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-stale", EntryID: "s1", Sequence: 1, Timestamp: base.Add(24 * time.Hour), Prompt: "Stale prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 1,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill stale: %v", err)
	}
	if res.EntriesAttached != 0 || res.EntriesSkipped != 1 || res.CommitsAttached != 0 {
		t.Fatalf("stale result = %+v", res)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, featureSHA); exists {
		t.Errorf("stale prompt attached unexpectedly")
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("watermark advanced despite stale skip")
	}
}

func staleBackfillRepo(t *testing.T) (gitutil.Repo, string, time.Time) {
	t.Helper()
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-5 * 24 * time.Hour).Truncate(time.Second)
	testCommit(t, dir, "base.txt", "base\n", "Base", base)
	testGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	featureSHA := testCommit(t, dir, "f.txt", "f\n", "Feature far later", base.Add(72*time.Hour))
	return gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}, featureSHA, base
}

func staleBackfillProvider(base time.Time) fixedProvider {
	return fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-stale", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-stale", EntryID: "s1", Sequence: 1, Timestamp: base.Add(24 * time.Hour), Prompt: "Stale prompt", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
}

func TestRunBranchBaseTargetingResolvesBaseToBranch(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	provider := fixedProvider{sessions: entriesForTest(base, "sk-BACKFILLsyntheticSecret123456")}
	opts := Options{
		Repo: repo, CommonGitDir: repo.GitDir, Branch: "feature", Base: "main", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, DryRun: true,
	}
	dry, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("branch/base dry run: %v", err)
	}
	if dry.Range != "main..feature" || !dry.DryRun || dry.CommitsAttached != 2 || dry.EntriesAttached != 4 || len(dry.Attachments) != 2 {
		t.Fatalf("dry result = %+v", dry)
	}
	opts.DryRun = false
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("branch/base backfill: %v", err)
	}
	if res.Range != "main..feature" || res.CommitsAttached != 2 || res.EntriesAttached != 4 {
		t.Fatalf("result = %+v", res)
	}
	for _, sha := range []string{shaA, shaB} {
		if _, exists, rerr := repo.ReadNote(logschema.NoteRef, sha); rerr != nil || !exists {
			t.Errorf("note for %s exists=%v err=%v", sha, exists, rerr)
		}
	}
}

func TestRunBranchBaseValidationErrorsAreValueFree(t *testing.T) {
	repo, _, _, _ := newBackfillRepo(t)
	cases := []struct {
		name      string
		opts      Options
		want      string
		forbidden []string
	}{
		{name: "branch without base", opts: Options{Branch: "feature"}, want: "--branch requires --base"},
		{name: "base without branch", opts: Options{Base: "main"}, want: "--base requires --branch"},
		{name: "range and branch conflict", opts: Options{Range: "main..HEAD", Branch: "feature", Base: "main"}, want: "--branch cannot be combined with --range", forbidden: []string{"main..HEAD", "feature"}},
		{name: "range and base conflict", opts: Options{Range: "main..HEAD", Base: "main"}, want: "--base cannot be combined with --range", forbidden: []string{"main..HEAD"}},
		{name: "invalid branch whitespace", opts: Options{Branch: "bad branch", Base: "main"}, want: "--branch must be a non-empty", forbidden: []string{"bad branch"}},
		{name: "option-like branch", opts: Options{Branch: "-feature", Base: "main"}, want: "--branch must be a non-empty", forbidden: []string{"-feature"}},
		{name: "invalid branch revision syntax", opts: Options{Branch: "feature~1", Base: "main"}, want: "--branch must be a non-empty", forbidden: []string{"feature~1"}},
		{name: "invalid base", opts: Options{Branch: "feature", Base: "main^"}, want: "--base must be a non-empty", forbidden: []string{"main^"}},
		{name: "invalid base dots", opts: Options{Branch: "feature", Base: "main..other"}, want: "--base must be a non-empty", forbidden: []string{"main..other"}},
		{name: "padded branch", opts: Options{Branch: " feature", Base: "main"}, want: "--branch must be a non-empty", forbidden: []string{"feature"}},
		{name: "padded base", opts: Options{Branch: "feature", Base: "main "}, want: "--base must be a non-empty", forbidden: []string{"main"}},
		{name: "nonexistent branch", opts: Options{Branch: "no-such-branch", Base: "main"}, want: "invalid commit range", forbidden: []string{"no-such-branch"}},
	}
	for _, tc := range cases {
		tc.opts.Repo = repo
		tc.opts.CommonGitDir = repo.GitDir
		tc.opts.StaleWindowDays = 30
		res, err := Run(context.Background(), tc.opts)
		if err == nil {
			t.Fatalf("%s: expected error", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %q, want %q", tc.name, err.Error(), tc.want)
		}
		if len(res.Warnings) != 0 {
			t.Errorf("%s: unexpected warnings on failed run: %v", tc.name, res.Warnings)
		}
		for _, forbidden := range tc.forbidden {
			if strings.Contains(err.Error(), forbidden) {
				t.Errorf("%s: error echoed %q: %q", tc.name, forbidden, err.Error())
			}
		}
	}
	// A failed target resolution must not emit the --include-stale bypass
	// warning before the error.
	failed, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Branch: "no-such-branch", Base: "main",
		StaleWindowDays: 30, IncludeStale: true,
	})
	if err == nil || !strings.Contains(err.Error(), "invalid commit range") {
		t.Fatalf("failed include-stale resolution err = %v, want invalid commit range", err)
	}
	if !failed.IncludeStale || len(failed.Warnings) != 0 {
		t.Errorf("failed include-stale resolution = %+v, want no warnings before error", failed)
	}
}

func TestValidateTargetRefAcceptsRefsAndRejectsInvalidValues(t *testing.T) {
	for _, ok := range []string{"HEAD", "main", "feature/foo", "refs/heads/main", "origin/main", "v1.2.3", "release-1.0"} {
		if err := ValidateTargetRef(ok, "--branch"); err != nil {
			t.Errorf("ValidateTargetRef(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "   ", "-feature", "--base", "bad name", "a..b", "a//b", "feature/", "feature~1", "main^", "a:b", "a@{0}", "foo.lock", "foo.", " feature", "feature ", "HEAD ", " HEAD", "\tfeature", "feature\n"} {
		err := ValidateTargetRef(bad, "--branch")
		if err == nil {
			t.Errorf("ValidateTargetRef(%q) = nil, want error", bad)
			continue
		}
		if !strings.Contains(err.Error(), "--branch") {
			t.Errorf("ValidateTargetRef(%q) error missing option: %q", bad, err.Error())
		}
		if trimmed := strings.TrimSpace(bad); trimmed != "" && strings.Contains(err.Error(), trimmed) {
			t.Errorf("ValidateTargetRef(%q) error echoed value: %q", bad, err.Error())
		}
	}
}

func TestRunIncludeStaleBypassesOnlyStalenessCutoff(t *testing.T) {
	repo, featureSHA, base := staleBackfillRepo(t)
	provider := staleBackfillProvider(base)
	opts := Options{
		Repo: repo, CommonGitDir: repo.GitDir, Branch: "feature", Base: "main", StaleWindowDays: 1,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	}

	// Default: stale entries are still skipped, with no override warning.
	res, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("backfill stale default: %v", err)
	}
	if res.Range != "main..feature" || res.IncludeStale || res.EntriesAttached != 0 || res.EntriesSkipped != 1 || res.CommitsAttached != 0 {
		t.Fatalf("default stale result = %+v", res)
	}
	if strings.Contains(strings.Join(res.Warnings, "\n"), "--include-stale") {
		t.Errorf("default run emitted --include-stale warning: %v", res.Warnings)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, featureSHA); exists {
		t.Errorf("stale prompt attached without --include-stale")
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("watermark advanced on stale skip")
	}

	// --include-stale with --dry-run plans attachment with a loud value-free
	// warning but writes no note and no watermark. It also works with --range
	// targeting (the flag is independent of branch/base targeting).
	rangeDry, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 1,
		IncludeStale: true, DryRun: true, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("include-stale range dry run: %v", err)
	}
	if rangeDry.Range != "main..HEAD" || !rangeDry.IncludeStale || !rangeDry.DryRun || rangeDry.EntriesAttached != 1 || rangeDry.CommitsAttached != 1 || rangeDry.EntriesSkipped != 0 {
		t.Fatalf("include-stale range dry result = %+v", rangeDry)
	}
	opts.IncludeStale = true
	opts.DryRun = true
	dry, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("include-stale dry run: %v", err)
	}
	if !dry.IncludeStale || !dry.DryRun || dry.EntriesAttached != 1 || dry.CommitsAttached != 1 || dry.EntriesSkipped != 0 {
		t.Fatalf("include-stale dry result = %+v", dry)
	}
	warn := strings.Join(dry.Warnings, "\n")
	if !strings.Contains(warn, "--include-stale") || !strings.Contains(warn, "1-day") || strings.Contains(warn, "Stale prompt") {
		t.Errorf("include-stale dry warnings = %q", warn)
	}
	if _, exists, _ := repo.ReadNote(logschema.NoteRef, featureSHA); exists {
		t.Errorf("--include-stale --dry-run wrote a note")
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("--include-stale --dry-run wrote a watermark")
	}

	// Real run attaches the stale entry; the watermark gate is unchanged (no
	// skips and newest entry <= last processed commit still advances it).
	opts.DryRun = false
	out, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("include-stale: %v", err)
	}
	if !out.IncludeStale || out.EntriesAttached != 1 || out.CommitsAttached != 1 || out.EntriesSkipped != 0 {
		t.Fatalf("include-stale result = %+v", out)
	}
	body, exists, rerr := repo.ReadNote(logschema.NoteRef, featureSHA)
	if rerr != nil || !exists || !strings.Contains(string(body), "Stale prompt") {
		t.Fatalf("stale note exists=%v err=%v body=%s", exists, rerr, body)
	}
	if _, wmExists, wmErr := capture.LoadWatermark(repo.GitDir); wmErr != nil || !wmExists {
		t.Errorf("watermark not advanced under unchanged gate: exists=%v err=%v", wmExists, wmErr)
	}

	// Rerun with --include-stale: the existing note is preserved, its entries
	// are skipped, and the watermark gate stays closed.
	if err := os.Remove(capture.WatermarkPath(repo.GitDir)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	again, err := Run(context.Background(), opts)
	if err != nil {
		t.Fatalf("include-stale rerun: %v", err)
	}
	if !again.IncludeStale || again.CommitsAlreadyLogged != 1 || again.CommitsAttached != 0 || again.EntriesAttached != 0 || again.EntriesSkipped != 1 {
		t.Fatalf("include-stale rerun result = %+v", again)
	}
	bodyAgain, existsAgain, _ := repo.ReadNote(logschema.NoteRef, featureSHA)
	if !existsAgain || string(bodyAgain) != string(body) {
		t.Errorf("existing note overwritten: %q", bodyAgain)
	}
	if _, wmExists, _ := capture.LoadWatermark(repo.GitDir); wmExists {
		t.Errorf("watermark advanced despite skipped existing-note entries")
	}
}

func TestRunIncludeStaleDoesNotBypassExclusions(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	testGit(t, repo.Root, nil, "config", "--local", "--add", "promptpacket.excludeConversation", "copilot/session-1")
	provider := fixedProvider{sessions: entriesForTest(base, "sk-BACKFILLsyntheticSecret123456")}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Branch: "feature", Base: "main", StaleWindowDays: 30,
		IncludeStale: true, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("include-stale excluded: %v", err)
	}
	if !res.IncludeStale || res.EntriesAttached != 0 || res.CommitsAttached != 0 || res.EntriesSkipped != 4 {
		t.Fatalf("result = %+v", res)
	}
	for _, sha := range []string{shaA, shaB} {
		if _, exists, _ := repo.ReadNote(logschema.NoteRef, sha); exists {
			t.Errorf("excluded entry attached to %s under --include-stale", sha)
		}
	}
	if _, exists, _ := capture.LoadWatermark(repo.GitDir); exists {
		t.Errorf("watermark advanced despite excluded skips")
	}
}

func TestRunIncludeStaleWorksWithPush(t *testing.T) {
	repo, featureSHA, base := staleBackfillRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	testGit(t, filepath.Dir(remote), nil, "init", "-q", "--bare", remote)
	testGit(t, repo.Root, nil, "remote", "add", "origin", remote)
	testGit(t, repo.Root, nil, "push", "-q", "origin", "main", "feature")
	provider := staleBackfillProvider(base)
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Branch: "feature", Base: "main", StaleWindowDays: 1,
		IncludeStale: true, Now: time.Now().UTC(), Providers: []capture.Provider{provider},
		Push: true, Remote: "origin",
	})
	if err != nil {
		t.Fatalf("include-stale push: %v", err)
	}
	if !res.IncludeStale || !res.Pushed || res.PushRemote != "origin" || res.EntriesAttached != 1 || res.CommitsAttached != 1 {
		t.Fatalf("result = %+v", res)
	}
	listed := testGit(t, repo.Root, nil, "--git-dir", remote, "notes", "--ref", logschema.NoteRef, "list")
	if !strings.Contains(listed, featureSHA) {
		t.Errorf("remote notes missing %s: %q", featureSHA, listed)
	}
}

func TestRunPushReconcilesRemoteNotesAndSanitizesErrors(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	testGit(t, filepath.Dir(remote), nil, "init", "-q", "--bare", "-b", "main", remote)
	testGit(t, repo.Root, nil, "remote", "add", "origin", remote)
	testGit(t, repo.Root, nil, "push", "-q", "origin", "main", "feature")
	baseSHA := testGit(t, repo.Root, nil, "rev-parse", "main")
	// Seed a remote notes ref with another author's note, then remove the
	// local notes ref so the backfill creates a diverging local notes history.
	if err := repo.WriteNote(logschema.NoteRef, baseSHA, []byte(`{"entries":[]}`+"\n")); err != nil {
		t.Fatal(err)
	}
	testGit(t, repo.Root, nil, "push", "-q", "origin", logschema.NoteRef+":"+logschema.NoteRef)
	oldRemoteOID := testGit(t, repo.Root, nil, "--git-dir", remote, "rev-parse", "--verify", logschema.NoteRef)
	testGit(t, repo.Root, nil, "update-ref", "-d", logschema.NoteRef)
	provider := fixedProvider{sessions: entriesForTest(base, "sk-BACKFILLsyntheticSecret123456")}
	dry, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, DryRun: true,
	})
	if err != nil || dry.CommitsAttached != 2 {
		t.Fatalf("dry plan = %+v err=%v", dry, err)
	}
	// Write notes locally first (without pushing), then publish with the shared
	// reconciliation path against the diverged remote notes ref.
	if _, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	}); err != nil {
		t.Fatalf("local backfill: %v", err)
	}
	pushRes, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, Push: true, Remote: "origin",
	})
	if err != nil {
		t.Fatalf("reconciled backfill push unexpectedly failed: %v (%+v)", err, pushRes)
	}
	if !pushRes.Pushed || pushRes.PushRemote != "origin" || pushRes.PublicationStatus != "synced" ||
		pushRes.PushAttempts != 1 || pushRes.MergedFromRemoteNoteCount != 1 || !pushRes.Reconciled {
		t.Errorf("reconciled backfill push result = %+v", pushRes)
	}
	// The remote still has the original note on the base commit (not overwritten),
	// the local backfilled notes landed, and the old remote head is an ancestor of
	// the new one (non-force push; history never rewritten).
	remoteNote := testGit(t, repo.Root, nil, "--git-dir", remote, "notes", "--ref", logschema.NoteRef, "show", baseSHA)
	if !strings.Contains(remoteNote, `"entries":[]`) {
		t.Errorf("remote note changed: %q", remoteNote)
	}
	listed := testGit(t, repo.Root, nil, "--git-dir", remote, "notes", "--ref", logschema.NoteRef, "list")
	for _, sha := range []string{shaA, shaB} {
		if !strings.Contains(listed, sha) {
			t.Errorf("remote notes missing backfilled %s: %q", sha, listed)
		}
	}
	newRemoteOID := testGit(t, repo.Root, nil, "--git-dir", remote, "rev-parse", "--verify", logschema.NoteRef)
	if newRemoteOID == oldRemoteOID {
		t.Errorf("reconciled push did not advance remote notes ref")
	}
	testGit(t, repo.Root, nil, "--git-dir", remote, "merge-base", "--is-ancestor", oldRemoteOID, newRemoteOID)
	localOID := testGit(t, repo.Root, nil, "rev-parse", logschema.NoteRef)
	if localOID != newRemoteOID {
		t.Errorf("local notes ref = %s, want remote reconciled head %s", localOID, newRemoteOID)
	}
	_ = shaA
	_ = shaB

	// A failing push to a URL with credentials must not echo the argument.
	badRemote := "https://user:sk-PUSHFAKEsecret123456@127.0.0.1:1/repo.git"
	badRes, badErr := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, Push: true, Remote: badRemote,
	})
	if badErr == nil {
		t.Fatal("push to unreachable credential URL unexpectedly succeeded")
	}
	if badRes.PublicationStatus != "failed" || badRes.Pushed {
		t.Errorf("failing push result = %+v", badRes)
	}
	if !strings.Contains(badErr.Error(), "could not push") {
		t.Errorf("push error = %q, want could-not-push diagnostic", badErr.Error())
	}
	for _, forbidden := range []string{"sk-PUSHFAKEsecret123456", "https://", "127.0.0.1"} {
		if strings.Contains(badErr.Error(), forbidden) {
			t.Errorf("push error leaked %q: %q", forbidden, badErr.Error())
		}
	}
}

func TestRunPushPersistentFailureRetainsLocalNotesAndRecordsFailedStatus(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	testGit(t, filepath.Dir(remote), nil, "init", "-q", "--bare", "-b", "main", remote)
	testGit(t, repo.Root, nil, "remote", "add", "origin", remote)
	testGit(t, repo.Root, nil, "push", "-q", "origin", "main", "feature")
	// Reject every notes-ref push from the pre-receive hook (branch pushes
	// already happened); the push genuinely fails on the remote side.
	hook := filepath.Join(remote, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nwhile read old new ref; do\n  case \"$ref\" in refs/notes/promptpacket) echo rejected >&2; exit 1;; esac\ndone\nexit 0\n"
	if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	provider := fixedProvider{sessions: entriesForTest(base, "sk-BACKFILLsyntheticSecret123456")}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider}, Push: true, Remote: "origin",
	})
	if err == nil {
		t.Fatalf("persistently rejected push unexpectedly succeeded: %+v", res)
	}
	if res.PublicationStatus != "failed" || res.Pushed || res.PushAttempts != 3 || res.Recovery == "" {
		t.Errorf("persistent failure result = %+v", res)
	}
	if !strings.Contains(err.Error(), "could not push") || !strings.Contains(err.Error(), "non-force") ||
		!strings.Contains(err.Error(), "never forced") || !strings.Contains(err.Error(), "promptpacket publish --push") {
		t.Errorf("persistent failure error = %q", err.Error())
	}
	if strings.Contains(err.Error(), remote) {
		t.Errorf("push error leaked remote path: %q", err.Error())
	}
	// Local notes from the backfill are retained.
	bodyA, exists, rerr := repo.ReadNote(logschema.NoteRef, shaA)
	if rerr != nil || !exists || !strings.Contains(string(bodyA), `"entryId":"entry-1"`) {
		t.Errorf("local backfilled note for %s lost on push failure: exists=%v err=%v", shaA, exists, rerr)
	}
	_ = shaB
	// The remote never received the notes ref and the state file records failed.
	refs := testGit(t, repo.Root, nil, "--git-dir", remote, "for-each-ref", "--format=%(refname)")
	if strings.Contains(refs, logschema.NoteRef) {
		t.Errorf("rejected push created remote notes ref: %q", refs)
	}
	statusPath := filepath.Join(repo.CommonGitDir(), "promptpacket", "publish-status.json")
	raw, serr := os.ReadFile(statusPath)
	if serr != nil {
		t.Fatalf("publish status file missing: %v", serr)
	}
	text := string(raw)
	for _, want := range []string{`"status": "failed"`, `"attempts": 3`, "promptpacket publish --push"} {
		if !strings.Contains(text, want) {
			t.Errorf("publish status file missing %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"sk-BACKFILL", "https://", remote} {
		if strings.Contains(text, forbidden) {
			t.Errorf("publish status file leaked %q", forbidden)
		}
	}
}

func TestAddNoteContextRefusesToOverwriteExistingNote(t *testing.T) {
	repo, shaA, _, _ := newBackfillRepo(t)
	original := []byte(`{"entries":[]}` + "\n")
	if err := repo.WriteNote(logschema.NoteRef, shaA, original); err != nil {
		t.Fatal(err)
	}
	err := repo.AddNoteContext(context.Background(), logschema.NoteRef, shaA, []byte(`{"entries":[]}`+"\n"))
	if err == nil {
		t.Fatal("non-force AddNoteContext overwrote an existing note")
	}
	if !gitutil.IsNoteExistsError(err) {
		t.Errorf("IsNoteExistsError = false for %q", err.Error())
	}
	body, exists, rerr := repo.ReadNote(logschema.NoteRef, shaA)
	if rerr != nil || !exists || string(body) != string(original) {
		t.Errorf("existing note changed: body=%q exists=%v err=%v", body, exists, rerr)
	}
}

func TestRunSkewedCommitterDatesAreSortedChronologicallyWithWarning(t *testing.T) {
	dir := t.TempDir()
	testGit(t, dir, nil, "init", "-q", "-b", "main")
	testGit(t, dir, nil, "config", "user.name", "Backfill Test")
	testGit(t, dir, nil, "config", "user.email", "backfill@example.com")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	testCommit(t, dir, "base.txt", "base\n", "Base", base)
	testGit(t, dir, nil, "checkout", "-q", "-b", "feature")
	// Parent feature commit has a LATER committer timestamp than its child, so
	// rev-list --reverse order is not chronological.
	testCommit(t, dir, "a.txt", "a\n", "A skew later", base.Add(90*time.Second))
	skewSHA := testCommit(t, dir, "b.txt", "b\n", "B skew earlier", base.Add(30*time.Second))
	repo := gitutil.Repo{Root: dir, GitDir: filepath.Join(dir, ".git")}
	provider := fixedProvider{sessions: []capture.CapturedSession{{
		Source: capture.SourceCopilot, ConversationID: "session-skew", Direct: true,
		Prompts: []capture.PromptRecord{
			{Source: capture.SourceCopilot, ConversationID: "session-skew", EntryID: "early", Sequence: 1, Timestamp: base.Add(20 * time.Second), Prompt: "Earlier than both", Model: "gpt-6-luna", PromptOrigin: capture.PromptOriginHuman},
		},
	}}}
	res, err := Run(context.Background(), Options{
		Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
		Now: time.Now().UTC(), Providers: []capture.Provider{provider},
	})
	if err != nil {
		t.Fatalf("backfill skew: %v", err)
	}
	if res.CommitsAttached != 1 || res.EntriesAttached != 1 || res.Attachments[0].Commit != skewSHA {
		t.Fatalf("skew result = %+v", res)
	}
	joined := strings.Join(res.Warnings, "\n")
	if !strings.Contains(joined, "not in chronological") {
		t.Errorf("missing chronological-sort warning: %q", joined)
	}
}

func TestRunBackfillOmitReasoningTailSetting(t *testing.T) {
	secret := "sk-REASONINGomitSyntheticSecret123456"
	makeProvider := func(base time.Time) fixedProvider {
		return fixedProvider{sessions: []capture.CapturedSession{{
			Source: capture.SourceCopilot, ConversationID: "session-omit", Direct: true,
			Prompts: []capture.PromptRecord{{
				Source: capture.SourceCopilot, ConversationID: "session-omit", EntryID: "turn-0", Sequence: 1,
				Timestamp: base.Add(10 * time.Second), Prompt: "Prompt with reasoning omitted", Model: "gpt-6-luna",
				Reasoning: "lead reasoning " + secret + " final reasoning tail marker", PromptOrigin: capture.PromptOriginHuman,
			}},
		}}}
	}

	t.Run("false omits reasoningTail entirely", func(t *testing.T) {
		repo, shaA, _, base := newBackfillRepo(t)
		res, err := Run(context.Background(), Options{
			Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
			ReasoningTailLength: 80, OmitReasoningTail: true, Now: time.Now().UTC(), Providers: []capture.Provider{makeProvider(base)},
		})
		if err != nil {
			t.Fatalf("backfill omit reasoning: %v", err)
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
		if entries[0].ReasoningTail != "" {
			t.Errorf("reasoningTail = %q, want omitted", entries[0].ReasoningTail)
		}
		if strings.Contains(string(body), "final reasoning tail marker") || strings.Contains(string(body), secret) {
			t.Errorf("note leaked reasoning tail text: %s", body)
		}
	})

	t.Run("true regression keeps redacted tail", func(t *testing.T) {
		repo, shaA, _, base := newBackfillRepo(t)
		res, err := Run(context.Background(), Options{
			Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
			ReasoningTailLength: 80, OmitReasoningTail: false, Now: time.Now().UTC(), Providers: []capture.Provider{makeProvider(base)},
		})
		if err != nil {
			t.Fatalf("backfill keep reasoning: %v", err)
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
		if tail == "" || strings.Contains(tail, secret) || !strings.Contains(tail, "[REDACTED:") {
			t.Errorf("reasoningTail = %q, want redacted tail", tail)
		}
	})
}

func TestRunRefusesUnpoliciedEvidenceWhenRequiredPrivacyLayerUnavailable(t *testing.T) {
	repo, shaA, shaB, base := newBackfillRepo(t)
	remoteDir := filepath.Join(t.TempDir(), "origin.git")
	testGit(t, filepath.Dir(remoteDir), nil, "init", "-q", "--bare", "-b", "main", remoteDir)
	testGit(t, repo.Root, nil, "remote", "add", "origin", filepath.ToSlash(remoteDir))

	// Configured orgPolicy pointer with an unreachable source and no per-clone
	// cache: the shared predicate must refuse before any note/watermark/remote write.
	policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`)
	sum := sha256.Sum256(policyBytes)
	configBody := `{"orgPolicy":{"source":"https://127.0.0.1:1/synthetic-policy.git","path":"policy.json","commit":"` +
		strings.Repeat("a", 40) + `","sha256":"sha256:` + hex.EncodeToString(sum[:]) + `"}}`
	if err := os.WriteFile(filepath.Join(repo.Root, ".promptpacket.json"), []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}

	secret := "sk-BACKFILLsyntheticSecret123456"
	provider := fixedProvider{sessions: entriesForTest(base, secret)}
	remoteRefs := func() string {
		return testGit(t, repo.Root, nil, "--git-dir", remoteDir, "for-each-ref", "--format=%(refname) %(objectname)")
	}
	beforeRemote := remoteRefs()

	for _, push := range []bool{false, true} {
		res, err := Run(context.Background(), Options{
			Repo: repo, CommonGitDir: repo.GitDir, Range: "main..HEAD", StaleWindowDays: 30,
			Now: time.Now().UTC(), Providers: []capture.Provider{provider}, Push: push, Remote: "origin",
		})
		if err == nil {
			t.Fatalf("push=%v backfill unexpectedly succeeded: %+v", push, res)
		}
		for _, want := range []string{"privacy layer is not in force", "promptpacket init", "promptpacket backfill"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("push=%v error missing %q: %v", push, want, err)
			}
		}
		for _, forbidden := range []string{secret, "First prompt", "synthetic-policy.git"} {
			if strings.Contains(err.Error(), forbidden) {
				t.Errorf("push=%v error leaked %q: %v", push, forbidden, err)
			}
		}
		if res.CommitsAttached != 0 || res.EntriesAttached != 0 || res.Pushed || len(res.Attachments) != 0 {
			t.Errorf("push=%v result recorded writes despite refusal: %+v", push, res)
		}
		if push && (res.PublicationStatus != "failed" || !strings.Contains(res.Recovery, "promptpacket init")) {
			t.Errorf("push refusal result = %+v", res)
		}
		for _, sha := range []string{shaA, shaB} {
			if _, exists, nerr := repo.ReadNote(logschema.NoteRef, sha); nerr != nil || exists {
				t.Errorf("push=%v wrote local note for %s (exists=%v err=%v)", push, sha, exists, nerr)
			}
		}
		if _, exists, wmErr := capture.LoadWatermark(repo.GitDir); wmErr != nil || exists {
			t.Errorf("push=%v wrote/advanced capture watermark (exists=%v err=%v)", push, exists, wmErr)
		}
		if got := remoteRefs(); got != beforeRemote {
			t.Errorf("push=%v changed remote refs:\nbefore=%q\nafter=%q", push, beforeRemote, got)
		}
		if strings.Contains(remoteRefs(), logschema.NoteRef) {
			t.Errorf("push=%v published notes ref despite unavailable policy", push)
		}
	}
}
