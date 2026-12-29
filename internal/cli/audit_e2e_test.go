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

func auditTimestamp(offset time.Duration) string {
	return time.Now().UTC().Add(offset).Format("2006-01-02T15:04:05.000Z")
}

func parseNoteEntries(t *testing.T, r *testRepo, commit string) []logschema.Entry {
	t.Helper()
	noteBody, ok := r.note(commit)
	if !ok {
		t.Fatalf("no note attached to commit %s", commit)
	}
	entries, err := logschema.ParseStream([]byte(noteBody))
	if err != nil {
		t.Fatalf("parse note for %s: %v", commit, err)
	}
	return entries
}

func pendingEntryIDs(t *testing.T, r *testRepo) []string {
	t.Helper()
	data, err := os.ReadFile(r.pendingPath())
	if err != nil {
		t.Fatalf("read pending spool: %v", err)
	}
	entries, err := logschema.ParseStream(data)
	if err != nil {
		t.Fatalf("parse pending spool: %v", err)
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.EntryID)
	}
	return ids
}

// Vector 1/4 isolation: the pending spool is per-worktree by construction.
// Linked worktrees and separate clones keep independent spools; a commit in
// one never consumes or attaches another's pending entries.
func TestE2ESpoolIsolationAcrossWorktreesAndClones(t *testing.T) {
	env := newE2EEnv(t)
	main := newTestRepo(t, env)
	main.addBareRemote("origin")
	main.initWired()
	main.commit("Base", map[string]string{"base.txt": "base\n"})

	main.git("branch", "wtbranch")
	wtDir := filepath.Join(t.TempDir(), "wt")
	main.git("worktree", "add", "-q", filepath.ToSlash(wtDir), "wtbranch")
	wt := &testRepo{t: t, dir: wtDir, env: env}

	main.writePending(branchEntry("main-entry", "opencode", "ses_main", 1,
		"Synthetic main prompt", auditTimestamp(-time.Hour)))
	wt.writePending(branchEntry("wt-entry", "opencode", "ses_wt", 1,
		"Synthetic worktree prompt", auditTimestamp(-time.Hour)))

	mainSHA := main.commit("Main commit", map[string]string{"main.txt": "m\n"})
	mainEntries := parseNoteEntries(t, main, mainSHA)
	if len(mainEntries) != 1 || mainEntries[0].EntryID != "main-entry" {
		t.Errorf("main note entries = %+v, want only main-entry", mainEntries)
	}
	if !wt.pendingExists() {
		t.Errorf("main commit consumed the linked worktree's pending spool")
	}
	if ids := pendingEntryIDs(t, wt); len(ids) != 1 || ids[0] != "wt-entry" {
		t.Errorf("worktree pending spool changed by main commit: %v", ids)
	}

	wtSHA := wt.commit("Worktree commit", map[string]string{"wt.txt": "w\n"})
	wtEntries := parseNoteEntries(t, wt, wtSHA)
	if len(wtEntries) != 1 || wtEntries[0].EntryID != "wt-entry" {
		t.Errorf("worktree note entries = %+v, want only wt-entry", wtEntries)
	}
	if main.pendingExists() || wt.pendingExists() {
		t.Errorf("pending spool remained after both commits (main=%v wt=%v)", main.pendingExists(), wt.pendingExists())
	}

	// Separate clone: its own .git and spool; committing there leaves the
	// original worktree's pending entries untouched.
	cloneDir := filepath.Join(t.TempDir(), "clone")
	cloneRes := runCmdE2E(t, "git", filepath.Dir(cloneDir), env, nil, "clone", "-q", filepath.ToSlash(main.dir), cloneDir)
	if cloneRes.code != 0 {
		t.Fatalf("git clone failed: %s", cloneRes.stderr)
	}
	clone := &testRepo{t: t, dir: cloneDir, env: env}
	clone.git("config", "user.name", "Test User")
	clone.git("config", "user.email", "test@example.com")
	clone.git("config", "commit.gpgsign", "false")
	clone.initWired()

	main.writePending(branchEntry("main-entry-2", "opencode", "ses_main", 2,
		"Synthetic second main prompt", auditTimestamp(-time.Hour)))
	clone.writePending(branchEntry("clone-entry", "opencode", "ses_clone", 1,
		"Synthetic clone prompt", auditTimestamp(-time.Hour)))
	cloneSHA := clone.commit("Clone commit", map[string]string{"clone.txt": "c\n"})
	cloneEntries := parseNoteEntries(t, clone, cloneSHA)
	if len(cloneEntries) != 1 || cloneEntries[0].EntryID != "clone-entry" {
		t.Errorf("clone note entries = %+v, want only clone-entry", cloneEntries)
	}
	if !main.pendingExists() {
		t.Errorf("clone commit consumed the original repository's pending spool")
	}
	if ids := pendingEntryIDs(t, main); len(ids) != 1 || ids[0] != "main-entry-2" {
		t.Errorf("main pending spool changed by clone commit: %v", ids)
	}
	mainSHA2 := main.commit("Main commit two", map[string]string{"main.txt": "m2\n"})
	mainEntries2 := parseNoteEntries(t, main, mainSHA2)
	if len(mainEntries2) != 1 || mainEntries2[0].EntryID != "main-entry-2" {
		t.Errorf("main second note entries = %+v", mainEntries2)
	}
}

// Vector 2: local per-clone conversation exclusion skips and drops matching
// pending entries, warns with count + source/id only, and consumes the spool.
func TestE2EExcludedConversationSkippedAndConsumed(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_excluded")
	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "copilot/session-excluded")

	const sentinel = "Synthetic excluded prompt text SENTINEL-EXCLUDED"
	r.writePending(
		branchEntry("ex1", "opencode", "ses_excluded", 1, sentinel+" one", auditTimestamp(-time.Hour)),
		branchEntry("ex2", "copilot", "session-excluded", 1, sentinel+" two", auditTimestamp(-time.Hour)),
		branchEntry("keep1", "opencode", "ses_keep", 1, "Synthetic kept prompt", auditTimestamp(-time.Hour)),
	)
	sha, res := r.commitRes("Commit with excluded conversations", map[string]string{"ex.txt": "ex\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 || entries[0].EntryID != "keep1" {
		t.Fatalf("note entries = %+v, want only keep1", entries)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerCount]; len(got) != 1 || got[0] != "1" {
		t.Errorf("Count trailer = %v, want 1", got)
	}
	if got := trailers[transport.TrailerSession]; len(got) != 1 || got[0] != "opencode/ses_keep" {
		t.Errorf("Session trailers = %v, want only kept session", got)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after attach with exclusions")
	}
	for _, want := range []string{
		transport.ExcludeConversationConfigKey,
		"skipped 2 pending entries",
		"opencode/ses_excluded",
		"copilot/session-excluded",
	} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("exclusion warning missing %q:\n%s", want, res.stderr)
		}
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("exclusion warning leaked prompt text:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch warning:\n%s", res.stderr)
	}
}

