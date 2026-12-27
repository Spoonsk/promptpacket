package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/reviewtable"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

// rewriteReflog rewrites the timestamp (second) field of every line in a
// reflog file to deterministic, spaced values (start + i*step) so real-git
// tests can timestamp prompts in distinct seconds around branch transitions.
// keepLast > 0 truncates the oldest retained prefix, simulating an expired or
// trimmed reflog. It returns the timestamps of the lines retained, in file
// order (oldest first).
func rewriteReflog(t testing.TB, logPath string, start, step int64, keepLast int) []int64 {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read reflog %s: %v", logPath, err)
	}
	rawLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	type parsedLine struct {
		meta   []string
		action string
		hasTab bool
	}
	parsed := make([]parsedLine, 0, len(rawLines))
	for _, line := range rawLines {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		meta, action, hasTab := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			t.Fatalf("unexpected reflog line shape: %q", line)
		}
		parsed = append(parsed, parsedLine{meta: fields, action: action, hasTab: hasTab})
	}
	if len(parsed) == 0 {
		t.Fatalf("reflog %s is empty", logPath)
	}
	times := make([]int64, len(parsed))
	lines := make([]string, len(parsed))
	for i, p := range parsed {
		sec := start + int64(i)*step
		times[i] = sec
		fields := append([]string(nil), p.meta...)
		fields[len(fields)-2] = strconv.FormatInt(sec, 10)
		line := strings.Join(fields, " ")
		if p.hasTab {
			line += "\t" + p.action
		}
		lines[i] = line
	}
	if keepLast > 0 && len(lines) > keepLast {
		lines = lines[len(lines)-keepLast:]
		times = times[len(times)-keepLast:]
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write reflog %s: %v", logPath, err)
	}
	return times
}

func reflogPathOf(r *testRepo) string {
	return filepath.Join(r.gitDir(), "logs", "HEAD")
}

func recentReflogBase() int64 {
	return recentReflogBaseSec
}

// recentReflogBaseSec is a stable epoch near the test run (two hours ago) so
// rewritten reflogs and entry timestamps stay inside the ~30-day stale attach
// window and tests do not become time bombs.
var recentReflogBaseSec = time.Now().Unix() - 7200

func entryTimestampAt(sec int64, ms int) string {
	return time.Unix(sec, int64(ms)*int64(time.Millisecond)).UTC().Format("2006-01-02T15:04:05.000Z")
}

func branchEntry(id, source, session string, seq int, prompt, timestamp string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: source, ID: session},
		Sequence:      seq,
		Timestamp:     timestamp,
		Prompt:        prompt,
		Model:         logschema.Model{Name: "GPT-4o", RawID: "gpt-4o"},
	}
}

func entriesByID(t *testing.T, entries []logschema.Entry) map[string]logschema.Entry {
	t.Helper()
	out := make(map[string]logschema.Entry, len(entries))
	for _, e := range entries {
		out[e.EntryID] = e
	}
	return out
}

func warningLines(stderr string) []string {
	lines := make([]string, 0)
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, "promptreceipts: warning:") {
			lines = append(lines, line)
		}
	}
	return lines
}

