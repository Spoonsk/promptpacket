package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/rulelayers"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

// Synthetic fixture sizes for the commit-path budget (issue #27). Everything
// is synthetic: fake session files outside the repo, fake redacted prompts,
// fake org-rules source and placeholder tokens. No real prompt or secret is
// stored, and no network call happens.
const (
	commitPathSmallHistoryCommits = 1
	commitPathLargeHistoryCommits = 25
	commitPathLargeSessionFiles   = 300 // 150 opencode + 150 copilot session files
	commitPathLargeEntriesPerFile = 20  // 6,000 synthetic history entries total
	commitPathSmallPendingEntries = 2
	commitPathLargeRawPending     = 12
	commitPathSmallStoredEntries  = 2
	commitPathLargeStoredEntries  = 8

	commitPathExcludedSentinel = "SENTINEL-EXCLUDED-CONVERSATION-DO-NOT-ECHO"
	commitPathOrchestratorText = "SENTINEL-ORCHESTRATOR-DO-NOT-ECHO"
	commitPathStaleText        = "SENTINEL-STALE-DO-NOT-ECHO"
	commitPathFutureText       = "SENTINEL-FUTURE-SKEW-DO-NOT-ECHO"
)

type commitPathFixture struct {
	tb             testing.TB
	repo           *testRepo
	large          bool
	name           string
	workspace      string
	sessionFiles   int
	sessionEntries int
	pending        []byte
	pendingRaw     int
	storedExpected int
	historyCommits int
	commitSeq      int
}

func commitPathPrompt(i int) string {
	return fmt.Sprintf("Synthetic commit-path prompt %d: update the fixture handling, keep the documented output and verify the [REDACTED:api-key] placeholder keeps review signal without any real value in the workspace history.", i)
}

func commitPathEntry(id, source, session string, seq int, timestamp, prompt string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: source, ID: session},
		Sequence:      seq,
		Timestamp:     timestamp,
		Prompt:        prompt,
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-20250929"},
	}
}