func TestE2EMalformedExcludeConfigWarnsAndIsIgnored(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "malformed-no-slash")
	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/")
	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_excluded")

	r.writePending(
		branchEntry("ex1", "opencode", "ses_excluded", 1, "Synthetic excluded prompt", auditTimestamp(-time.Hour)),
		branchEntry("keep1", "opencode", "ses_keep", 1, "Synthetic kept prompt", auditTimestamp(-time.Hour)),
	)
	sha, res := r.commitRes("Commit with malformed exclusion config", map[string]string{"ex2.txt": "ex2\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 || entries[0].EntryID != "keep1" {
		t.Fatalf("note entries = %+v, want only keep1", entries)
	}
	for _, want := range []string{transport.ExcludeConversationConfigKey, "2 malformed or empty value(s)", "opencode/ses_excluded"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("warning missing %q:\n%s", want, res.stderr)
		}
	}
	if strings.Contains(res.stderr, "malformed-no-slash") {
		t.Errorf("malformed config value was echoed in warning:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after valid attach")
	}
}

func TestE2EAllExcludedEntriesWarnAndDrain(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.git("config", "--local", "--add", transport.ExcludeConversationConfigKey, "opencode/ses_excluded")
	const sentinel = "Synthetic all excluded prompt SENTINEL-ALL-EXCLUDED"
	r.writePending(branchEntry("ex1", "opencode", "ses_excluded", 1, sentinel, auditTimestamp(-time.Hour)))

	sha, res := r.commitRes("Commit all excluded", map[string]string{"all-ex.txt": "a\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if _, ok := r.note(sha); ok {
		t.Errorf("note attached even though all pending entries were excluded")
	}
	if strings.Contains(r.commitMessage(sha), "PromptPacket-") {
		t.Errorf("trailer added even though all pending entries were excluded")
	}
	if r.pendingExists() {
		t.Errorf("all-excluded pending spool was not drained")
	}
	for _, want := range []string{
		"skipped 1 pending entries",
		"opencode/ses_excluded",
		"no prompt log attached to this commit: all 1 pending entries were skipped by transport filters",
	} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("all-excluded warning missing %q:\n%s", want, res.stderr)
		}
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("all-excluded warning leaked prompt text:\n%s", res.stderr)
	}
}

