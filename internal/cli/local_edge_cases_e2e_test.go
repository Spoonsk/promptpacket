package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/transport"
)

// TestE2EUnicodeCRLFLongBranchLocalEdgeCases exercises local-only real-world
// fixture shapes: a non-ASCII file path, CRLF content, a Unicode prompt and a
// long branch name attributed through the repository reflog.
func TestE2EUnicodeCRLFLongBranchLocalEdgeCases(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	r.initWired()

	r.commit("Base commit", map[string]string{"base.txt": "base\n"})
	longBranch := "feature/unicode-crlf/" + strings.Repeat("segment-", 6) + "end"
	r.git("checkout", "-q", "-b", longBranch)
	times := rewriteReflog(t, reflogPathOf(r), recentReflogBase(), 100, 0)
	if len(times) < 2 {
		t.Fatalf("expected base commit and branch checkout reflog events, got %d (%v)", len(times), times)
	}

	const unicodePrompt = "Synthetic Unicode prompt café Δ 日本語 — keep exact bytes"
	entry := branchEntry("unicode-crlf-entry", "opencode", "ses_unicode_crlf", 1,
		unicodePrompt, entryTimestampAt(times[len(times)-1]+50, 0))
	r.writePending(entry)

	const unicodePath = "docs/café-Δ.txt"
	sha, res := r.commitRes("Unicode CRLF commit", map[string]string{unicodePath: "line1\r\nline2\r\n"})
	if res.code != 0 {
		t.Fatalf("commit with Unicode path and CRLF content failed (code %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if r.pendingExists() {
		t.Errorf("pending spool remained after Unicode/CRLF commit")
	}

	noteBody, ok := r.note(sha)
	if !ok {
		t.Fatalf("no note attached to Unicode/CRLF commit %s", sha)
	}
	trailers := transport.ParseTrailers(r.commitMessage(sha))
	if got := trailers[transport.TrailerLog]; len(got) != 1 || got[0] != logschema.SchemaVersion {
		t.Errorf("Log trailer = %v, want current schema %s", got, logschema.SchemaVersion)
	}
	if got := trailers[transport.TrailerHash]; len(got) != 1 || got[0] != logschema.HashNoteBody([]byte(noteBody)) {
		t.Errorf("trailer hash = %v, want note hash %s", got, logschema.HashNoteBody([]byte(noteBody)))
	}

	noteEntries := parseNoteEntries(t, r, sha)
	if len(noteEntries) != 1 {
		t.Fatalf("note entries = %d, want 1", len(noteEntries))
	}
	if noteEntries[0].Prompt != unicodePrompt {
		t.Errorf("note prompt = %q, want exact Unicode %q", noteEntries[0].Prompt, unicodePrompt)
	}
	if noteEntries[0].Branch != longBranch || noteEntries[0].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("branch attribution = %q/%q, want %s/%s", noteEntries[0].Branch, noteEntries[0].BranchBasis, longBranch, logschema.BranchBasisReflog)
	}

	tree := r.git("-c", "core.quotepath=false", "ls-tree", "-r", "--name-only", sha)
	if !strings.Contains(strings.ReplaceAll(tree, "\r\n", "\n"), unicodePath) {
		t.Errorf("committed tree missing Unicode path %q:\n%s", unicodePath, tree)
	}

	extRes := r.cli("extract", sha)
	if extRes.code != 0 {
		t.Fatalf("extract on Unicode/CRLF commit failed (code %d): %s", extRes.code, extRes.stderr)
	}
	var got struct {
		State   string            `json:"state"`
		Entries []logschema.Entry `json:"entries"`
	}
	if err := json.Unmarshal([]byte(extRes.stdout), &got); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, extRes.stdout)
	}
	if got.State != "present" || len(got.Entries) != 1 {
		t.Fatalf("extract state/entries = %q/%d, want present/1", got.State, len(got.Entries))
	}
	if got.Entries[0].Prompt != unicodePrompt || got.Entries[0].Branch != longBranch {
		t.Errorf("extracted entry = %+v, want exact Unicode prompt and branch %s", got.Entries[0], longBranch)
	}
	if strings.Contains(extRes.stderr, "warning:") {
		t.Errorf("unexpected warning during Unicode/CRLF extract:\n%s", extRes.stderr)
	}
}
