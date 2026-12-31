package transport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

func isolateHookUserConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("AppData", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	return dir
}

func hookMachineConfigPath(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(dir, "promptpacket", "config.json")
}

func writeHookRepoConfig(t *testing.T, r gitutil.Repo, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.Root, config.RepoConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func testPolicyPointer(policyBytes []byte) rulelayers.OrgPolicyPointer {
	return rulelayers.OrgPolicyPointer{
		Source: "https://github.com/acme/promptpacket-policy.git",
		Path:   "policy.json",
		Commit: strings.Repeat("a", 40),
		SHA256: sha256PinForTransport(policyBytes),
	}
}

func sha256PinForTransport(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func policyRepoConfig(pointer rulelayers.OrgPolicyPointer) string {
	return `{"orgPolicy":{"source":"` + pointer.Source + `","path":"` + pointer.Path + `","commit":"` + pointer.Commit + `","sha256":"` + pointer.SHA256 + `"}}`
}

func hookEntryAt(id string, ts time.Time) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: "opencode", ID: "ses_cfg"},
		Sequence:      1,
		Timestamp:     ts.UTC().Format(time.RFC3339Nano),
		Prompt:        "Synthetic config hook prompt " + id,
		Model:         logschema.Model{Name: "GPT-4o", RawID: "gpt-4o"},
	}
}

func noteEntryIDsForHook(t *testing.T, r gitutil.Repo) []string {
	t.Helper()
	head, err := r.RunString("rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	body, exists, err := r.ReadNote(logschema.NoteRef, strings.TrimSpace(head))
	if err != nil {
		t.Fatalf("ReadNote: %v", err)
	}
	if !exists {
		return nil
	}
	entries, err := logschema.ParseStream(body)
	if err != nil {
		t.Fatalf("parse note: %v\n%s", err, body)
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.EntryID)
	}
	return ids
}

func TestConfiguredDefaultsMatchTransportConstants(t *testing.T) {
	if got := time.Duration(config.DefaultInt(config.SettingAttachStaleWindowDays)) * 24 * time.Hour; got != DefaultStaleWindow {
		t.Errorf("DefaultStaleWindow = %s, config attachStaleWindowDays default = %s", DefaultStaleWindow, got)
	}
	if got := time.Duration(config.DefaultInt(config.SettingHookTimeoutSeconds)) * time.Second; got != DefaultHookTimeout {
		t.Errorf("DefaultHookTimeout = %s, config hookTimeoutSeconds default = %s", DefaultHookTimeout, got)
	}
}