// Vector 3: stale entries older than the 30-day window are not attached, warn
// with a count only, and drain like excluded entries when all are skipped.
func TestE2EStaleEntriesSkippedWithCountOnlyWarning(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	const sentinel = "Synthetic stale prompt SENTINEL-STALE"
	stale := branchEntry("stale1", "opencode", "ses_stale", 1, sentinel, auditTimestamp(-31*24*time.Hour))
	fresh := branchEntry("fresh1", "opencode", "ses_fresh", 1, "Synthetic fresh prompt", auditTimestamp(-time.Hour))
	r.writePending(stale, fresh)
	sha, res := r.commitRes("Commit with stale entry", map[string]string{"stale.txt": "s\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 || entries[0].EntryID != "fresh1" {
		t.Fatalf("note entries = %+v, want only fresh1", entries)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after partial stale skip")
	}
	if !strings.Contains(res.stderr, "1 stale pending entries older than the 30-day attach window were not attached and were dropped") {
		t.Errorf("stale warning missing:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, sentinel) || strings.Contains(res.stderr, "ses_stale") {
		t.Errorf("stale count-only warning leaked prompt/source:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch on partial stale skip:\n%s", res.stderr)
	}

	// All entries stale: warn count, warn no log attached, drain spool.
	r.writePending(stale)
	sha2, res2 := r.commitRes("Commit all stale", map[string]string{"stale.txt": "s2\n"})
	if res2.code != 0 {
		t.Fatalf("commit with all-stale spool failed: %s", res2.stderr)
	}
	if _, ok := r.note(sha2); ok {
		t.Errorf("note attached even though all pending entries were stale")
	}
	if strings.Contains(r.commitMessage(sha2), "PromptPacket-") {
		t.Errorf("trailer added for all-stale spool")
	}
	if r.pendingExists() {
		t.Errorf("all-stale pending spool was not drained")
	}
	for _, want := range []string{
		"1 stale pending entries older than the 30-day attach window were not attached and were dropped",
		"no prompt log attached to this commit: all 1 pending entries were skipped by transport filters",
	} {
		if !strings.Contains(res2.stderr, want) {
			t.Errorf("all-stale warning missing %q:\n%s", want, res2.stderr)
		}
	}
	if strings.Contains(res2.stderr, sentinel) || strings.Contains(res2.stderr, "ses_stale") {
		t.Errorf("all-stale warning leaked prompt/source:\n%s", res2.stderr)
	}
}

// Vector 8: promptOrigin orchestrator entries are excluded by default with a
// loud count/source warning; human and absent-origin entries still attach.
func TestE2EOrchestratorEntriesExcludedByDefault(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	const sentinel = "Synthetic orchestrator prompt SENTINEL-ORCHESTRATOR"
	human := branchEntry("human1", "opencode", "ses_human", 1, "Synthetic human prompt", auditTimestamp(-time.Hour))
	human.PromptOrigin = "human"
	absent := branchEntry("absent1", "copilot", "session-absent", 1, "Synthetic absent-origin prompt", auditTimestamp(-time.Hour))
	orch := branchEntry("orch1", "opencode", "ses_orch", 1, sentinel, auditTimestamp(-time.Hour))
	orch.PromptOrigin = "orchestrator"
	r.writePending(human, absent, orch)

	sha, res := r.commitRes("Commit with orchestrator entry", map[string]string{"orch.txt": "o\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 2 {
		t.Fatalf("note entries = %d, want 2 (human + absent origin)", len(entries))
	}
	for _, e := range entries {
		if e.EntryID == "orch1" {
			t.Errorf("orchestrator entry was attached by default")
		}
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerCount]; len(got) != 1 || got[0] != "2" {
		t.Errorf("Count trailer = %v, want 2", got)
	}
	for _, want := range []string{"promptOrigin orchestrator", "1 pending entries", "opencode/ses_orch"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("orchestrator warning missing %q:\n%s", want, res.stderr)
		}
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("orchestrator warning leaked prompt text:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch on orchestrator filter:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after orchestrator filter")
	}

	// All orchestrator: warn and drain, no note/trailer.
	r.writePending(orch)
	sha2, res2 := r.commitRes("Commit all orchestrator", map[string]string{"orch.txt": "o2\n"})
	if res2.code != 0 {
		t.Fatalf("all-orchestrator commit failed: %s", res2.stderr)
	}
	if _, ok := r.note(sha2); ok {
		t.Errorf("note attached when only orchestrator entries were pending")
	}
	if r.pendingExists() {
		t.Errorf("all-orchestrator spool was not drained")
	}
	if !strings.Contains(res2.stderr, "all 1 pending entries were skipped by transport filters") {
		t.Errorf("all-orchestrator summary warning missing:\n%s", res2.stderr)
	}
}

// Vector 8 opt-in (ADR 0016): when orchestratorPromptCapture is enabled and a
// matcher rule is configured, orchestrator entries survive both transport hooks
// and attach with the normal matching trailer hash; default exclusion is
// covered above. A local exact-session rule mirrors excludeConversation.
func TestE2EOrchestratorEntriesAttachWhenOptedIn(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	// Committed repo opt-in + matcher rule that does not select this entry;
	// local per-clone exact-session key selects it.
	r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"source":"opencode","sessionId":"ses_not_this"}]}`)
	r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "opencode/ses_local_orch")
	const sentinel = "Synthetic opted-in orchestrator prompt SENTINEL-ORCH-OPTED-IN"
	human := branchEntry("human1", "opencode", "ses_human", 1, "Synthetic human prompt", auditTimestamp(-time.Hour))
	human.PromptOrigin = "human"
	orch := branchEntry("orch1", "opencode", "ses_local_orch", 1, sentinel, auditTimestamp(-time.Hour))
	orch.PromptOrigin = "orchestrator"
	orch.Conversation.ParentID = "ses_parent"
	r.writePending(human, orch)

	sha, res := r.commitRes("Commit with opted-in orchestrator entry", map[string]string{"orch-opt.txt": "o\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 2 {
		t.Fatalf("note entries = %d, want human + opted-in orchestrator", len(entries))
	}
	foundOrch := false
	for _, e := range entries {
		if e.EntryID == "orch1" {
			foundOrch = true
			if e.PromptOrigin != "orchestrator" || e.Conversation.ParentID != "ses_parent" {
				t.Errorf("attached orchestrator entry origin/parent = %q/%q", e.PromptOrigin, e.Conversation.ParentID)
			}
		}
	}
	if !foundOrch {
		t.Errorf("opted-in orchestrator entry was not attached: %+v", entries)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerCount]; len(got) != 1 || got[0] != "2" {
		t.Errorf("Count trailer = %v, want 2", got)
	}
	if strings.Contains(res.stderr, "promptOrigin orchestrator") {
		t.Errorf("opted-in attach emitted default exclusion warning:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch on opted-in orchestrator attach:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("warning leaked prompt text:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after opted-in orchestrator attach")
	}

	// Malformed local exact-session value warns loudly naming the key only
	// (value-free) and is ignored; the valid local rule still includes entries.
	r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "malformed-no-slash")
	r.writePending(orch)
	sha2, res2 := r.commitRes("Commit with malformed local orchestrator rule", map[string]string{"orch-opt.txt": "o2\n"})
	if res2.code != 0 {
		t.Fatalf("second commit failed: %s", res2.stderr)
	}
	entries2 := parseNoteEntries(t, r, sha2)
	if len(entries2) != 1 || entries2[0].EntryID != "orch1" {
		t.Errorf("second note entries = %+v, want opted-in orch1", entries2)
	}
	for _, want := range []string{"promptpacket.captureOrchestratorSession", "1 malformed or empty value(s)"} {
		if !strings.Contains(res2.stderr, want) {
			t.Errorf("malformed local rule warning missing %q:\n%s", want, res2.stderr)
		}
	}
	if strings.Contains(res2.stderr, "malformed-no-slash") {
		t.Errorf("malformed local rule value echoed in warning:\n%s", res2.stderr)
	}
	if strings.Contains(res2.stderr, "promptOrigin orchestrator") {
		t.Errorf("opted-in attach emitted default orchestrator warning:\n%s", res2.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after second opted-in orchestrator attach")
	}
}

// Vector 8 opt-in vs org policy force-off: the repo commits matcher rules AND
// explicitly opts in with `settings.orchestratorPromptCapture: true` (written
// after init because init refuses an explicit out-of-policy override), while
// the pinned org policy forces/locks the setting false. The hook warns loudly
// naming the setting/policy constraint (value-free), falls back to the safe
// built-in false default, keeps the default orchestrator exclusion/count
// warning and attaches only human prompts. Removing the policy force-off or the
// safe fallback would attach the matching orchestrator entry and fail this test.
func TestE2EOrchestratorEntriesExcludedWhenOrgPolicyForcesOff(t *testing.T) {
	env := newE2EEnv(t)
	policyContent := `{"settings":{"orchestratorPromptCapture":{"forced":false}}}`
	source, rel, commit, sha := cliPolicyFixture(t, env, policyContent)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	policyJSON := cliPolicyPointerJSON(source, rel, commit, sha)
	r.writeFile(".promptpacket.json", `{"orchestratorCaptureRules":[{"matchAll":true}],"orgPolicy":`+policyJSON+`}`)
	r.initWired()

	// Explicit repo opt-in written after init: out-of-policy against the
	// in-force forced-false policy, so the hook must refuse it and fall back.
	r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"matchAll":true}],"orgPolicy":`+policyJSON+`}`)

	const sentinel = "Synthetic policy-forced-off orchestrator prompt SENTINEL-POLICY-OFF"
	human := branchEntry("human1", "opencode", "ses_policy_human", 1, "Synthetic policy human prompt", auditTimestamp(-time.Hour))
	human.PromptOrigin = "human"
	orch := branchEntry("orch1", "opencode", "ses_policy_orch", 1, sentinel, auditTimestamp(-time.Hour))
	orch.PromptOrigin = "orchestrator"
	orch.Conversation.ParentID = "ses_policy_parent"
	r.writePending(human, orch)

	commitSHA, res := r.commitRes("Commit with explicit opt-in under forced-false org policy", map[string]string{"policy-off.txt": "p\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	if strings.Contains(res.stderr, "ORG POLICY IS NOT IN FORCE") {
		t.Errorf("policy should be in force from init cache:\n%s", res.stderr)
	}
	for _, want := range []string{
		"orchestratorPromptCapture",
		"not allowed by org policy",
		"forced to false",
		"explicit out-of-policy overrides are refused",
	} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("out-of-policy fallback warning missing %q:\n%s", want, res.stderr)
		}
	}
	entries := parseNoteEntries(t, r, commitSHA)
	if len(entries) != 1 || entries[0].EntryID != "human1" {
		t.Fatalf("note entries = %+v, want only human entry (orchestrator excluded under forced-off policy fallback)", entries)
	}
	for _, want := range []string{"promptOrigin orchestrator", "1 pending entries", "opencode/ses_policy_orch"} {
		if !strings.Contains(res.stderr, want) {
			t.Errorf("forced-off orchestrator exclusion warning missing %q:\n%s", want, res.stderr)
		}
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("forced-off warning leaked prompt text:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after forced-off orchestration exclusion")
	}
}