// TestE2EBranchSwitchAttributesEachEntryAndMatchesTrailerHash is the real-git
// branch-switch fixture: prompts timestamped on branch A (main) then a
// checkout to B (feature/login) and another prompt on B, committed on B. The
// entries must be attributed to main and feature/login respectively, not both
// to the commit branch; commit-msg and post-commit must produce identical
// fields/note body (trailer hash match, no false mismatch warning); and the
// post-commit spanning-switch warning fires once, warn-only.
func TestE2EBranchSwitchAttributesEachEntryAndMatchesTrailerHash(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature/login")
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) != 2 {
		t.Fatalf("expected base commit and branch checkout reflog events, got %d (%v)", len(times), times)
	}

	const promptSentinel = "Synthetic branch switch prompt text for warning leak check"
	eMain := branchEntry("branch-main-entry", "opencode", "ses_branch_switch", 1, promptSentinel+" on main",
		entryTimestampAt(times[0]+50, 500))
	eFeature := branchEntry("branch-feature-entry", "opencode", "ses_branch_switch", 2, promptSentinel+" on feature",
		entryTimestampAt(times[len(times)-1]+50, 0))
	r.writePending(eMain, eFeature)

	sha, res := r.commitRes("Feature login work", map[string]string{"login.txt": "login\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after attach")
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to commit %s", sha)
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("note parse: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("note entries = %d, want 2", len(entries))
	}
	byID := entriesByID(t, entries)
	mainEntry := byID["branch-main-entry"]
	featureEntry := byID["branch-feature-entry"]
	if mainEntry.Branch != "main" || mainEntry.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("prompt on main = branch %q basis %q, want main/reflog", mainEntry.Branch, mainEntry.BranchBasis)
	}
	if featureEntry.Branch != "feature/login" || featureEntry.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("prompt on feature = branch %q basis %q, want feature/login/reflog", featureEntry.Branch, featureEntry.BranchBasis)
	}
	if mainEntry.Branch == "feature/login" {
		t.Errorf("prompt typed on main was wrongly attributed to the commit branch feature/login")
	}
	for _, e := range entries {
		if e.SchemaVersion != logschema.SchemaVersion {
			t.Errorf("attached entry schemaVersion = %q, want current %q", e.SchemaVersion, logschema.SchemaVersion)
		}
	}

	msg := r.commitMessage(sha)
	trailers := transport.ParseTrailers(msg)
	if got := trailers[transport.TrailerLog]; len(got) != 1 || got[0] != logschema.SchemaVersion {
		t.Errorf("Log trailer = %v, want current schema %s", got, logschema.SchemaVersion)
	}
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("trailer hash = %v, want %s (note body hash)", got, logschema.HashNoteBody([]byte(noteBody)))
	}
	if strings.Contains(res.stderr, "does not match") || strings.Contains(res.stderr, "commit-msg hook may not be installed") {
		t.Errorf("false trailer hash mismatch warning on branch-switch commit:\n%s", res.stderr)
	}

	warnings := warningLines(res.stderr)
	spanWarnings := 0
	for _, line := range warnings {
		if strings.Contains(line, "span a branch switch") {
			spanWarnings++
		}
		if strings.Contains(line, "attributed individually") {
			if !strings.Contains(line, "unknown") || !strings.Contains(line, "no prompts are dropped") {
				t.Errorf("spanning-switch warning missing attribution wording: %s", line)
			}
		}
	}
	if spanWarnings != 1 {
		t.Errorf("spanning-switch warning appeared %d times, want exactly once in post-commit:\n%s", spanWarnings, res.stderr)
	}
	if strings.Contains(res.stderr, promptSentinel) {
		t.Errorf("warning leaked prompt text:\n%s", res.stderr)
	}
	for _, line := range warnings {
		if strings.Contains(line, "feature/login") || strings.Contains(line, "main") {
			t.Errorf("warning echoed branch name: %s", line)
		}
	}
}

func TestE2EDetachedHeadAttributionResolvesUnknown(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "--detach", "main")
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) < 2 {
		t.Fatalf("expected commit and detached checkout reflog events, got %v", times)
	}

	eMain := branchEntry("before-detach", "opencode", "ses_detached", 1, "Synthetic prompt before detach",
		entryTimestampAt(times[0]+50, 0))
	eDetached := branchEntry("during-detach", "opencode", "ses_detached", 2, "Synthetic prompt during detached HEAD",
		entryTimestampAt(times[len(times)-1]+50, 0))
	r.writePending(eMain, eDetached)

	sha, res := r.commitRes("Detached commit", map[string]string{"detached.txt": "d\n"})
	if res.code != 0 {
		t.Fatalf("commit on detached HEAD failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to detached commit %s", sha)
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("note parse: %v", err)
	}
	byID := entriesByID(t, entries)
	if got := byID["before-detach"]; got.Branch != "main" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("prompt before detach = %q/%q, want main/reflog", got.Branch, got.BranchBasis)
	}
	if got := byID["during-detach"]; got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("prompt during detached HEAD = %q/%q, want unknown", got.Branch, got.BranchBasis)
	}
	if strings.Contains(noteBody, `"branch":null`) || strings.Contains(noteBody, `"branchBasis":null`) {
		t.Errorf("note emitted null branch fields: %s", noteBody)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("detached commit trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning on detached commit:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "span a branch switch") {
		t.Errorf("detached commit with one known branch unexpectedly spanned warning:\n%s", res.stderr)
	}
}

