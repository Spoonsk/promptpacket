package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestE2ECommitPathMakesNoNetworkCalls proves commit-msg/post-commit make no
// network call and invoke no git fetch/push/remote helper:
//
//   - origin points at an unreachable URL and the committed orgRules and
//     orgPolicy pointers name unreachable org sources with no per-clone cache,
//     so any accidental refresh/fetch would fail loudly (download failed) or
//     block;
//   - GIT_TRACE logs every git process the installed hook binary spawns; the
//     commit hook still succeeds, withholds prompt capture/attachment, warns
//     that cached org rules and org policy are missing (no fetch attempt), and
//     the trace contains no git fetch/push/ls-remote/remote-helper invocation.
//
// The pre-push hook is offline by design (no network, no remote writes) and is
// not on the commit path; explicit notes publication (promptpacket publish
// --push / backfill --push) lives outside this closure and commit-path test.
func TestE2ECommitPathMakesNoNetworkCalls(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	// init needs a configured remote; use a local bare remote for wiring, then
	// point origin at an unreachable URL before the commit under test.
	origin := r.addBareRemote("origin")
	r.initWired()
	r.git("remote", "set-url", "origin", "https://127.0.0.1:1/unreachable-repo.git")
	if got := strings.TrimSpace(r.git("remote", "get-url", "origin")); !strings.Contains(got, "127.0.0.1:1") {
		t.Fatalf("origin was not repointed to unreachable URL: %q", got)
	}
	_ = origin

	// Committed orgRules and orgPolicy pointers pointing at unreachable
	// sources; both caches are intentionally absent so the hook must warn
	// from cache lookup only and must NOT fetch.
	orgPointer := `{"source":"https://127.0.0.1:1/synthetic-org-rules.git","path":"rules.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}`
	policyPointer := `{"source":"https://127.0.0.1:1/synthetic-org-policy.git","path":"policy.json","commit":"` + strings.Repeat("c", 40) + `","sha256":"sha256:` + strings.Repeat("d", 64) + `"}`
	r.writeFile(".promptpacket.json", `{"orgRules":`+orgPointer+`,"orgPolicy":`+policyPointer+`}`)
	const sentinel = "SENTINEL-NO-NETWORK-PROMPT-DO-NOT-ECHO"
	const syntheticKey = "sk-CORPUSfakekey000000000000000000000000"
	r.writePending(e2eEntry("nn1", "opencode", "ses_no_network", 1, "Use "+syntheticKey+" in the synthetic no-network check "+sentinel, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929"))
	r.writeFile("no-network.txt", "synthetic commit content\n")
	r.git("add", "no-network.txt")

	tracePath := filepath.Join(t.TempDir(), "git-trace.log")
	traceEnv := withEnv(r.env, "GIT_TRACE="+filepath.ToSlash(tracePath))
	res := runCmdE2E(t, "git", r.dir, traceEnv, nil, "commit", "-m", "No network commit")
	if res.code != 0 {
		t.Fatalf("commit with unreachable remotes failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stderr, "ORG REDACTION RULES ARE NOT IN FORCE") || !strings.Contains(res.stderr, "cached org rules are missing") {
		t.Errorf("expected missing-cache org warning without fetch:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(res.stderr, "cached org policy is missing") {
		t.Errorf("expected missing-cache org policy warning without fetch:\n%s", res.stderr)
	}
	for _, forbiddenWarn := range []string{"download failed", "timed out", "git fetch"} {
		if strings.Contains(strings.ToLower(res.stderr), forbiddenWarn) {
			t.Errorf("commit stderr suggests an attempted org rules fetch (%q):\n%s", forbiddenWarn, res.stderr)
		}
	}
	if strings.Contains(res.stderr, sentinel) {
		t.Errorf("commit stderr leaked prompt text:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "prompt log withheld") || !strings.Contains(res.stderr, "pending spool retained") {
		t.Errorf("missing value-free withholding warning on commit:\n%s", res.stderr)
	}
	head := strings.TrimSpace(r.git("rev-parse", "HEAD"))
	noteBody, ok := r.note(head)
	if ok {
		t.Fatal("no promptpacket note must be attached when configured privacy layers are not in force")
	}
	if strings.Contains(noteBody, syntheticKey) || strings.Contains(res.stderr, syntheticKey) || strings.Contains(res.stderr, "CORPUSfakekey") {
		t.Errorf("no-network fixture leaked raw synthetic key:\nnote=%s\nstderr=%s", noteBody, res.stderr)
	}
	if strings.Contains(r.commitMessage(head), "PromptPacket-Hash:") {
		t.Fatal("trailer written despite missing configured privacy layers")
	}
	if _, err := os.Stat(r.pendingPath()); err != nil {
		t.Fatal("pending spool not retained:", err)
	}

	traceData, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatalf("GIT_TRACE file not written: %v", err)
	}
	trace := strings.ToLower(strings.ReplaceAll(string(traceData), "\r\n", "\n"))
	if strings.TrimSpace(trace) == "" {
		t.Fatal("GIT_TRACE file is empty; audit proof has no evidence")
	}
	if !strings.Contains(trace, "rev-parse") {
		t.Errorf("GIT_TRACE does not show commit-path hook git invocations:\n%s", trace)
	}
	for _, forbidden := range []string{
		"git fetch",
		"git push",
		"ls-remote",
		"remote-https",
		"remote-http",
		"upload-pack",
		"receive-pack",
		"fetch ",
		"fetch\t",
	} {
		if strings.Contains(trace, forbidden) {
			t.Errorf("GIT_TRACE shows a network/fetch invocation (%q) on the commit path:\n%s", forbidden, trace)
		}
	}
}