// Direct hook-path proof that the local exact-session key alone (setting true,
// NO committed orchestratorCaptureRules) activates transport include in both
// hooks: dropping cfg.OrchestratorLocal.Rules from the hook matcher builder
// would leave the matcher inactive, exclude the orchestrator entry and fail.
func TestE2EOrchestratorEntriesAttachWithLocalRuleOnly(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.writeFile(".promptpacket.json", `{"settings":{"orchestratorPromptCapture":true}}`)
	r.git("config", "--local", "--add", "promptpacket.captureOrchestratorSession", "opencode/ses_local_only")

	const sentinel = "Synthetic local-only orchestrator prompt SENTINEL-LOCAL-ONLY"
	human := branchEntry("human1", "opencode", "ses_local_human", 1, "Synthetic local human prompt", auditTimestamp(-time.Hour))
	human.PromptOrigin = "human"
	orch := branchEntry("orch1", "opencode", "ses_local_only", 1, sentinel, auditTimestamp(-time.Hour))
	orch.PromptOrigin = "orchestrator"
	orch.Conversation.ParentID = "ses_local_parent"
	r.writePending(human, orch)

	sha, res := r.commitRes("Commit with local-only orchestrator rule", map[string]string{"local-rule.txt": "l\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 2 {
		t.Fatalf("note entries = %+v, want human + local-rule-selected orchestrator", entries)
	}
	foundOrch := false
	for _, e := range entries {
		if e.EntryID == "orch1" {
			foundOrch = true
			if e.PromptOrigin != "orchestrator" || e.Conversation.ParentID != "ses_local_parent" {
				t.Errorf("local-only orchestrator origin/parent = %q/%q", e.PromptOrigin, e.Conversation.ParentID)
			}
		}
	}
	if !foundOrch {
		t.Errorf("local-only orchestrator entry was not attached: %+v", entries)
	}
	if strings.Contains(res.stderr, "promptOrigin orchestrator") {
		t.Errorf("local-only attach emitted default orchestrator exclusion warning:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "promptpacket.captureOrchestratorSession") {
		t.Errorf("valid local-only rule triggered malformed-key warning:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch on local-only orchestrator attach:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("warning leaked prompt text:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after local-only orchestrator attach")
	}
}

// Vector 9: entries timestamped after the commit/now are warned about (count
// only) and never used to guess a branch from the reflog.
func TestE2EFutureSkewTimestampResolvesUnknownBranchAndWarnsCountOnly(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base", map[string]string{"base.txt": "base\n"})
	r.git("checkout", "-q", "-b", "feature/future")

	const sentinel = "Synthetic future-skew prompt SENTINEL-FUTURE"
	future := branchEntry("future1", "opencode", "ses_future", 1, sentinel, auditTimestamp(time.Hour))
	r.writePending(future)
	sha, res := r.commitRes("Commit with future-skew entry", map[string]string{"future.txt": "f\n"})
	if res.code != 0 {
		t.Fatalf("commit failed: %s", res.stderr)
	}
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 {
		t.Fatalf("note entries = %d, want 1", len(entries))
	}
	if entries[0].Branch != "" || entries[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("future-skew entry branch = %q/%q, want explicit unknown (never guessed)", entries[0].Branch, entries[0].BranchBasis)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	noteBody, _ := r.note(sha)
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("future-skew trailer hash = %v, want note hash", got)
	}
	if strings.Contains(res.stderr, "does not match") {
		t.Errorf("false trailer mismatch on future-skew commit:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "future clock skew") || !strings.Contains(res.stderr, "1 pending entries are timestamped after the current time") {
		t.Errorf("future-skew warning missing:\n%s", res.stderr)
	}
	if strings.Contains(res.stderr, sentinel) || strings.Contains(res.stderr, "ses_future") {
		t.Errorf("future-skew count-only warning leaked prompt/source:\n%s", res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed after future-skew attach")
	}
}

// Vector 6 (with vectors 4/7 dedupe building blocks): a resumed session
// re-emitting an already attached triple into a later commit attaches a
// duplicate container (residual), while attach dedupe collapses duplicates
// within a spool and extract dedupe keeps the first chronological occurrence.
func TestE2EResumedSessionDuplicateTripleDedupedOnAttachAndExtract(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	base := r.commit("Base", map[string]string{"base.txt": "base\n"})
	original := branchEntry("resume-entry", "opencode", "ses_resume", 1,
		"Synthetic original resumed prompt", auditTimestamp(-time.Hour))
	r.writePending(original)
	c1 := r.commit("First resumed prompt", map[string]string{"r.txt": "1\n"})

	reemit := branchEntry("resume-entry", "opencode", "ses_resume", 1,
		"Synthetic re-emitted duplicate prompt", auditTimestamp(-time.Hour))
	reemitSecond := reemit
	reemitSecond.Prompt = "Synthetic re-emitted second copy within same spool"
	r.writePending(reemit, reemitSecond)
	c2 := r.commit("Second commit re-emitting same triple", map[string]string{"r.txt": "2\n"})

	note2Entries := parseNoteEntries(t, r, c2)
	if len(note2Entries) != 1 || note2Entries[0].EntryID != "resume-entry" {
		t.Errorf("second note entries = %+v, want in-spool attach dedupe to one", note2Entries)
	}

	ext := r.cli("extract", base+".."+c2)
	if ext.code != 0 {
		t.Fatalf("extract failed: %d %s", ext.code, ext.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &got); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, ext.stdout)
	}
	if got.State != "present" || len(got.Entries) != 1 {
		t.Fatalf("extract = state %q entries %d, want present/1", got.State, len(got.Entries))
	}
	if got.Entries[0].Prompt != original.Prompt {
		t.Errorf("extract dedupe kept later prompt %q, want first chronological %q", got.Entries[0].Prompt, original.Prompt)
	}
	_ = c1
}

// Vector 10 (merge): Git invokes commit-msg but not post-commit for an
// automatic merge commit, so the merge guard skips trailers/notes on merge
// commits and keeps the pending spool for the next non-merge commit.
func TestE2EMergeCommitSkipsPendingEntriesAndKeepsSpool(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base", map[string]string{"base.txt": "base\n"})

	r.git("checkout", "-q", "-b", "side")
	r.writePending(branchEntry("side-merge", "opencode", "ses_side_merge", 1,
		"Synthetic side prompt", auditTimestamp(-time.Hour)))
	sideSHA := r.commit("Side change", map[string]string{"side.txt": "side\n"})
	if _, ok := r.note(sideSHA); !ok {
		t.Fatalf("side commit missing note")
	}
	r.git("checkout", "-q", "main")
	r.commit("Main change", map[string]string{"main.txt": "main\n"})

	const sentinel = "Synthetic merge pending prompt SENTINEL-MERGE"
	r.writePending(branchEntry("merge-pending", "opencode", "ses_merge", 1, sentinel, auditTimestamp(-time.Hour)))
	merge := r.gitRes("merge", "--no-edit", "side")
	if merge.code != 0 {
		t.Fatalf("git merge failed (code %d): %s", merge.code, merge.stderr)
	}
	mergeSHA := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	if strings.Contains(r.commitMessage(mergeSHA), "PromptPacket-") {
		t.Errorf("merge commit message got a PromptPacket trailer: %q", r.commitMessage(mergeSHA))
	}
	if _, ok := r.note(mergeSHA); ok {
		t.Errorf("merge commit unexpectedly got a note (side note copied or pending attached)")
	}
	if !r.pendingExists() {
		t.Errorf("merge commit consumed the pending spool instead of leaving it for the next commit")
	}
	if ids := pendingEntryIDs(t, r); len(ids) != 1 || ids[0] != "merge-pending" {
		t.Errorf("pending spool after merge = %v, want merge-pending", ids)
	}
	for _, want := range []string{"merge commit", "pending prompt entries were not attached", "remain"} {
		if !strings.Contains(merge.stderr, want) {
			t.Errorf("merge skip warning missing %q:\n%s", want, merge.stderr)
		}
	}
	if strings.Contains(merge.stderr, sentinel) {
		t.Errorf("merge warning leaked prompt text:\n%s", merge.stderr)
	}

	// Next non-merge commit attaches the retained pending entry with matching
	// trailer hash (commit-msg and post-commit filter/attribute identically).
	nextSHA, nextRes := r.commitRes("Next ordinary commit", map[string]string{"next.txt": "n\n"})
	if nextRes.code != 0 {
		t.Fatalf("next commit failed: %s", nextRes.stderr)
	}
	nextEntries := parseNoteEntries(t, r, nextSHA)
	if len(nextEntries) != 1 || nextEntries[0].EntryID != "merge-pending" {
		t.Errorf("next commit note entries = %+v, want merge-pending", nextEntries)
	}
	nextBody, _ := r.note(nextSHA)
	trailers := transport.ParseTrailers(r.commitMessage(nextSHA))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(nextBody)) {
		t.Errorf("next commit trailer hash mismatch after merge skip")
	}
	if strings.Contains(nextRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch after merge skip:\n%s", nextRes.stderr)
	}
}

// Vector 10 (merge conflict): git commit during conflict resolution runs both
// commit-msg and post-commit on a merge commit; both skip consistently.
func TestE2EMergeConflictCommitSkipsPendingAndKeepsSpool(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base conflict", map[string]string{"conflict.txt": "base\n"})

	r.git("checkout", "-q", "-b", "side")
	r.commit("Side modify", map[string]string{"conflict.txt": "side\n"})
	r.git("checkout", "-q", "main")
	r.commit("Main modify", map[string]string{"conflict.txt": "main\n"})

	const sentinel = "Synthetic conflict pending prompt SENTINEL-CONFLICT"
	r.writePending(branchEntry("conflict-pending", "opencode", "ses_conflict", 1, sentinel, auditTimestamp(-time.Hour)))
	conflict := r.gitRes("merge", "--no-edit", "side")
	if conflict.code == 0 {
		t.Fatalf("expected merge conflict")
	}
	r.writeFile("conflict.txt", "resolved\n")
	r.git("add", "-A")
	commitRes := r.gitRes("commit", "-m", "Merge branch 'side'")
	if commitRes.code != 0 {
		t.Fatalf("conflict resolution commit failed: %s", commitRes.stderr)
	}
	mergeSHA := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	if strings.Contains(r.commitMessage(mergeSHA), "PromptPacket-") {
		t.Errorf("conflict merge commit got a trailer: %q", r.commitMessage(mergeSHA))
	}
	if _, ok := r.note(mergeSHA); ok {
		t.Errorf("conflict merge commit unexpectedly got a note")
	}
	if !r.pendingExists() {
		t.Errorf("conflict merge commit consumed pending spool")
	}
	if !strings.Contains(commitRes.stderr, "merge commit") || !strings.Contains(commitRes.stderr, "pending prompt entries were not attached") {
		t.Errorf("conflict merge skip warning missing:\n%s", commitRes.stderr)
	}
	if strings.Contains(commitRes.stderr, sentinel) {
		t.Errorf("conflict merge warning leaked prompt text:\n%s", commitRes.stderr)
	}

	nextSHA, nextRes := r.commitRes("Next ordinary commit after conflict", map[string]string{"after.txt": "a\n"})
	if nextRes.code != 0 {
		t.Fatalf("next commit failed: %s", nextRes.stderr)
	}
	nextEntries := parseNoteEntries(t, r, nextSHA)
	if len(nextEntries) != 1 || nextEntries[0].EntryID != "conflict-pending" {
		t.Errorf("next commit note entries = %+v, want conflict-pending", nextEntries)
	}
	if strings.Contains(nextRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch after conflict merge skip:\n%s", nextRes.stderr)
	}
}

// Vector 10 (cherry-pick conflict resolution): a manual `git commit` during a
// cherry-pick conflict runs commit-msg and post-commit; Git clears
// CHERRY_PICK_HEAD before post-commit, so this is an ordinary commit and
// pending entries attach normally with a matching trailer hash.
func TestE2ECherryPickConflictResolutionCommitAttachesNormally(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base conflict", map[string]string{"conflict.txt": "base\n"})

	r.git("checkout", "-q", "-b", "side")
	r.commit("Side modify", map[string]string{"conflict.txt": "side\n"})
	sideSHA := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	r.git("checkout", "-q", "main")
	r.commit("Main modify", map[string]string{"conflict.txt": "main\n"})

	r.writePending(branchEntry("cherry-conflict", "opencode", "ses_cherry_conflict", 1,
		"Synthetic cherry conflict resolution prompt", auditTimestamp(-time.Hour)))
	conflict := r.gitRes("cherry-pick", sideSHA)
	if conflict.code == 0 {
		t.Fatalf("expected cherry-pick conflict")
	}
	r.writeFile("conflict.txt", "resolved\n")
	r.git("add", "-A")
	commitRes := r.gitRes("commit", "-m", "Cherry-pick conflict resolved")
	if commitRes.code != 0 {
		t.Fatalf("manual commit during cherry-pick conflict failed: %s", commitRes.stderr)
	}
	sha := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 || entries[0].EntryID != "cherry-conflict" {
		t.Errorf("conflict-resolution commit note entries = %+v, want cherry-conflict", entries)
	}
	noteBody, _ := r.note(sha)
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("conflict-resolution trailer hash = %v, want note hash", got)
	}
	if strings.Contains(commitRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch on cherry-pick conflict resolution:\n%s", commitRes.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed by conflict-resolution attach")
	}
}

// Vector 10 (revert): like automatic cherry-pick, an automatic `git revert`
// runs post-commit without commit-msg; the guard skips attach and keeps the
// spool. Newer Git may copy the source note (version/config dependent); the
// fixture accepts either final note presence and checks only source note/absence
// of pending entries.
func TestE2ERevertSkipsAttachAndKeepsSpool(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base", map[string]string{"base.txt": "base\n"})

	r.writePending(branchEntry("revert-target", "opencode", "ses_revert_target", 1,
		"Synthetic revert target prompt", auditTimestamp(-time.Hour)))
	targetSHA := r.commit("Target change", map[string]string{"target.txt": "target\n"})
	if _, ok := r.note(targetSHA); !ok {
		t.Fatalf("target commit missing note")
	}

	const sentinel = "Synthetic revert pending prompt SENTINEL-REVERT"
	r.writePending(branchEntry("revert-pending", "opencode", "ses_revert", 1, sentinel, auditTimestamp(-time.Hour)))
	revert := r.gitRes("revert", "--no-edit", targetSHA)
	if revert.code != 0 {
		t.Fatalf("git revert failed (code %d): %s", revert.code, revert.stderr)
	}
	revertSHA := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	revertNote, revertHasNote := r.note(revertSHA)
	if revertHasNote {
		// Version-dependent Git note copy from the source commit; the hook
		// must not have attached pending entries.
		entries, err := logschema.ParseStream([]byte(revertNote))
		if err != nil || len(entries) != 1 || entries[0].EntryID != "revert-target" {
			t.Errorf("revert copied note entries = %+v, err=%v, want only revert-target", entries, err)
		}
	}
	if !r.pendingExists() {
		t.Errorf("revert consumed pending spool; guard must keep it for the next ordinary commit")
	}
	if ids := pendingEntryIDs(t, r); len(ids) != 1 || ids[0] != "revert-pending" {
		t.Errorf("pending spool after revert = %v, want revert-pending", ids)
	}
	for _, want := range []string{"automatic revert commit", "pending prompt entries were not attached"} {
		if !strings.Contains(revert.stderr, want) {
			t.Errorf("revert skip warning missing %q:\n%s", want, revert.stderr)
		}
	}
	if strings.Contains(revert.stderr, sentinel) || strings.Contains(revert.stderr, "revert-pending") {
		t.Errorf("revert warning leaked prompt/source:\n%s", revert.stderr)
	}
	if strings.Contains(revert.stderr, "does not match") {
		t.Errorf("revert guard should skip before trailer mismatch check:\n%s", revert.stderr)
	}

	ext := r.cli("extract", revertSHA)
	if ext.code != 0 {
		t.Fatalf("extract revert commit failed: %d %s", ext.code, ext.stderr)
	}
	var extracted struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &extracted); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, ext.stdout)
	}
	if revertHasNote {
		if extracted.State != "present" || len(extracted.Entries) != 1 || extracted.Entries[0].EntryID != "revert-target" {
			t.Errorf("revert extract = state %q entries %+v, want present with only revert-target", extracted.State, extracted.Entries)
		}
	} else if extracted.State != "missing" {
		t.Errorf("revert extract state = %q, want missing when Git did not copy the source note", extracted.State)
	}

	nextSHA, nextRes := r.commitRes("Next ordinary commit after revert", map[string]string{"after.txt": "a\n"})
	if nextRes.code != 0 {
		t.Fatalf("next commit failed: %s", nextRes.stderr)
	}
	nextEntries := parseNoteEntries(t, r, nextSHA)
	if len(nextEntries) != 1 || nextEntries[0].EntryID != "revert-pending" {
		t.Errorf("next commit note entries = %+v, want revert-pending", nextEntries)
	}
	if strings.Contains(nextRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch after revert skip:\n%s", nextRes.stderr)
	}
}