func TestE2EMissingAndExpiredReflogAttributionResolvesUnknown(t *testing.T) {
	env := newE2EEnv(t)

	// Missing reflog: commit-msg sees no reflog; post-commit's own new commit
	// event is ignored, so both agree on unknown and the trailer hash matches.
	rMissing := newTestRepo(t, env)
	rMissing.addBareRemote("origin")
	rMissing.initWired()
	rMissing.commit("Base commit", map[string]string{"base.txt": "base\n"})
	if err := os.Remove(reflogPathOf(rMissing)); err != nil {
		t.Fatalf("remove HEAD reflog: %v", err)
	}
	rMissing.writePending(branchEntry("missing-reflog", "opencode", "ses_missing_reflog", 1,
		"Synthetic prompt with missing reflog", entryTimestampAt(recentReflogBase()+50, 0)))
	shaMissing, resMissing := rMissing.commitRes("Commit with missing reflog", map[string]string{"missing.txt": "m\n"})
	if resMissing.code != 0 {
		t.Fatalf("commit with missing reflog failed: %s", resMissing.stderr)
	}
	noteMissing, ok := rMissing.note(shaMissing)
	if !ok {
		t.Fatalf("no note attached with missing reflog")
	}
	entriesMissing, err := logschema.ParseStream([]byte(noteMissing))
	if err != nil || len(entriesMissing) != 1 {
		t.Fatalf("missing-reflog note parse = %+v, err=%v", entriesMissing, err)
	}
	if entriesMissing[0].Branch != "" || entriesMissing[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("missing reflog attribution = %q/%q, want unknown", entriesMissing[0].Branch, entriesMissing[0].BranchBasis)
	}
	trailersMissing := transport.ParseTrailers(rMissing.commitMessage(shaMissing))
	if got := trailersMissing[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteMissing)) {
		t.Errorf("missing-reflog trailer hash = %v, want note hash", got)
	}
	if strings.Contains(resMissing.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning with missing reflog:\n%s", resMissing.stderr)
	}

	// Expired/trimmed reflog: the oldest retained record is newer than the
	// prompt timestamp; attribution must be unknown, not a guessed branch.
	rExpired := newTestRepo(t, env)
	rExpired.addBareRemote("origin")
	rExpired.initWired()
	rExpired.commit("Base commit", map[string]string{"base.txt": "base\n"})
	rExpired.git("checkout", "-q", "-b", "feature/trimmed")
	times := rewriteReflog(t, reflogPathOf(rExpired), recentReflogBase(), 100, 1)
	if len(times) != 1 {
		t.Fatalf("trimmed reflog retained %d events, want 1", len(times))
	}
	rExpired.writePending(branchEntry("expired-reflog", "opencode", "ses_expired_reflog", 1,
		"Synthetic prompt older than retained reflog", entryTimestampAt(times[0]-50, 0)))
	shaExpired, resExpired := rExpired.commitRes("Commit with trimmed reflog", map[string]string{"expired.txt": "e\n"})
	if resExpired.code != 0 {
		t.Fatalf("commit with trimmed reflog failed: %s", resExpired.stderr)
	}
	noteExpired, ok := rExpired.note(shaExpired)
	if !ok {
		t.Fatalf("no note attached with trimmed reflog")
	}
	entriesExpired, err := logschema.ParseStream([]byte(noteExpired))
	if err != nil || len(entriesExpired) != 1 {
		t.Fatalf("expired-reflog note parse = %+v, err=%v", entriesExpired, err)
	}
	if entriesExpired[0].Branch != "" || entriesExpired[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("trimmed/expired reflog attribution = %q/%q, want unknown", entriesExpired[0].Branch, entriesExpired[0].BranchBasis)
	}
	trailersExpired := transport.ParseTrailers(rExpired.commitMessage(shaExpired))
	if got := trailersExpired[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteExpired)) {
		t.Errorf("trimmed-reflog trailer hash = %v, want note hash", got)
	}
	if strings.Contains(resExpired.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning with trimmed reflog:\n%s", resExpired.stderr)
	}
}