func TestHookStaleWindowOverrideRepoMachineAndOrgPolicy(t *testing.T) {
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	old := hookEntryAt("old", fixedNow.Add(-10*24*time.Hour))
	fresh := hookEntryAt("fresh", fixedNow.Add(-time.Hour))

	t.Run("repo config", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		writeHookRepoConfig(t, r, `{"settings":{"attachStaleWindowDays":7}}`)
		writeTimeoutPending(t, r, old, fresh)
		var stderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		out := stderr.String()
		if !strings.Contains(out, "1 stale pending entries older than the 7-day attach window were not attached and were dropped") {
			t.Errorf("repo stale override warning missing configured 7-day window:\n%s", out)
		}
		ids := noteEntryIDsForHook(t, r)
		if len(ids) != 1 || ids[0] != "fresh" {
			t.Errorf("note entries = %v, want only fresh", ids)
		}
	})

	t.Run("machine config", func(t *testing.T) {
		cfgDir := isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		machine := hookMachineConfigPath(t, cfgDir)
		if err := os.MkdirAll(filepath.Dir(machine), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(machine, []byte(`{"settings":{"attachStaleWindowDays":9}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		writeTimeoutPending(t, r, old, fresh)
		var stderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		out := stderr.String()
		if !strings.Contains(out, "1 stale pending entries older than the 9-day attach window were not attached and were dropped") {
			t.Errorf("machine stale override warning missing configured 9-day window:\n%s", out)
		}
		ids := noteEntryIDsForHook(t, r)
		if len(ids) != 1 || ids[0] != "fresh" {
			t.Errorf("note entries = %v, want only fresh", ids)
		}
	})

	t.Run("org policy lock on default", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`)
		pointer := testPolicyPointer(policyBytes)
		writeHookRepoConfig(t, r, policyRepoConfig(pointer))
		if err := rulelayers.WriteOrgPolicyCache(r.CommonGitDir(), pointer, policyBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		writeTimeoutPending(t, r, old, fresh)
		var stderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		out := stderr.String()
		if !strings.Contains(out, "1 stale pending entries older than the 7-day attach window were not attached and were dropped") {
			t.Errorf("org policy stale window warning missing configured 7-day window:\n%s", out)
		}
		if strings.Contains(out, "ORG POLICY IS NOT IN FORCE") {
			t.Errorf("valid policy cache warned not in force:\n%s", out)
		}
		ids := noteEntryIDsForHook(t, r)
		if len(ids) != 1 || ids[0] != "fresh" {
			t.Errorf("note entries = %v, want only fresh", ids)
		}
	})
}

func TestHookOutOfPolicyStaleOverrideWarnsLoudAndFallsBackSafely(t *testing.T) {
	isolateHookUserConfig(t)
	r, _ := newTimeoutHookRepo(t)
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`)
	pointer := testPolicyPointer(policyBytes)
	writeHookRepoConfig(t, r, `{"settings":{"attachStaleWindowDays":3},"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
	if err := rulelayers.WriteOrgPolicyCache(r.CommonGitDir(), pointer, policyBytes); err != nil {
		t.Fatal(err)
	}
	// Entry is 10 days old: rejected explicit 3 would drop it; safe fallback
	// uses built-in default 30 (within policy bounds), so it attaches.
	writeTimeoutPending(t, r, hookEntryAt("ten-days", fixedNow.Add(-10*24*time.Hour)))
	var stderr bytes.Buffer
	if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
		t.Fatalf("HookPostCommitWithOptions: %v", err)
	}
	out := stderr.String()
	for _, want := range []string{"setting \"attachStaleWindowDays\"", "below the org policy minimum 7", "refused, never clamped"} {
		if !strings.Contains(out, want) {
			t.Errorf("out-of-policy hook warning missing %q:\n%s", want, out)
		}
	}
	ids := noteEntryIDsForHook(t, r)
	if len(ids) != 1 || ids[0] != "ten-days" {
		t.Errorf("safe fallback did not use default window (entries = %v)", ids)
	}
	if _, err := os.Stat(PendingPath(r)); err == nil {
		t.Errorf("pending spool not consumed after attach")
	}
}

func TestHookInvalidSettingWarnsAndBuiltinRedactionFloorRefused(t *testing.T) {
	isolateHookUserConfig(t)
	r, _ := newTimeoutHookRepo(t)
	writeHookRepoConfig(t, r, `{"settings":{"disableBuiltInRedaction":true,"attachStaleWindowDay":7}}`)
	fixedNow := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	const syntheticKey = "sk-CORPUSfakekey000000000000000000000000"
	entry := hookEntryAt("floor", fixedNow.Add(-time.Hour))
	entry.Prompt = "Use " + syntheticKey + " for the call"
	writeTimeoutPending(t, r, entry)
	var stderr bytes.Buffer
	if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
		t.Fatalf("HookPostCommitWithOptions: %v", err)
	}
	out := stderr.String()
	if !strings.Contains(out, "disableBuiltInRedaction") || !strings.Contains(out, "built-in redaction is an immutable security floor") {
		t.Errorf("redaction floor attempt not refused loudly in hook:\n%s", out)
	}
	if !strings.Contains(out, "attachStaleWindowDay") || !strings.Contains(out, "unknown setting") {
		t.Errorf("unknown setting not warned loudly naming key:\n%s", out)
	}
	head, _ := r.RunString("rev-parse", "HEAD")
	body, ok, err := r.ReadNote(logschema.NoteRef, strings.TrimSpace(head))
	if err != nil || !ok {
		t.Fatalf("note missing after hook with config errors: ok=%v err=%v", ok, err)
	}
	if strings.Contains(string(body), syntheticKey) || !strings.Contains(string(body), "[REDACTED:api-key]") {
		t.Errorf("built-in redaction not active after floor attempt: %s", body)
	}
	if strings.Contains(string(body), "disableBuiltInRedaction") {
		t.Errorf("config problem leaked into note body: %s", body)
	}
}

func TestHookTimeoutUsesConfiguredValueRepoMachineAndOrgPolicy(t *testing.T) {
	msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
	original := []byte("Synthetic commit message\n")
	if err := os.WriteFile(msgFile, original, 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, r gitutil.Repo) {
		t.Helper()
		start := time.Now()
		var stderr bytes.Buffer
		err := HookCommitMsgWithOptions(r, msgFile, &stderr, HookOptions{
			HookStep: func(ctx context.Context, phase string) error {
				<-ctx.Done()
				return ctx.Err()
			},
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("configured timeout hook returned error: %v", err)
		}
		if elapsed < 700*time.Millisecond || elapsed > 3*time.Second {
			t.Errorf("elapsed %s, want about the configured 1s timeout", elapsed)
		}
		out := stderr.String()
		for _, want := range []string{"commit-msg hook exceeded", "1s internal commit-path timeout", "commit succeeds", "warn-only"} {
			if !strings.Contains(out, want) {
				t.Errorf("configured timeout warning missing %q:\n%s", want, out)
			}
		}
		got, err := os.ReadFile(msgFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(original) {
			t.Errorf("message changed on configured timeout: %q", got)
		}
	}

	t.Run("repo config", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		writeHookRepoConfig(t, r, `{"settings":{"hookTimeoutSeconds":1}}`)
		run(t, r)
	})
	t.Run("machine config", func(t *testing.T) {
		cfgDir := isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		machine := hookMachineConfigPath(t, cfgDir)
		if err := os.MkdirAll(filepath.Dir(machine), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(machine, []byte(`{"settings":{"hookTimeoutSeconds":1}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		run(t, r)
	})
	t.Run("org policy lock on default", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		policyBytes := []byte(`{"settings":{"hookTimeoutSeconds":{"min":1,"max":1}}}`)
		pointer := testPolicyPointer(policyBytes)
		writeHookRepoConfig(t, r, policyRepoConfig(pointer))
		if err := rulelayers.WriteOrgPolicyCache(r.CommonGitDir(), pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		run(t, r)
	})
}

func TestHookReasoningTailCaptureStripsSpooledTails(t *testing.T) {
	fixedNow := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	newEntry := func() logschema.Entry {
		e := hookEntryAt("reasoning-tail-entry", fixedNow.Add(-time.Minute))
		e.ReasoningTail = "spooled reasoning tail marker [REDACTED:secret]"
		return e
	}

	t.Run("false strips tail in both hooks and trailer hash matches note", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		writeHookRepoConfig(t, r, `{"settings":{"reasoningTailCapture":false}}`)
		writeTimeoutPending(t, r, newEntry())

		msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
		if err := os.WriteFile(msgFile, []byte("Synthetic reasoning commit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var commitStderr bytes.Buffer
		if err := HookCommitMsgWithOptions(r, msgFile, &commitStderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookCommitMsgWithOptions: %v", err)
		}
		msgData, err := os.ReadFile(msgFile)
		if err != nil {
			t.Fatal(err)
		}
		trailers := ParseTrailers(string(msgData))
		hashes := trailers[TrailerHash]
		if len(hashes) != 1 {
			t.Fatalf("trailer hashes = %v, want 1 (message:\n%s)", hashes, msgData)
		}

		var postStderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &postStderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		head, err := r.RunString("rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		body, exists, err := r.ReadNote(logschema.NoteRef, strings.TrimSpace(head))
		if err != nil || !exists {
			t.Fatalf("note exists=%v err=%v", exists, err)
		}
		entries, perr := logschema.ParseStream(body)
		if perr != nil || len(entries) != 1 {
			t.Fatalf("note entries = %+v err=%v", entries, perr)
		}
		if entries[0].ReasoningTail != "" {
			t.Errorf("note reasoningTail = %q, want stripped before attach", entries[0].ReasoningTail)
		}
		if strings.Contains(string(body), "spooled reasoning tail marker") {
			t.Errorf("note body leaked stripped reasoning tail: %s", body)
		}
		kept, _ := filterPendingEntriesWithTailOptions([]logschema.Entry{newEntry()}, nil, fixedNow, 30, false, true)
		if len(kept) != 1 || kept[0].ReasoningTail != "" {
			t.Errorf("filtered entries with omitReasoningTail = %+v, want tail stripped", kept)
		}
		keptTrue, _ := filterPendingEntriesWithTailOptions([]logschema.Entry{newEntry()}, nil, fixedNow, 30, false, false)
		if len(keptTrue) != 1 || keptTrue[0].ReasoningTail == "" {
			t.Errorf("filtered entries with capture enabled = %+v, want tail kept", keptTrue)
		}
	})

	t.Run("true regression preserves tail by default", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		writeTimeoutPending(t, r, newEntry())
		var stderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		head, err := r.RunString("rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		body, exists, err := r.ReadNote(logschema.NoteRef, strings.TrimSpace(head))
		if err != nil || !exists {
			t.Fatalf("note exists=%v err=%v", exists, err)
		}
		entries, perr := logschema.ParseStream(body)
		if perr != nil || len(entries) != 1 {
			t.Fatalf("note entries = %+v err=%v", entries, perr)
		}
		if entries[0].ReasoningTail == "" {
			t.Errorf("default reasoningTailCapture true dropped the tail")
		}
	})

	t.Run("org policy force-off warns loud on explicit repo true and still strips", func(t *testing.T) {
		isolateHookUserConfig(t)
		r, _ := newTimeoutHookRepo(t)
		policyBytes := []byte(`{"settings":{"reasoningTailCapture":{"forced":false}}}`)
		pointer := testPolicyPointer(policyBytes)
		writeHookRepoConfig(t, r, `{"settings":{"reasoningTailCapture":true},"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
		if err := rulelayers.WriteOrgPolicyCache(r.CommonGitDir(), pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		writeTimeoutPending(t, r, newEntry())
		var stderr bytes.Buffer
		if err := HookPostCommitWithOptions(r, &stderr, HookOptions{Now: func() time.Time { return fixedNow }}); err != nil {
			t.Fatalf("HookPostCommitWithOptions: %v", err)
		}
		out := stderr.String()
		if !strings.Contains(out, "reasoningTailCapture") || !strings.Contains(out, "not allowed by org policy") || !strings.Contains(out, "forced to false") {
			t.Errorf("hook warning missing reasoningTailCapture policy violation:\n%s", out)
		}
		head, err := r.RunString("rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		body, exists, err := r.ReadNote(logschema.NoteRef, strings.TrimSpace(head))
		if err != nil || !exists {
			t.Fatalf("note exists=%v err=%v", exists, err)
		}
		entries, perr := logschema.ParseStream(body)
		if perr != nil || len(entries) != 1 {
			t.Fatalf("note entries = %+v err=%v", entries, perr)
		}
		if entries[0].ReasoningTail != "" {
			t.Errorf("org policy force-off did not strip spooled reasoningTail: %q", entries[0].ReasoningTail)
		}
	})
}