// Vector 10 (cherry-pick): Git runs post-commit but not commit-msg for an
// automatic cherry-pick and copies the source commit message (including any
// promptpacket trailer). Git version/config dependent note copying: newer
// Git copies the source note with notes.rewriteRef; older Git does not. The
// guard skips pending-entry attach either way, warns accurately about
// copied/maybe-copied note/trailer state, keeps the pending spool, and does not
// create duplicate containers.
func TestE2ECherryPickSkipsAttachAndHandlesCopiedNoteVersionDependently(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base", map[string]string{"base.txt": "base\n"})

	r.git("checkout", "-q", "-b", "side")
	r.writePending(branchEntry("side-cherry", "opencode", "ses_side_cherry", 1,
		"Synthetic side cherry prompt", auditTimestamp(-time.Hour)))
	sideSHA := r.commit("Side cherry change", map[string]string{"side.txt": "side\n"})
	sideNote, ok := r.note(sideSHA)
	if !ok {
		t.Fatalf("side commit missing note")
	}
	r.git("checkout", "-q", "main")

	const sentinel = "Synthetic cherry pending prompt SENTINEL-CHERRY"
	r.writePending(branchEntry("cherry-pending", "opencode", "ses_cherry", 1, sentinel, auditTimestamp(-time.Hour)))
	cherry := r.gitRes("cherry-pick", sideSHA)
	if cherry.code != 0 {
		t.Fatalf("git cherry-pick failed (code %d): %s", cherry.code, cherry.stderr)
	}
	pickedSHA := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	pickedNote, pickedHasNote := r.note(pickedSHA)
	if !strings.Contains(r.commitMessage(pickedSHA), "PromptPacket-") {
		t.Errorf("expected copied source trailer in cherry-pick commit message, got %q", r.commitMessage(pickedSHA))
	}
	if sideNote == "" {
		t.Errorf("side note unexpectedly empty")
	}
	if pickedHasNote {
		// Newer Git copied the source note via notes.rewriteRef; the hook must
		// not have attached pending entries or duplicated the container.
		entries, err := logschema.ParseStream([]byte(pickedNote))
		if err != nil || len(entries) != 1 || entries[0].EntryID != "side-cherry" {
			t.Errorf("cherry-pick copied note entries = %+v, err=%v, want only side-cherry", entries, err)
		}
		trailers := transport.ParseTrailers(r.commitMessage(pickedSHA))
		if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(pickedNote)) {
			t.Errorf("copied cherry-pick trailer hash = %v, want copied note hash", got)
		}
	}
	if !r.pendingExists() {
		t.Errorf("cherry-pick consumed pending spool; guard must leave it for the next ordinary commit")
	}
	if ids := pendingEntryIDs(t, r); len(ids) != 1 || ids[0] != "cherry-pending" {
		t.Errorf("pending spool after cherry-pick = %v, want cherry-pending", ids)
	}
	for _, want := range []string{
		"pending prompt entries were not attached to this automatic cherry-pick commit",
		"this cherry-pick commit carries a promptpacket trailer",
		"no new note or pending entries",
	} {
		if !strings.Contains(cherry.stderr, want) {
			t.Errorf("cherry-pick warning missing %q:\n%s", want, cherry.stderr)
		}
	}
	for _, forbidden := range []string{"notes are not copied", "no prompt log is attached to this commit"} {
		if strings.Contains(cherry.stderr, forbidden) {
			t.Errorf("cherry-pick warning made absolute false claim %q:\n%s", forbidden, cherry.stderr)
		}
	}
	if strings.Contains(cherry.stderr, sentinel) {
		t.Errorf("cherry-pick stderr leaked prompt text:\n%s", cherry.stderr)
	}
	if strings.Contains(cherry.stderr, "does not match") {
		t.Errorf("cherry-pick guard should skip before trailer mismatch check:\n%s", cherry.stderr)
	}
	ext := r.cli("extract", pickedSHA)
	if ext.code != 0 {
		t.Fatalf("extract cherry-picked commit failed: %d %s", ext.code, ext.stderr)
	}
	var extracted struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(ext.stdout), &extracted); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, ext.stdout)
	}
	if pickedHasNote {
		if extracted.State != "present" || len(extracted.Entries) != 1 || extracted.Entries[0].EntryID != "side-cherry" {
			t.Errorf("cherry-picked extract = state %q entries %+v, want present with only copied source entry", extracted.State, extracted.Entries)
		}
	} else {
		if extracted.State != "missing" || len(extracted.Entries) != 0 {
			t.Errorf("cherry-picked extract = state %q entries %d, want missing when Git did not copy the note", extracted.State, len(extracted.Entries))
		}
	}

	nextSHA, nextRes := r.commitRes("Next ordinary commit after cherry-pick", map[string]string{"after.txt": "a\n"})
	if nextRes.code != 0 {
		t.Fatalf("next commit failed: %s", nextRes.stderr)
	}
	nextEntries := parseNoteEntries(t, r, nextSHA)
	if len(nextEntries) != 1 || nextEntries[0].EntryID != "cherry-pending" {
		t.Errorf("next commit note entries = %+v, want cherry-pending", nextEntries)
	}
	nextBody, _ := r.note(nextSHA)
	trailers := transport.ParseTrailers(r.commitMessage(nextSHA))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(nextBody)) {
		t.Errorf("next commit trailer hash mismatch after cherry-pick skip")
	}
	if strings.Contains(nextRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch after cherry-pick skip:\n%s", nextRes.stderr)
	}
}