func TestE2ELinkedWorktreeUsesOwnReflogNotMainReflog(t *testing.T) {
	env := newE2EEnv(t)
	main := newTestRepo(t, env)
	main.addBareRemote("origin")
	main.initWired()
	main.commit("Main base", map[string]string{"base.txt": "base\n"})

	main.git("branch", "wtbranch")
	wtDir := filepath.Join(t.TempDir(), "wt")
	main.git("worktree", "add", "-q", filepath.ToSlash(wtDir), "wtbranch")
	wt := &testRepo{t: t, dir: wtDir, env: env}
	wt.git("checkout", "-q", "-b", "wttopic")

	// The main reflog is rich and old; the linked worktree has its own reflog
	// in .git/worktrees/<name>/logs/HEAD with different history/timestamps.
	mainTimes := rewriteReflog(t, filepath.Join(main.gitDir(), "logs", "HEAD"), recentReflogBase(), 100, 0)
	wtTimes := rewriteReflog(t, filepath.Join(wt.gitDir(), "logs", "HEAD"), recentReflogBase()+1000, 100, 0)
	if len(mainTimes) == 0 || len(wtTimes) == 0 {
		t.Fatalf("expected non-empty reflogs: main=%v worktree=%v", mainTimes, wtTimes)
	}
	mainReflog := filepath.Join(main.gitDir(), "logs", "HEAD")
	wtReflog := filepath.Join(wt.gitDir(), "logs", "HEAD")
	if filepath.Clean(mainReflog) == filepath.Clean(wtReflog) {
		t.Fatalf("worktree reflog unexpectedly resolves to main reflog")
	}

	// before-wt-oldest is after main's oldest record (main would attribute a
	// branch) but before the worktree's oldest record: must be unknown. On
	// worktree-after is after the worktree's own checkout: must be wttopic.
	beforeWOldest := branchEntry("before-wt-oldest", "opencode", "ses_worktree", 1,
		"Synthetic worktree prompt before its reflog coverage", entryTimestampAt(recentReflogBase()+500, 0))
	afterWorktree := branchEntry("after-wt-checkout", "opencode", "ses_worktree", 2,
		"Synthetic worktree prompt after its own checkout", entryTimestampAt(wtTimes[len(wtTimes)-1]+50, 0))
	wt.writePending(beforeWOldest, afterWorktree)

	sha, res := wt.commitRes("Worktree commit", map[string]string{"wt.txt": "wt\n"})
	if res.code != 0 {
		t.Fatalf("worktree commit failed: %s", res.stderr)
	}
	noteBody, ok := wt.note(sha)
	if !ok {
		t.Fatalf("no note attached to worktree commit")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 2 {
		t.Fatalf("worktree note parse = %+v, err=%v", entries, err)
	}
	byID := entriesByID(t, entries)
	if got := byID["before-wt-oldest"]; got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("entry before worktree reflog coverage = %q/%q, want unknown (never main reflog)", got.Branch, got.BranchBasis)
	}
	if got := byID["after-wt-checkout"]; got.Branch != "wttopic" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("entry after worktree checkout = %q/%q, want wttopic/reflog", got.Branch, got.BranchBasis)
	}
	if byID["before-wt-oldest"].Branch == "main" {
		t.Errorf("worktree entry fell back to main reflog branch")
	}
	trailers := transport.ParseTrailers(wt.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("worktree trailer hash = %v, want note hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning in worktree commit:\n%s", res.stderr)
	}
}

