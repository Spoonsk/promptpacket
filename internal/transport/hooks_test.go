package transport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
)

func writeReflogAction(t *testing.T, gitDir, action string) {
	t.Helper()
	logPath := filepath.Join(gitDir, "logs", "HEAD")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	oid := strings.Repeat("a", 40)
	line := oid + " " + oid + " Test <test@example.invalid> 1700000000 +0000\t" + action + "\n"
	if err := os.WriteFile(logPath, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAutomatedNoteCopyKindClassifiesAutomaticActionsAndManualCommits(t *testing.T) {
	cases := []struct {
		action string
		want   string
	}{
		{"cherry-pick: side subject", "cherry-pick"},
		{`revert: Revert "target subject"`, "revert"},
		{"rebase (pick): topic one", "rebase"},
		{"rebase (continue): topic one", "rebase"},
		{"rebase: topic one", "rebase"},
		{"commit: resolved manually", ""},
		{"commit (cherry-pick): resolved", ""},
		{"commit (rebase): resolved", ""},
		{"commit (merge): Merge branch 'side'", ""},
		{"merge branch 'side'", ""},
	}
	for _, tc := range cases {
		gitDir := filepath.Join(t.TempDir(), ".git")
		writeReflogAction(t, gitDir, tc.action)
		got := automatedNoteCopyKind(gitutil.Repo{GitDir: gitDir})
		if got != tc.want {
			t.Errorf("automatedNoteCopyKind(action %q) = %q, want %q", tc.action, got, tc.want)
		}
	}
}

func TestAutomatedNoteCopyKindFallbackPrefersRebaseStateOverCherryPickHead(t *testing.T) {
	gitDir := filepath.Join(t.TempDir(), ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "CHERRY_PICK_HEAD"), []byte("deadbeef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := automatedNoteCopyKind(gitutil.Repo{GitDir: gitDir}); got != "rebase" {
		t.Errorf("fallback sequence kind with rebase-merge + CHERRY_PICK_HEAD = %q, want rebase", got)
	}
}

func TestSequenceWarningsAreConditionalAndAccurate(t *testing.T) {
	pending := sequencePendingWarning("rebase", 2)
	for _, want := range []string{"2 pending prompt entries were not attached to this automatic rebase commit", "spool remains pending for the next ordinary commit"} {
		if !strings.Contains(pending, want) {
			t.Errorf("sequence pending warning missing %q: %s", want, pending)
		}
	}
	if strings.Contains(pending, "cherry-pick") {
		t.Errorf("rebase pending warning mislabeled cherry-pick: %s", pending)
	}

	cases := []struct {
		name       string
		kind       string
		hasTrailer bool
		hasNote    bool
		want       []string
		forbid     []string
	}{
		{
			name:       "trailer-and-note-present",
			kind:       "cherry-pick",
			hasTrailer: true,
			hasNote:    true,
			want:       []string{"this cherry-pick commit carries a promptreceipts trailer and note copied", "no new note or pending entries"},
			forbid:     []string{"notes are not copied", "no prompt log is attached to this commit"},
		},
		{
			name:       "trailer-present-note-not-yet-at-hook",
			kind:       "cherry-pick",
			hasTrailer: true,
			hasNote:    false,
			want:       []string{"carries a promptreceipts trailer copied from its source commit message", "may appear after this hook", "no new note or pending entries"},
			forbid:     []string{"notes are not copied", "no prompt log is attached to this commit"},
		},
		{
			name:       "note-present-without-trailer",
			kind:       "revert",
			hasTrailer: false,
			hasNote:    true,
			want:       []string{"carries a promptreceipts note copied", "without a matching promptreceipts trailer"},
			forbid:     []string{"notes are not copied"},
		},
		{
			name:       "neither-present",
			kind:       "rebase",
			hasTrailer: false,
			hasNote:    false,
			want:       nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sequenceCopiedStateWarning(tc.kind, tc.hasTrailer, tc.hasNote)
			if tc.want == nil {
				if got != "" {
					t.Errorf("warning = %q, want empty", got)
				}
				return
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("warning missing %q: %s", want, got)
				}
			}
			for _, forbid := range tc.forbid {
				if strings.Contains(got, forbid) {
					t.Errorf("warning contains absolute claim %q: %s", forbid, got)
				}
			}
		})
	}
}