// Vector 10 (rebase picks): Git runs post-commit without commit-msg for
// automatic rebase picks; pending entries stay in the spool for the next
// ordinary commit, rebased source notes/trailers are rewritten intact, and the
// warning names rebase (not cherry-pick) accurately.
func TestE2ERebasePickWithPendingKeepsSpoolAndRewritesNotes(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base", map[string]string{"base.txt": "base\n"})

	r.git("checkout", "-q", "-b", "topic")
	r.writePending(branchEntry("rebase-topic-one", "opencode", "ses_rebase_topic", 1,
		"Synthetic rebase topic prompt one", auditTimestamp(-time.Hour)))
	topic1 := r.commit("Topic one", map[string]string{"topic.txt": "t1\n"})
	r.writePending(branchEntry("rebase-topic-two", "opencode", "ses_rebase_topic", 2,
		"Synthetic rebase topic prompt two", auditTimestamp(-time.Hour)))
	topic2 := r.commit("Topic two", map[string]string{"topic.txt": "t2\n"})

	r.git("checkout", "-q", "main")
	r.commit("Main moves", map[string]string{"main.txt": "m\n"})
	r.git("checkout", "-q", "topic")

	const sentinel = "Synthetic rebase pending prompt SENTINEL-REBASE"
	r.writePending(branchEntry("rebase-pending", "opencode", "ses_rebase_pending", 1, sentinel, auditTimestamp(-time.Hour)))
	reb := r.gitRes("rebase", "main")
	if reb.code != 0 {
		t.Fatalf("rebase failed (code %d): %s", reb.code, reb.stderr)
	}
	newTopic1 := strings.TrimSpace(r.git("rev-parse", "topic~1"))
	newTopic2 := strings.TrimSpace(r.git("rev-parse", "topic"))
	if newTopic1 == topic1 || newTopic2 == topic2 {
		t.Fatalf("rebase did not rewrite topic commits")
	}
	for _, tc := range []struct {
		commit string
		entry  string
	}{
		{newTopic1, "rebase-topic-one"},
		{newTopic2, "rebase-topic-two"},
	} {
		entries := parseNoteEntries(t, r, tc.commit)
		if len(entries) != 1 || entries[0].EntryID != tc.entry {
			t.Errorf("rebased commit %s note entries = %+v, want only %s", tc.commit, entries, tc.entry)
		}
		for _, e := range entries {
			if e.EntryID == "rebase-pending" {
				t.Errorf("pending entry wrongly attached to rebased commit %s", tc.commit)
			}
		}
	}
	if !r.pendingExists() {
		t.Errorf("rebase pick consumed pending spool; guard must keep it for the next ordinary commit")
	}
	if ids := pendingEntryIDs(t, r); len(ids) != 1 || ids[0] != "rebase-pending" {
		t.Errorf("pending spool after rebase = %v, want rebase-pending", ids)
	}
	if !strings.Contains(reb.stderr, "automatic rebase commit") {
		t.Errorf("rebase warning missing rebase label:\n%s", reb.stderr)
	}
	if strings.Contains(reb.stderr, "cherry-pick") {
		t.Errorf("rebase warning mislabeled as cherry-pick:\n%s", reb.stderr)
	}
	if !strings.Contains(reb.stderr, "this rebase commit carries a promptpacket trailer") {
		t.Errorf("rebase warning missing accurate copied trailer/note wording:\n%s", reb.stderr)
	}
	if strings.Contains(reb.stderr, sentinel) || strings.Contains(reb.stderr, "rebase-pending") {
		t.Errorf("rebase warning leaked prompt/source:\n%s", reb.stderr)
	}
	if strings.Contains(reb.stderr, "does not match") {
		t.Errorf("false trailer mismatch during rebase picks:\n%s", reb.stderr)
	}

	nextSHA, nextRes := r.commitRes("Next ordinary commit after rebase", map[string]string{"after.txt": "a\n"})
	if nextRes.code != 0 {
		t.Fatalf("next commit failed: %s", nextRes.stderr)
	}
	nextEntries := parseNoteEntries(t, r, nextSHA)
	if len(nextEntries) != 1 || nextEntries[0].EntryID != "rebase-pending" {
		t.Errorf("next commit note entries = %+v, want rebase-pending", nextEntries)
	}
	nextBody, _ := r.note(nextSHA)
	trailers := transport.ParseTrailers(r.commitMessage(nextSHA))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(nextBody)) {
		t.Errorf("next commit trailer hash mismatch after rebase skip")
	}
	if strings.Contains(nextRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch after rebase skip:\n%s", nextRes.stderr)
	}
}