func TestE2ELegacyV01PendingEntryUpgradesToCurrentSchema(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base commit", map[string]string{"base.txt": "base\n"})
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)

	legacy := branchEntry("legacy-pending", "opencode", "ses_legacy_pending", 1,
		"Synthetic legacy pending prompt", entryTimestampAt(times[0]+50, 0))
	legacy.SchemaVersion = logschema.LegacySchemaVersion
	r.writePending(legacy)

	sha, res := r.commitRes("Commit with legacy pending entry", map[string]string{"legacy.txt": "l\n"})
	if res.code != 0 {
		t.Fatalf("commit with legacy pending entry failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached for legacy pending entry")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 1 {
		t.Fatalf("legacy pending note parse = %+v, err=%v", entries, err)
	}
	if entries[0].SchemaVersion != logschema.SchemaVersion {
		t.Errorf("legacy pending entry schemaVersion = %q, want writer-stamped %q", entries[0].SchemaVersion, logschema.SchemaVersion)
	}
	if entries[0].Branch != "main" || entries[0].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("legacy pending attribution = %q/%q, want main/reflog", entries[0].Branch, entries[0].BranchBasis)
	}
	if strings.Contains(res.stderr, "rejected") {
		t.Errorf("legacy 0.1 pending entry rejected:\n%s", res.stderr)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerLog]; len(got) != 1 || got[0] != logschema.SchemaVersion {
		t.Errorf("legacy pending trailer Log = %v, want current schema %s", got, logschema.SchemaVersion)
	}
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("legacy pending trailer hash = %v, want note hash", got)
	}
}

// TestE2ELegacyV01NoteCompatibility covers old 0.1 notes in extraction and
// review-table: they parse with no branch fields, no branch column and no
// version warning.
func TestE2ELegacyV01NoteCompatibility(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	commit := r.commit("Base commit", map[string]string{"base.txt": "base\n"})

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := findModuleRoot(cwd)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join(root, "internal", "transport", "testdata", "golden", "legacy-0.1-log.json"))
	if err != nil {
		t.Fatalf("read legacy 0.1 fixture: %v", err)
	}
	r.writeNoteRaw(commit, string(fixture))

	ext := r.cli("extract", commit)
	if ext.code != 0 {
		t.Fatalf("extract legacy 0.1 note failed: %d %s", ext.code, ext.stderr)
	}
	if strings.Contains(ext.stderr, "warning") {
		t.Errorf("legacy 0.1 extract emitted a warning:\n%s", ext.stderr)
	}
	var extracted struct {
		State    string            `json:"state"`
		Warnings []string          `json:"warnings"`
		Entries  []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &extracted); err != nil {
		t.Fatalf("extract legacy JSON: %v\n%s", err, ext.stdout)
	}
	if extracted.State != "present" || len(extracted.Entries) != 1 {
		t.Fatalf("legacy extract state/entries = %q/%d", extracted.State, len(extracted.Entries))
	}
	if len(extracted.Warnings) != 0 {
		t.Errorf("legacy 0.1 extract warnings = %v, want none", extracted.Warnings)
	}
	if extracted.Entries[0].SchemaVersion != logschema.LegacySchemaVersion {
		t.Errorf("legacy entry schemaVersion = %q", extracted.Entries[0].SchemaVersion)
	}
	if extracted.Entries[0].Branch != "" || extracted.Entries[0].BranchBasis != "" {
		t.Errorf("legacy entry gained branch fields: %q/%q", extracted.Entries[0].Branch, extracted.Entries[0].BranchBasis)
	}
	if strings.Contains(ext.stdout, `"branch"`) || strings.Contains(ext.stdout, `"branchBasis"`) {
		t.Errorf("legacy extract output contains branch keys:\n%s", ext.stdout)
	}

	table := r.cli("review-table", commit)
	if table.code != 0 {
		t.Fatalf("review-table legacy 0.1 note failed: %d %s", table.code, table.stderr)
	}
	if strings.Contains(table.stderr, "warning") {
		t.Errorf("legacy 0.1 review-table emitted a warning:\n%s", table.stderr)
	}
	if strings.Contains(table.stdout, "| Branch |") || strings.Contains(table.stdout, "(unknown)") {
		t.Errorf("legacy 0.1 review table rendered a branch column:\n%s", table.stdout)
	}
	if !strings.Contains(table.stdout, "| Conversation (short) | Prompt (redacted, quoted data) | Model |") {
		t.Errorf("legacy review table header missing:\n%s", table.stdout)
	}

	jsonTable := r.cli("review-table", commit, "--json")
	if jsonTable.code != 0 {
		t.Fatalf("review-table legacy --json failed: %d %s", jsonTable.code, jsonTable.stderr)
	}
	if strings.Contains(jsonTable.stdout, `"branch"`) || strings.Contains(jsonTable.stdout, `"branchBasis"`) || strings.Contains(jsonTable.stdout, "null") {
		t.Errorf("legacy review-table JSON contains branch keys or null:\n%s", jsonTable.stdout)
	}
	var report reviewtable.Report
	if err := json.Unmarshal([]byte(jsonTable.stdout), &report); err != nil {
		t.Fatalf("review-table JSON: %v", err)
	}
	if len(report.Rows) != 1 || report.Rows[0].Branch != "" || report.Rows[0].BranchBasis != "" {
		t.Errorf("legacy review-table row = %+v", report.Rows)
	}
}