func writeSyntheticSessionFiles(tb testing.TB, workspace string, large bool) (files, entries int) {
	tb.Helper()
	if !large {
		dir := filepath.Join(workspace, "sessions", "opencode")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		content := `{"source":"opencode","session":"ses_small_0001","entryId":"small-history-1","sequence":1,"prompt":"Synthetic recent workspace prompt with [REDACTED:api-key]"}` + "\n" +
			`{"source":"opencode","session":"ses_small_0001","entryId":"small-history-2","sequence":2,"prompt":"Synthetic follow-up workspace prompt with [REDACTED:token]"}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, "ses_small_0001.jsonl"), []byte(content), 0o644); err != nil {
			tb.Fatal(err)
		}
		return 1, 2
	}
	sources := []string{"opencode", "copilot"}
	perSource := commitPathLargeSessionFiles / len(sources)
	for _, source := range sources {
		dir := filepath.Join(workspace, "sessions", source)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			tb.Fatal(err)
		}
		for i := 0; i < perSource; i++ {
			fileIndex := i
			sessionID := fmt.Sprintf("ses_%s_%04d", source, fileIndex)
			var b strings.Builder
			for j := 0; j < commitPathLargeEntriesPerFile; j++ {
				fmt.Fprintf(&b,
					`{"source":%q,"session":%q,"entryId":"history-%s-%04d-%02d","sequence":%d,"prompt":"Synthetic long-lived workspace history prompt %d/%d with [REDACTED:api-key] and no real data"}`+"\n",
					source, sessionID, source, fileIndex, j, j+1, fileIndex, j)
				entries++
			}
			path := filepath.Join(dir, sessionID+".jsonl")
			if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
				tb.Fatal(err)
			}
			files++
		}
	}
	return files, entries
}

// newCommitPathFixture builds a real temp git repo with hooks installed via the
// built binary's init wiring, plus a synthetic long-lived workspace session
// history and a realistic pending spool. The small case is the typical commit
// (2 redacted prompts, short history); the large case adds a long-lived repo
// history (25 commits), 300 synthetic session files / 6,000 entries outside
// the repo, and pending entries exercising every #26 guard category plus repo
// and org redaction rule layers from the per-clone cache (all work stays local;
// no network is used).
func newCommitPathFixture(tb testing.TB, env []string, large bool) *commitPathFixture {
	tb.Helper()
	name := "small"
	history := commitPathSmallHistoryCommits
	if large {
		name = "large_history_guards"
		history = commitPathLargeHistoryCommits
	}
	repo := newTestRepo(tb, env)
	repo.addBareRemote("origin")
	for i := 1; i <= history; i++ {
		repo.git("commit", "--allow-empty", "-q", "-m", fmt.Sprintf("synthetic history commit %d", i))
	}
	// Deterministic attribution spacing: rewrite the seeded HEAD reflog to
	// evenly spaced seconds two hours in the past, then place ordinary fixture
	// entries strictly after the last reflog event second (and before the
	// commit wall clock). Same-second reflog attribution is deliberately
	// unknown in branch.go, so relying on setup timing would be flaky.
	reflogTimes := rewriteReflog(tb, filepath.Join(repo.gitDir(), "logs", "HEAD"), time.Now().Unix()-7200, 10, 0)
	if len(reflogTimes) == 0 {
		tb.Fatal("seeded repo reflog is empty")
	}
	lastReflogSecond := reflogTimes[len(reflogTimes)-1]
	ordinarySecond := lastReflogSecond + 60
	now := time.Now().UTC()
	if ordinarySecond >= now.Unix() {
		tb.Fatalf("fixture ordinary timestamp second %d is not before commit clock %d", ordinarySecond, now.Unix())
	}
	repo.initWired()

	workspace := filepath.Join(tb.TempDir(), "workspace")
	files, entries := writeSyntheticSessionFiles(tb, workspace, large)
	f := &commitPathFixture{
		tb:             tb,
		repo:           repo,
		large:          large,
		name:           name,
		workspace:      workspace,
		sessionFiles:   files,
		sessionEntries: entries,
		historyCommits: history,
	}

	if !large {
		repo.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_unused")
	} else {
		repo.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_excluded")
		repo.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "copilot/session-other")
	}

	// Rule-layer fixture for the large/guard case: valid repo rules and a
	// pinned org rules cache in the per-clone common git dir. The committed
	// pointer names an unreachable synthetic source; the cache is already valid
	// so the hook loads it from disk (never fetching). Written after init so
	// init does not try to fetch the synthetic source.
	if large {
		repoRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"acme-internal-token","pattern":"ACME_[A-Za-z0-9]{16,}","type":"token"}]}`
		orgRule := `{"schemaVersion":"` + redaction.RulesSchemaVersion + `","rules":[{"id":"org-token-probe","pattern":"token-probe-[A-Za-z0-9-]+","type":"token"}]}`
		repo.writeFile(".promptreceipts-rules.json", repoRule)
		sum := sha256.Sum256([]byte(orgRule))
		sha := "sha256:" + hex.EncodeToString(sum[:])
		commit := strings.Repeat("a", 40)
		source := "https://127.0.0.1:1/synthetic-org-rules.git"
		repo.writeFile(".promptreceipts.json", cliOrgConfig(source, "rules.json", commit, sha))
		pointer := rulelayers.OrgRulesPointer{Source: source, Path: "rules.json", Commit: commit, SHA256: sha}
		commonDir := strings.TrimSpace(repo.git("rev-parse", "--path-format=absolute", "--git-common-dir"))
		if err := rulelayers.WriteOrgCache(commonDir, pointer, []byte(orgRule)); err != nil {
			tb.Fatalf("write synthetic org rules cache: %v", err)
		}
	}

	// Ordinary entries are strictly later than every seeded reflog event
	// second (ordinarySecond > lastReflogSecond), so reflog attribution
	// deterministically resolves branch main with basis reflog; future-skew
	// and stale timestamps are relative to the current clock.
	recentTS := time.Unix(ordinarySecond, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	futureTS := now.Add(2 * time.Hour).Format("2006-01-02T15:04:05.000Z")
	staleTS := now.Add(-40 * 24 * time.Hour).Format("2006-01-02T15:04:05.000Z")

	var raw []logschema.Entry
	if !large {
		raw = []logschema.Entry{
			commitPathEntry("small-1", "opencode", "ses_small", 1, recentTS, commitPathPrompt(1)),
			commitPathEntry("small-2", "copilot", "session-small", 1, recentTS, commitPathPrompt(2)),
		}
		f.storedExpected = commitPathSmallStoredEntries
	} else {
		for i := 1; i <= 7; i++ {
			source, session, seq := "opencode", "ses_large_a", i
			switch {
			case i >= 4 && i <= 5:
				source, session, seq = "copilot", "session-large-b", i-3
			case i >= 6:
				source, session, seq = "opencode", "ses_large_c", i-5
			}
			raw = append(raw, commitPathEntry(fmt.Sprintf("large-%d", i), source, session, seq, recentTS, commitPathPrompt(i)))
		}
		// Exact duplicate triple of the first entry: attach dedupe keeps one.
		raw = append(raw, raw[0])
		excluded := commitPathEntry("large-excluded", "opencode", "ses_excluded", 1, recentTS, "Synthetic excluded conversation prompt "+commitPathExcludedSentinel)
		raw = append(raw, excluded)
		orchestrator := commitPathEntry("large-orchestrator", "opencode", "ses_orch", 1, recentTS, "Synthetic orchestrator prompt "+commitPathOrchestratorText)
		orchestrator.PromptOrigin = "orchestrator"
		raw = append(raw, orchestrator)
		raw = append(raw, commitPathEntry("large-stale", "opencode", "ses_stale", 1, staleTS, "Synthetic stale prompt "+commitPathStaleText))
		raw = append(raw, commitPathEntry("large-future", "opencode", "ses_future", 1, futureTS, "Synthetic future-skew prompt "+commitPathFutureText))
		f.pendingRaw = len(raw)
		f.storedExpected = commitPathLargeStoredEntries
	}
	if !large {
		f.pendingRaw = len(raw)
	}
	body, err := logschema.EncodeContainer(raw)
	if err != nil {
		tb.Fatal(err)
	}
	f.pending = body
	return f
}

func (f *commitPathFixture) stagePending() {
	f.repo.writePendingRaw(string(f.pending))
}

func (f *commitPathFixture) nextMessage() string {
	f.commitSeq++
	return fmt.Sprintf("synthetic commit-path %s commit %d", f.name, f.commitSeq)
}

func (f *commitPathFixture) commitOnce(tb testing.TB) cmdResult {
	tb.Helper()
	return runCmdE2E(tb, "git", f.repo.dir, f.repo.env, nil, "commit", "--allow-empty", "-q", "-m", f.nextMessage())
}

// verifyAttachedConsumes checks the real commit path did its job: hooks ran,
// note attached with the expected post-filter/post-dedupe entries and matching
// trailer hash, branch attribution ran, guard warnings are value-free and no
// raw fixture sentinel or rule-layer failure appeared.
func (f *commitPathFixture) verifyWarmup(res cmdResult) {
	tb := f.tb
	tb.Helper()
	if res.code != 0 {
		tb.Fatalf("warmup commit failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if strings.Contains(res.stderr, "internal commit-path timeout") {
		tb.Fatalf("warmup commit hit the internal hook timeout:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") || strings.Contains(res.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") {
		tb.Fatalf("fixture rule layers not in force:\n%s", res.stderr)
	}
	if f.large {
		for _, sentinel := range []string{commitPathExcludedSentinel, commitPathOrchestratorText, commitPathStaleText, commitPathFutureText} {
			if strings.Contains(res.stderr, sentinel) {
				tb.Fatalf("commit stderr leaked fixture sentinel %q:\n%s", sentinel, res.stderr)
			}
		}
		for _, want := range []string{
			"skipped 1 pending entries from locally excluded conversation(s) [opencode/ses_excluded]",
			"1 pending entries with promptOrigin orchestrator",
			"1 stale pending entries older than the 30-day attach window",
			"1 pending entries are timestamped after the current time",
		} {
			if !strings.Contains(res.stderr, want) {
				tb.Errorf("large/guard fixture missing expected guard warning %q:\n%s", want, res.stderr)
			}
		}
	}
	head := strings.TrimSpace(f.repo.git("rev-parse", "HEAD"))
	noteBody, ok := f.repo.note(head)
	if !ok {
		tb.Fatal("warmup commit did not attach a promptreceipts note")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		tb.Fatalf("parse attached note: %v", err)
	}
	if len(entries) != f.storedExpected {
		tb.Fatalf("attached entries = %d, want %d (raw pending %d)", len(entries), f.storedExpected, f.pendingRaw)
	}
	// The excluded/orchestrator/stale entries are intentionally dropped and
	// never stored; future-skew entries are kept (warned count-only) so their
	// sentinel can legitimately appear in the attached prompt.
	for _, sentinel := range []string{commitPathExcludedSentinel, commitPathOrchestratorText, commitPathStaleText} {
		if strings.Contains(noteBody, sentinel) {
			tb.Errorf("attached note contains sentinel %q that guards should exclude from storage", sentinel)
		}
	}
	foundReflog := false
	foundFutureUnknown := false
	for _, e := range entries {
		if e.SchemaVersion != logschema.SchemaVersion {
			tb.Errorf("entry %s schemaVersion = %q, want %q", e.EntryID, e.SchemaVersion, logschema.SchemaVersion)
		}
		switch e.EntryID {
		case "large-future", "large-1", "small-1":
			if e.EntryID == "large-future" {
				if e.BranchBasis == logschema.BranchBasisUnknown && e.Branch == "" {
					foundFutureUnknown = true
				}
			} else if e.BranchBasis == logschema.BranchBasisReflog && e.Branch == "main" {
				foundReflog = true
			}
		}
	}
	if !foundReflog {
		tb.Errorf("no ordinary entry attributed with branch main / basis reflog; entries=%+v", entries)
	}
	if f.large && !foundFutureUnknown {
		tb.Errorf("future-skew entry was not explicit unknown branch; entries=%+v", entries)
	}
	// Trailer hash anchors the note body (both hooks computed the same body).
	message := f.repo.commitMessage(head)
	trailers := transport.ParseTrailers(message)
	expectedHash := logschema.HashNoteBody([]byte(noteBody))
	matched := false
	for _, h := range trailers[transport.TrailerHash] {
		if h == expectedHash {
			matched = true
			break
		}
	}
	if !matched {
		tb.Errorf("trailer hash %v does not match note body hash %s\nmessage:\n%s", trailers[transport.TrailerHash], expectedHash, message)
	}
	if !strings.HasPrefix(strings.TrimSpace(message), "synthetic commit-path ") {
		tb.Errorf("commit message did not retain synthetic commit message body:\n%s", message)
	}
}