// Vector 10 (rebase conflict manual resolution): a manual `git commit` while
// rebase state exists writes a `commit...:` reflog action and runs commit-msg,
// so it must attach pending entries normally rather than being treated as an
// automatic rebase pick.
func TestE2ERebaseConflictManualCommitAttachesNormally(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()
	r.commit("Base conflict", map[string]string{"conflict.txt": "base\n"})

	r.git("checkout", "-q", "-b", "topic")
	r.commit("Topic conflict", map[string]string{"conflict.txt": "topic\n"})
	r.git("checkout", "-q", "main")
	r.commit("Main conflict", map[string]string{"conflict.txt": "main\n"})
	r.git("checkout", "-q", "topic")

	r.writePending(branchEntry("rebase-conflict", "opencode", "ses_rebase_conflict", 1,
		"Synthetic rebase conflict resolution prompt", auditTimestamp(-time.Hour)))
	conflict := r.gitRes("rebase", "main")
	if conflict.code == 0 {
		t.Fatalf("expected rebase conflict")
	}
	r.writeFile("conflict.txt", "resolved\n")
	r.git("add", "-A")
	commitRes := r.gitRes("commit", "-m", "Resolved rebase conflict")
	if commitRes.code != 0 {
		t.Fatalf("manual commit during rebase conflict failed: %s", commitRes.stderr)
	}
	sha := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	entries := parseNoteEntries(t, r, sha)
	if len(entries) != 1 || entries[0].EntryID != "rebase-conflict" {
		t.Errorf("rebase conflict-resolution commit note entries = %+v, want rebase-conflict", entries)
	}
	noteBody, _ := r.note(sha)
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("rebase conflict-resolution trailer hash = %v, want note hash", got)
	}
	if strings.Contains(commitRes.stderr, "does not match") {
		t.Errorf("false trailer mismatch on rebase conflict resolution:\n%s", commitRes.stderr)
	}
	if strings.Contains(commitRes.stderr, "pending prompt entries were not attached") {
		t.Errorf("manual rebase conflict-resolution commit was mistakenly treated as an automatic rebase pick:\n%s", commitRes.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool not consumed by rebase conflict-resolution attach")
	}
}