func TestE2EBranchRenameAttribution(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	r.git("branch", "-m", "topic")
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) != 3 {
		t.Fatalf("expected initial commit + two rename reflog lines, got %d (%v)", len(times), times)
	}
	if _, err := os.Stat(filepath.Join(r.gitDir(), "logs", "HEAD")); err != nil {
		t.Fatalf("HEAD reflog missing after rename: %v", err)
	}

	eMain := branchEntry("rename-main-entry", "opencode", "ses_rename", 1,
		"Synthetic prompt typed before branch rename", entryTimestampAt(times[0]+50, 0))
	eBetween := branchEntry("rename-between-entry", "opencode", "ses_rename", 2,
		"Synthetic prompt between the two rename reflog lines", entryTimestampAt(times[1]+50, 0))
	eTopic := branchEntry("rename-topic-entry", "opencode", "ses_rename", 3,
		"Synthetic prompt typed after branch rename", entryTimestampAt(times[2]+50, 0))
	r.writePending(eMain, eBetween, eTopic)

	sha, res := r.commitRes("Commit on renamed topic branch", map[string]string{"topic.txt": "t\n"})
	if res.code != 0 {
		t.Fatalf("commit after branch rename failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to renamed-branch commit")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 3 {
		t.Fatalf("rename note parse = %+v err=%v", entries, err)
	}
	byID := entriesByID(t, entries)
	if got := byID["rename-main-entry"]; got.Branch != "main" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("pre-rename entry = %q/%q, want main/reflog (never current topic)", got.Branch, got.BranchBasis)
	}
	if got := byID["rename-between-entry"]; got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("between-rename-lines entry = %q/%q, want unknown", got.Branch, got.BranchBasis)
	}
	if got := byID["rename-topic-entry"]; got.Branch != "topic" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("post-rename entry = %q/%q, want topic/reflog", got.Branch, got.BranchBasis)
	}
	if byID["rename-main-entry"].Branch == "topic" {
		t.Errorf("pre-rename entry fell back to current branch topic")
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("rename commit trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning on rename commit:\n%s", res.stderr)
	}
}

func TestE2EOrphanBranchAttributionDirectFromMain(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	r.git("checkout", "-q", "--orphan", "docs")

	// No HEAD reflog line is written for checkout --orphan, so both prompts
	// (one conceptually on main before the unlogged switch, one on the orphan
	// branch before its first commit) are ambiguous and must be unknown, never
	// the orphan/current branch docs.
	ePreMain := branchEntry("orphan-pre-main", "opencode", "ses_orphan_direct", 1,
		"Synthetic prompt on main before orphan switch", entryTimestampAt(times[0]+30, 0))
	eOrphanPending := branchEntry("orphan-pending", "opencode", "ses_orphan_direct", 2,
		"Synthetic prompt on orphan branch before first commit", entryTimestampAt(times[0]+60, 0))
	r.writePending(ePreMain, eOrphanPending)

	sha, res := r.commitRes("Orphan initial commit", map[string]string{"orphan.txt": "o\n"})
	if res.code != 0 {
		t.Fatalf("orphan commit failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to orphan commit")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 2 {
		t.Fatalf("orphan note parse = %+v err=%v", entries, err)
	}
	byID := entriesByID(t, entries)
	for _, id := range []string{"orphan-pre-main", "orphan-pending"} {
		got := byID[id]
		if got.Branch == "docs" {
			t.Errorf("pre-orphan entry %s wrongly attributed to orphan/current branch docs", id)
		}
		if got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
			t.Errorf("pre-orphan entry %s = %q/%q, want unknown", id, got.Branch, got.BranchBasis)
		}
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("orphan initial commit trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning on orphan commit:\n%s", res.stderr)
	}

	// Continuing on the orphan branch after its initial commit: reflog now has
	// prior history plus the orphan initial commit event, so later prompts are
	// confirmed as docs while the pre-orphan interval stays unknown.
	times2 := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times2) != 2 {
		t.Fatalf("expected prior initial + orphan initial reflog lines, got %d (%v)", len(times2), times2)
	}
	r.writePending(branchEntry("orphan-after-initial", "opencode", "ses_orphan_direct", 3,
		"Synthetic prompt after orphan initial commit", entryTimestampAt(times2[1]+50, 0)))
	sha2, res2 := r.commitRes("Second commit on orphan docs", map[string]string{"orphan2.txt": "o2\n"})
	if res2.code != 0 {
		t.Fatalf("second orphan-branch commit failed: %s", res2.stderr)
	}
	noteBody2, ok := r.note(sha2)
	if !ok {
		t.Fatalf("no note attached to second orphan commit")
	}
	entries2, err := logschema.ParseStream([]byte(noteBody2))
	if err != nil || len(entries2) != 1 {
		t.Fatalf("second orphan note parse = %+v err=%v", entries2, err)
	}
	if got := entries2[0]; got.Branch != "docs" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("post-orphan-initial entry = %q/%q, want docs/reflog", got.Branch, got.BranchBasis)
	}
	trailers2 := transport.ParseTrailers(r.commitMessage(sha2))
	if got := trailers2[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody2)) {
		t.Errorf("second orphan commit trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res2.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning on second orphan commit:\n%s", res2.stderr)
	}
}

