package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/capture"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/publish"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

// TestE2EOrgPolicyUnavailableWithholdsEvidenceAndRefusesExplicitActions is
// the issue #105 regression: a repository with a committed orgPolicy pointer
// whose per-clone cache is missing (unreachable source, no fetch) must not
// write unpolicied evidence. Commits still succeed with no trailer/note and
// the pending spool retained; explicit capture/backfill/publication refuse
// value-free with recovery, leaving the remote and local notes unchanged;
// publication preview remains read-only; restoring the cache recovers.
func TestE2EOrgPolicyUnavailableWithholdsEvidenceAndRefusesExplicitActions(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()

	policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`)
	pointer := rulelayers.OrgPolicyPointer{
		Source: "https://127.0.0.1:1/synthetic-org-policy.git",
		Path:   "policy.json",
		Commit: strings.Repeat("a", 40),
		SHA256: cliShaPin(policyBytes),
	}
	r.writeFile(".promptpacket.json", cliPolicyConfig(pointer.Source, pointer.Path, pointer.Commit, pointer.SHA256))
	if err := rulelayers.WriteOrgPolicyCache(r.gitDir(), pointer, policyBytes); err != nil {
		t.Fatalf("WriteOrgPolicyCache: %v", err)
	}

	// Baseline: policy configured and cache present -> capture/commit/note
	// still work. The reasoning tail default stays ON so a spooled tail is kept.
	const tailMarker = "Synthetic reasoning tail marker for default-on regression"
	const withheldPromptMarker = "SENTINEL-WITHHELD-PROMPT-DO-NOT-ECHO"
	validEntry := e2eEntry("valid", "opencode", "ses_valid", 1, "Synthetic valid prompt", "GPT-4o", "", "gpt-4o")
	validEntry.ReasoningTail = tailMarker
	r.writePending(validEntry)
	validSHA, validCommit := r.commitRes("valid policy commit", map[string]string{"valid.txt": "v\n"})
	if validCommit.code != 0 {
		t.Fatalf("baseline commit with valid policy failed (code %d):\n%s", validCommit.code, validCommit.stderr)
	}
	if strings.Contains(validCommit.stderr, "prompt log withheld") {
		t.Errorf("in-force policy unexpectedly withheld evidence:\n%s", validCommit.stderr)
	}
	validEntries := storedNoteEntries(t, r, validSHA)
	if len(validEntries) != 1 || validEntries[0].ReasoningTail == "" || !strings.Contains(validEntries[0].ReasoningTail, tailMarker) {
		t.Errorf("baseline note entries = %+v, want one entry with retained reasoning tail", validEntries)
	}
	if !strings.Contains(r.commitMessage(validSHA), "PromptPacket-Hash:") {
		t.Errorf("baseline commit missing promptpacket trailer:\n%s", r.commitMessage(validSHA))
	}

	// Make the configured org policy unavailable by deleting the per-clone
	// cache (the committed pointer's source is unreachable; hooks must not
	// fetch). Seed a pre-existing pending spool entry that must be retained.
	policyPath, metaPath := rulelayers.PolicyCachePaths(r.gitDir())
	if err := os.Remove(policyPath); err != nil {
		t.Fatalf("remove policy cache: %v", err)
	}
	if err := os.Remove(metaPath); err != nil {
		t.Fatalf("remove policy meta: %v", err)
	}
	r.writePending(e2eEntry("withheld", "opencode", "ses_withheld", 1, "Use prompt "+withheldPromptMarker, "GPT-4o", "", "gpt-4o"))
	beforePending, err := os.ReadFile(r.pendingPath())
	if err != nil {
		t.Fatalf("read pending before commit: %v", err)
	}

	blockedSHA, blocked := r.commitRes("commit under unavailable org policy", map[string]string{"blocked.txt": "b\n"})
	if blocked.code != 0 {
		t.Fatalf("commit under unavailable policy must succeed (code %d):\n%s", blocked.code, blocked.stderr)
	}
	for _, want := range []string{
		"ORG POLICY IS NOT IN FORCE",
		"cached org policy is missing",
		"prompt log withheld",
		"pending spool retained",
		"promptpacket init",
		"backfill",
	} {
		if !strings.Contains(blocked.stderr, want) {
			t.Errorf("commit stderr missing %q:\n%s", want, blocked.stderr)
		}
	}
	for _, forbidden := range []string{"download failed", "timed out", "git fetch"} {
		if strings.Contains(strings.ToLower(blocked.stderr), forbidden) {
			t.Errorf("hook stderr suggests an attempted policy fetch (%q):\n%s", forbidden, blocked.stderr)
		}
	}
	if strings.Contains(blocked.stderr, withheldPromptMarker) {
		t.Errorf("commit stderr leaked prompt text:\n%s", blocked.stderr)
	}
	if _, ok := r.note(blockedSHA); ok {
		t.Fatal("unavailable org policy attached a prompt note")
	}
	if strings.Contains(r.commitMessage(blockedSHA), "PromptPacket-Hash:") {
		t.Fatal("unavailable org policy wrote a promptpacket trailer")
	}
	afterPending, err := os.ReadFile(r.pendingPath())
	if err != nil || string(afterPending) != string(beforePending) {
		t.Fatalf("pending spool changed under unavailable policy (err=%v):\nbefore=%s\nafter=%s", err, beforePending, afterPending)
	}

	// Explicit direct hook invocations cover both commit-msg and post-commit
	// without relying only on the installed hook chain.
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG_DIRECT")
	const directMessage = "direct commit-msg message\n"
	if err := os.WriteFile(msgFile, []byte(directMessage), 0o644); err != nil {
		t.Fatal(err)
	}
	commitMsgRes := r.invokeCommitMsg(msgFile)
	if commitMsgRes.code != 0 || !strings.Contains(commitMsgRes.stderr, "prompt log withheld") {
		t.Errorf("direct commit-msg hook = code %d stderr=%q", commitMsgRes.code, commitMsgRes.stderr)
	}
	if got, err := os.ReadFile(msgFile); err != nil || string(got) != directMessage {
		t.Errorf("direct commit-msg hook modified or added trailer to message (err=%v): %q", err, got)
	}
	postCommitRes := r.invokePostCommit()
	if postCommitRes.code != 0 || !strings.Contains(postCommitRes.stderr, "prompt log withheld") {
		t.Errorf("direct post-commit hook = code %d stderr=%q", postCommitRes.code, postCommitRes.stderr)
	}
	if _, ok := r.note(blockedSHA); ok {
		t.Fatal("direct post-commit hook attached a note under unavailable policy")
	}
	if afterDirect, err := os.ReadFile(r.pendingPath()); err != nil || string(afterDirect) != string(beforePending) {
		t.Fatalf("direct hooks changed pending spool (err=%v):\nbefore=%s\nafter=%s", err, beforePending, afterDirect)
	}

	// Explicit capture refuses before writing pending spool or advancing the
	// watermark, and is value-free.
	wmPath := capture.WatermarkPath(r.gitDir())
	wmBefore, wmBeforeErr := os.ReadFile(wmPath)
	capRes := r.cli("capture", "--json")
	if capRes.code != 1 || capRes.stdout != "" || !strings.Contains(capRes.stderr, "privacy layer is not in force") || !strings.Contains(capRes.stderr, "promptpacket init") {
		t.Errorf("capture under unavailable policy = code %d stdout=%q stderr=%q", capRes.code, capRes.stdout, capRes.stderr)
	}
	if strings.Contains(capRes.stderr, withheldPromptMarker) {
		t.Errorf("capture stderr leaked prompt text:\n%s", capRes.stderr)
	}
	if afterCap, err := os.ReadFile(r.pendingPath()); err != nil || string(afterCap) != string(beforePending) {
		t.Fatalf("capture changed pending spool (err=%v):\nbefore=%s\nafter=%s", err, beforePending, afterCap)
	}
	wmAfterCap, wmAfterCapErr := os.ReadFile(wmPath)
	if (wmBeforeErr == nil) != (wmAfterCapErr == nil) || string(wmBefore) != string(wmAfterCap) {
		t.Fatalf("capture advanced/changed capture watermark (before err=%v, after err=%v)", wmBeforeErr, wmAfterCapErr)
	}

	// Explicit backfill refuses non-zero before attaching any local note, and
	// leaves the existing notes ref, spool and watermark unchanged.
	notesOIDBefore := repoNotesOID(t, r)
	bfRes := r.cli("backfill", "--range", "HEAD", "--json")
	if bfRes.code != 1 || bfRes.stdout != "" || !strings.Contains(bfRes.stderr, "privacy layer is not in force") || !strings.Contains(bfRes.stderr, "promptpacket init") {
		t.Errorf("backfill under unavailable policy = code %d stdout=%q stderr=%q", bfRes.code, bfRes.stdout, bfRes.stderr)
	}
	if _, ok := r.note(blockedSHA); ok {
		t.Fatal("backfill attached a note under unavailable policy")
	}
	if got := repoNotesOID(t, r); got != notesOIDBefore {
		t.Fatalf("backfill changed local notes ref: %s -> %s", notesOIDBefore, got)
	}
	if afterBF, err := os.ReadFile(r.pendingPath()); err != nil || string(afterBF) != string(beforePending) {
		t.Fatalf("backfill changed pending spool (err=%v)", err)
	}
	if wmAfterBF, err := os.ReadFile(wmPath); (wmBeforeErr == nil) != (err == nil) || string(wmBefore) != string(wmAfterBF) {
		t.Fatalf("backfill changed capture watermark (err=%v)", err)
	}

	// Publish a branch ref first so the remote has real refs to compare; the
	// pre-push hook never writes notes.
	if push := r.gitRes("push", "-q", "origin", "main"); push.code != 0 {
		t.Fatalf("push branch failed (code %d): %s", push.code, push.stderr)
	}
	remoteBefore := remoteRefsSnapshot(t, env, bare)
	localNotesBefore := repoNotesOID(t, r)

	// backfill --push refuses with no remote write.
	bfPush := r.cli("backfill", "--range", "HEAD", "--push", "--remote", "origin")
	if bfPush.code != 1 || bfPush.stdout != "" || !strings.Contains(bfPush.stderr, "privacy layer is not in force") || !strings.Contains(bfPush.stderr, "promptpacket init") {
		t.Errorf("backfill --push under unavailable policy = code %d stdout=%q stderr=%q", bfPush.code, bfPush.stdout, bfPush.stderr)
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Fatalf("backfill --push changed remote refs:\nbefore=%q\nafter=%q", remoteBefore, got)
	}
	if got := repoNotesOID(t, r); got != localNotesBefore {
		t.Fatalf("backfill --push changed local notes ref: %s -> %s", localNotesBefore, got)
	}

	tempRefs := func() string {
		return strings.TrimSpace(r.git("for-each-ref", "--format=%(refname)", "refs/promptpacket/"))
	}
	if got := tempRefs(); got != "" {
		t.Fatalf("backfill --push left publish temp refs: %q", got)
	}
	// Seed a pre-existing local publication-status file that every refusal
	// must leave byte-identical (no readiness/status bookkeeping rewrite).
	statusPath := filepath.Join(r.gitDir(), "promptpacket", "publish-status.json")
	if err := os.MkdirAll(filepath.Dir(statusPath), 0o755); err != nil {
		t.Fatal(err)
	}
	const sentinelStatus = "{\"schemaVersion\":\"promptpacket-publish-status/0.1\",\"remotes\":{\"origin\":{\"remote\":\"origin\",\"notesRef\":\"refs/notes/promptpacket\",\"status\":\"synced\",\"lastError\":\"sentinel-status-keep\"}}}\n"
	if err := os.WriteFile(statusPath, []byte(sentinelStatus), 0o644); err != nil {
		t.Fatal(err)
	}

	// Publication preview remains read-only and unaffected.
	preview := r.cli("publish", "--json")
	if preview.code != 0 {
		t.Fatalf("publish preview under unavailable policy = code %d stdout=%q stderr=%q", preview.code, preview.stdout, preview.stderr)
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Fatalf("publish preview changed remote refs:\nbefore=%q\nafter=%q", remoteBefore, got)
	}
	if got := repoNotesOID(t, r); got != localNotesBefore {
		t.Fatalf("publish preview changed local notes ref: %s -> %s", localNotesBefore, got)
	}
	if got := tempRefs(); got != "" {
		t.Fatalf("publish preview left publish temp refs: %q", got)
	}
	if got, err := os.ReadFile(statusPath); err != nil || string(got) != sentinelStatus {
		t.Fatalf("publish preview changed publish-status.json (err=%v): %q", err, got)
	}

	// publish --push refuses with failed status + value-free recovery and no
	// remote ref, local notes or temp ref change.
	pub := r.cli("publish", "--push", "--json")
	if pub.code != 1 || !strings.Contains(pub.stderr, "publication withheld") {
		t.Errorf("publish --push under unavailable policy = code %d stdout=%q stderr=%q", pub.code, pub.stdout, pub.stderr)
	}
	var pubRep struct {
		OK                bool   `json:"ok"`
		ExitCode          int    `json:"exitCode"`
		Error             string `json:"error"`
		Status            string `json:"status"`
		PublicationStatus string `json:"publicationStatus"`
		Recovery          string `json:"recovery"`
	}
	if err := json.Unmarshal([]byte(pub.stdout), &pubRep); err != nil {
		t.Fatalf("publish --push JSON: %v\n%s", err, pub.stdout)
	}
	if pubRep.OK || pubRep.ExitCode != 1 || pubRep.Status != "failed" || pubRep.PublicationStatus != "failed" ||
		!strings.Contains(pubRep.Error, "publication withheld") ||
		!strings.Contains(pubRep.Recovery, "promptpacket init") || !strings.Contains(pubRep.Recovery, "config") || !strings.Contains(pubRep.Recovery, "doctor") {
		t.Errorf("publish refusal report = %+v", pubRep)
	}
	for _, output := range []string{pub.stdout, pub.stderr} {
		for _, forbidden := range []string{pointer.Source, withheldPromptMarker, "user:pass", tailMarker} {
			if strings.Contains(output, forbidden) {
				t.Errorf("publish refusal output leaked %q:\nstdout=%s\nstderr=%s", forbidden, pub.stdout, pub.stderr)
			}
		}
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Fatalf("publish --push changed remote refs:\nbefore=%q\nafter=%q", remoteBefore, got)
	}
	if got := repoNotesOID(t, r); got != localNotesBefore {
		t.Fatalf("publish --push changed local notes ref: %s -> %s", localNotesBefore, got)
	}
	if got := remoteRefExists(t, env, bare, logschema.NoteRef); got {
		t.Fatal("publish --push published notes despite unavailable policy")
	}
	if got := tempRefs(); got != "" {
		t.Fatalf("publish --push left publish temp refs: %q", got)
	}
	if got, err := os.ReadFile(statusPath); err != nil || string(got) != sentinelStatus {
		t.Fatalf("publish --push changed publish-status.json (err=%v): %q", err, got)
	}

	// Human (non-JSON) publish --push refusal prints accurate withheld wording
	// and recovery, not the bounded-retry/refused-without-write mislabel.
	plain := r.cli("publish", "--push")
	if plain.code != 1 || !strings.Contains(plain.stderr, "publication withheld") {
		t.Errorf("human publish --push under unavailable policy = code %d stdout=%q stderr=%q", plain.code, plain.stdout, plain.stderr)
	}
	for _, want := range []string{
		"Status: failed — publication withheld before any remote write or local notes reconciliation",
		"remote and local notes refs were left unchanged",
		"Recovery: restore connectivity and re-pull the configured policy/rules with promptpacket init",
		"Publication status: failed",
	} {
		if !strings.Contains(plain.stdout, want) {
			t.Errorf("human publish refusal stdout missing %q:\n%s", want, plain.stdout)
		}
	}
	for _, forbidden := range []string{"bounded non-force retries", pointer.Source, withheldPromptMarker, "user:pass", tailMarker} {
		if strings.Contains(plain.stdout, forbidden) || strings.Contains(plain.stderr, forbidden) {
			t.Errorf("human publish refusal output contained %q:\nstdout=%s\nstderr=%s", forbidden, plain.stdout, plain.stderr)
		}
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Fatalf("human publish --push changed remote refs:\nbefore=%q\nafter=%q", remoteBefore, got)
	}
	if got := repoNotesOID(t, r); got != localNotesBefore {
		t.Fatalf("human publish --push changed local notes ref: %s -> %s", localNotesBefore, got)
	}
	if got := tempRefs(); got != "" {
		t.Fatalf("human publish --push left publish temp refs: %q", got)
	}
	if got, err := os.ReadFile(statusPath); err != nil || string(got) != sentinelStatus {
		t.Fatalf("human publish --push changed publish-status.json (err=%v): %q", err, got)
	}

	// Recovery: restoring the verified policy cache clears the gate. Explicit
	// publication succeeds and the retained pending spool attaches on the next
	// commit.
	if err := rulelayers.WriteOrgPolicyCache(r.gitDir(), pointer, policyBytes); err != nil {
		t.Fatalf("restore policy cache: %v", err)
	}
	if res := r.cli("publish", "--push", "--json"); res.code != 0 {
		t.Fatalf("publish --push after restoring policy = code %d stdout=%q stderr=%q", res.code, res.stdout, res.stderr)
	}
	if !remoteRefExists(t, env, bare, logschema.NoteRef) {
		t.Fatal("valid local notes failed to publish after policy restoration")
	}
	recoveredSHA, recovered := r.commitRes("recovery commit after policy restored", map[string]string{"recovered.txt": "r\n"})
	if recovered.code != 0 {
		t.Fatalf("recovery commit failed (code %d):\n%s", recovered.code, recovered.stderr)
	}
	if strings.Contains(recovered.stderr, "prompt log withheld") {
		t.Errorf("restored policy still withheld evidence:\n%s", recovered.stderr)
	}
	recoveredEntries := storedNoteEntries(t, r, recoveredSHA)
	foundRetained := false
	for _, e := range recoveredEntries {
		if e.EntryID == "withheld" {
			foundRetained = true
		}
	}
	if !foundRetained {
		t.Errorf("retained pending spool entry was not attached after policy restoration: %+v", recoveredEntries)
	}
}

// TestE2ERequiredRepoRulesUnavailableWithholdsCaptureAndBackfill covers a
// malformed committed required repo rules layer: explicit capture and backfill
// refuse before writing local evidence or any remote publication.
func TestE2ERequiredRepoRulesUnavailableWithholdsCaptureAndBackfill(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	bare := r.addBareRemote("origin")
	r.initWired()
	r.writeFile(".promptpacket-rules.json", `{"schemaVersion":"promptpacket-rules/0.1","rules":[{"id":"bad-regex","pattern":"SYNTHETIC_BAD_[","type":"token"}]}`)

	dbPath := filepath.Join(t.TempDir(), "opencode-required-rules.db")
	writeOpenCodeE2EDB(t, dbPath, r.dir)
	extra := []string{"OPENCODE_DB=" + dbPath}

	// Capture refuses non-zero before writing any pending spool entry or
	// advancing the watermark.
	capRes := r.cliEnv(extra, "capture", "--json")
	if capRes.code != 1 || capRes.stdout != "" || !strings.Contains(capRes.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(capRes.stderr, "privacy layer is not in force") || !strings.Contains(capRes.stderr, "promptpacket init") {
		t.Errorf("capture with invalid repo rules = code %d stdout=%q stderr=%q", capRes.code, capRes.stdout, capRes.stderr)
	}
	if r.pendingExists() {
		t.Fatal("capture under invalid repo rules wrote a pending spool")
	}
	if _, err := os.Stat(capture.WatermarkPath(r.gitDir())); !os.IsNotExist(err) {
		t.Fatalf("capture under invalid repo rules wrote a watermark (err=%v)", err)
	}

	// Backfill refuses before attaching any local note or remote write.
	commit := r.commitAt(time.Now().UTC(), "commit with scannable prompt", map[string]string{"backfill.txt": "b\n"})
	remoteBefore := remoteRefsSnapshot(t, env, bare)
	bfRes := r.cliEnv(extra, "backfill", "--range", commit, "--push", "--remote", "origin")
	if bfRes.code != 1 || bfRes.stdout != "" || !strings.Contains(bfRes.stderr, "REPO REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(bfRes.stderr, "privacy layer is not in force") {
		t.Errorf("backfill --push with invalid repo rules = code %d stdout=%q stderr=%q", bfRes.code, bfRes.stdout, bfRes.stderr)
	}
	if _, ok := r.note(commit); ok {
		t.Fatal("backfill --push under invalid repo rules attached a local note")
	}
	if got := remoteRefsSnapshot(t, env, bare); got != remoteBefore {
		t.Fatalf("backfill --push under invalid repo rules changed remote refs:\nbefore=%q\nafter=%q", remoteBefore, got)
	}
}

func TestPrintPublishPlainWithheldAndCancelledPushFailures(t *testing.T) {
	t.Run("withheld refusal", func(t *testing.T) {
		var buf bytes.Buffer
		printPublishPlain(&buf, publish.Result{
			Remote: "origin", NotesRef: logschema.NoteRef, Status: "failed", PublicationStatus: "failed",
			Recovery: "restore connectivity and re-pull policy/rules with promptpacket init, inspect config/doctor, then retry",
			Withheld: true,
		})
		out := buf.String()
		for _, want := range []string{
			"Status: failed — publication withheld before any remote write or local notes reconciliation",
			"Publication status: failed",
			"Recovery: restore connectivity and re-pull policy/rules with promptpacket init",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("withheld human output missing %q:\n%s", want, out)
			}
		}
		for _, forbidden := range []string{"bounded non-force retries", "did not complete under"} {
			if strings.Contains(out, forbidden) {
				t.Errorf("withheld human output mislabeled with %q:\n%s", forbidden, out)
			}
		}
	})

	t.Run("cancelled-context push failure is not mislabeled as withheld", func(t *testing.T) {
		var buf bytes.Buffer
		printPublishPlain(&buf, publish.Result{
			Remote: "origin", NotesRef: logschema.NoteRef, Status: "failed", PublicationStatus: "failed",
			// No LastFailure, no Recovery and no Withheld: the push-mode
			// cancelled-context shape. It must not render privacy/withheld text.
		})
		out := buf.String()
		if strings.Contains(out, "publication withheld") || strings.Contains(out, "privacy layer") || strings.Contains(out, "configuration is not in force") {
			t.Errorf("cancelled-context push output mislabeled as withheld:\n%s", out)
		}
		for _, want := range []string{
			"Status: failed — publication did not complete before any remote write or local notes reconciliation",
			"Publication status: failed",
			"Recovery: promptpacket publish --push --remote origin",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("cancelled-context human output missing %q:\n%s", want, out)
			}
		}
	})
}