func TestE2EOrphanBranchAttributionAfterAnotherBranch(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature/login")
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) != 2 {
		t.Fatalf("expected initial commit + feature checkout reflog lines, got %d (%v)", len(times), times)
	}
	r.git("checkout", "-q", "--orphan", "docs")

	eMain := branchEntry("orphan-after-branch-main", "opencode", "ses_orphan_feature", 1,
		"Synthetic prompt on main before feature checkout", entryTimestampAt(times[0]+50, 0))
	eFeature := branchEntry("orphan-after-branch-feature", "opencode", "ses_orphan_feature", 2,
		"Synthetic prompt after feature checkout before orphan switch", entryTimestampAt(times[1]+50, 0))
	r.writePending(eMain, eFeature)

	sha, res := r.commitRes("Orphan after feature branch", map[string]string{"orphan.txt": "o\n"})
	if res.code != 0 {
		t.Fatalf("orphan-after-branch commit failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to orphan-after-branch commit")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 2 {
		t.Fatalf("orphan-after-branch note parse = %+v err=%v", entries, err)
	}
	byID := entriesByID(t, entries)
	if got := byID["orphan-after-branch-main"]; got.Branch != "main" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("confirmed prior branch entry = %q/%q, want main/reflog", got.Branch, got.BranchBasis)
	}
	if got := byID["orphan-after-branch-feature"]; got.Branch == "docs" {
		t.Errorf("pre-orphan feature entry wrongly attributed to orphan/current branch docs")
	} else if got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("ambiguous pre-orphan feature entry = %q/%q, want unknown", got.Branch, got.BranchBasis)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("orphan-after-branch trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning on orphan-after-branch commit:\n%s", res.stderr)
	}
}

func TestE2EOrphanLeaveWithoutCommitUnknown(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	r.git("checkout", "-q", "--orphan", "docs")
	// Leaving an unborn orphan branch logs `checkout: moving from docs to main`
	// even though docs was never established in the reflog/refs.
	r.git("checkout", "-q", "main")
	r.writePending(branchEntry("orphan-leave-entry", "opencode", "ses_orphan_leave", 1,
		"Synthetic prompt around orphan leave", entryTimestampAt(times[0]+50, 0)))

	sha, res := r.commitRes("Main commit after orphan leave", map[string]string{"main2.txt": "m\n"})
	if res.code != 0 {
		t.Fatalf("commit after orphan leave failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached after orphan leave")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 1 {
		t.Fatalf("orphan-leave note parse = %+v err=%v", entries, err)
	}
	got := entries[0]
	if got.Branch == "docs" {
		t.Errorf("entry around orphan leave wrongly attributed to unestablished orphan branch docs")
	}
	if got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("entry around orphan leave = %q/%q, want unknown", got.Branch, got.BranchBasis)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if gotHash := trailers[transport.TrailerHash]; len(gotHash) != 1 || gotHash[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("orphan-leave trailer hash = %v, want note body hash", gotHash)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning after orphan leave:\n%s", res.stderr)
	}
}

func TestE2EHexNamedBranchAttribution(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit on main", map[string]string{"base.txt": "base\n"})
	r.git("branch", "cafe")
	r.git("checkout", "-q", "cafe")
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) != 2 {
		t.Fatalf("expected initial commit + cafe checkout reflog lines, got %d (%v)", len(times), times)
	}
	r.git("checkout", "-q", "main")
	r.writePending(branchEntry("cafe-branch-entry", "opencode", "ses_hex_branch", 1,
		"Synthetic prompt on hex-named branch cafe", entryTimestampAt(times[1]+50, 0)))

	sha, res := r.commitRes("Main commit after cafe branch", map[string]string{"main3.txt": "m\n"})
	if res.code != 0 {
		t.Fatalf("commit after cafe branch failed: %s", res.stderr)
	}
	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached after cafe branch")
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil || len(entries) != 1 {
		t.Fatalf("cafe branch note parse = %+v err=%v", entries, err)
	}
	if got := entries[0]; got.Branch != "cafe" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("hex-named branch entry = %q/%q, want cafe/reflog", got.Branch, got.BranchBasis)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("cafe branch trailer hash = %v, want note body hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning after cafe branch:\n%s", res.stderr)
	}
}

func TestE2EReviewTableBranchColumnAndJSON(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	commit := r.commit("Base commit", map[string]string{"base.txt": "base\n"})

	known := branchEntry("known-branch", "opencode", "ses_review_branch", 1, "Synthetic known branch prompt",
		"2026-12-26T12:00:00Z")
	known.Branch = "feature/review|branch"
	known.BranchBasis = logschema.BranchBasisReflog
	unknown := branchEntry("unknown-branch", "opencode", "ses_review_branch", 2, "Synthetic unknown branch prompt",
		"2026-12-26T12:01:00Z")
	unknown.BranchBasis = logschema.BranchBasisUnknown
	body, err := logschema.EncodeContainer([]logschema.Entry{known, unknown})
	if err != nil {
		t.Fatal(err)
	}
	r.writeNoteRaw(commit, string(body))

	table := r.cli("review-table", commit)
	if table.code != 0 {
		t.Fatalf("review-table branch failed: %d %s", table.code, table.stderr)
	}
	for _, want := range []string{
		"| Conversation (short) | Branch | Prompt (redacted, quoted data) | Model |",
		`| feature/review\|branch |`,
		"| (unknown) |",
	} {
		if !strings.Contains(table.stdout, want) {
			t.Errorf("branch review-table output missing %q:\n%s", want, table.stdout)
		}
	}

	jsonTable := r.cli("review-table", commit, "--json")
	if jsonTable.code != 0 {
		t.Fatalf("review-table branch --json failed: %d %s", jsonTable.code, jsonTable.stderr)
	}
	var report reviewtable.Report
	if err := json.Unmarshal([]byte(jsonTable.stdout), &report); err != nil {
		t.Fatalf("review-table JSON: %v\n%s", err, jsonTable.stdout)
	}
	if len(report.Rows) != 2 {
		t.Fatalf("review rows = %d, want 2", len(report.Rows))
	}
	if report.Rows[0].Branch != "feature/review|branch" || report.Rows[0].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("known JSON row = %+v", report.Rows[0])
	}
	if report.Rows[1].Branch != "" || report.Rows[1].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("unknown JSON row = %+v", report.Rows[1])
	}
	if !strings.Contains(jsonTable.stdout, `"branch": "feature/review|branch"`) || !strings.Contains(jsonTable.stdout, `"branchBasis": "unknown"`) {
		t.Errorf("JSON report missing branch fields:\n%s", jsonTable.stdout)
	}
	if strings.Contains(jsonTable.stdout, `"branch": null`) || strings.Contains(jsonTable.stdout, `"branchBasis": null`) {
		t.Errorf("JSON report emitted null branch:\n%s", jsonTable.stdout)
	}
}
