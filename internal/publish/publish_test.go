package publish

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

func TestValidateRemoteName(t *testing.T) {
	for _, ok := range []string{"origin", "upstream", "company-remote_1"} {
		if err := ValidateRemoteName(ok); err != nil {
			t.Errorf("ValidateRemoteName(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "-origin", "origin ", "bad name", "a\tb", "a\nb"} {
		err := ValidateRemoteName(bad)
		if err == nil {
			t.Errorf("ValidateRemoteName(%q) = nil, want error", bad)
			continue
		}
		if strings.Contains(err.Error(), bad) && bad != "" {
			t.Errorf("ValidateRemoteName(%q) error echoes value: %q", bad, err.Error())
		}
	}
}

func TestPreviewCommitsBounded(t *testing.T) {
	commits := make([]string, 0, MaxPreviewCommits+5)
	for i := 0; i < MaxPreviewCommits+5; i++ {
		commits = append(commits, fmt.Sprintf("%040x", i+1))
	}
	listed, remainder := previewCommits(commits)
	if len(listed) != MaxPreviewCommits || remainder != 5 {
		t.Errorf("previewCommits(len=%d) = listed %d remainder %d, want %d/5", len(commits), len(listed), remainder, MaxPreviewCommits)
	}
	if listed[0] != commits[0] || listed[len(listed)-1] != commits[MaxPreviewCommits-1] {
		t.Errorf("previewCommits order/content mismatch")
	}
	short, rem := previewCommits(commits[:2])
	if len(short) != 2 || rem != 0 || short[0] != commits[0] || short[1] != commits[1] {
		t.Errorf("previewCommits short = %v %d", short, rem)
	}
}

func TestBuildPreviewsBoundedAndSorted(t *testing.T) {
	// In-memory container bodies need no repository and still exercise the
	// bounded list/sort/remainder metadata path.
	items := make([]previewItem, 0, MaxPreviewNotes+3)
	for i := 0; i < MaxPreviewNotes+3; i++ {
		items = append(items, previewItem{
			action:  "added",
			target:  fmt.Sprintf("%040x", MaxPreviewNotes+10-i),
			body:    []byte(`{"entries":[]}` + "\n"),
			hasBody: true,
		})
	}
	listed, total, remainder, err := buildPreviews(context.Background(), gitutil.Repo{}, items)
	if err != nil {
		t.Fatalf("buildPreviews: %v", err)
	}
	if total != MaxPreviewNotes+3 || len(listed) != MaxPreviewNotes || remainder != 3 {
		t.Fatalf("buildPreviews bounds = total %d listed %d remainder %d", total, len(listed), remainder)
	}
	for i := 1; i < len(listed); i++ {
		if listed[i-1].Commit >= listed[i].Commit {
			t.Errorf("buildPreviews not sorted ascending: %s >= %s", listed[i-1].Commit, listed[i].Commit)
		}
	}
	if listed[0].Action != "added" || listed[0].Bytes == 0 || listed[0].Entries != 0 || listed[0].ShortCommit != listed[0].Commit[:7] {
		t.Errorf("first preview = %+v", listed[0])
	}
}

func TestNotePathHelpers(t *testing.T) {
	valid := "1111111111111111111111111111111111111111"
	validPath := valid[:2] + "/" + valid[2:]
	if !isNotePath(validPath) {
		t.Errorf("isNotePath(%q) = false, want true", validPath)
	}
	if got := noteTarget(validPath); got != valid {
		t.Errorf("noteTarget(%q) = %q, want %q", validPath, got, valid)
	}
	for _, bad := range []string{".gitkeep", "ab/cd", valid + "/extra", "zzzz"} {
		if isNotePath(bad) {
			t.Errorf("isNotePath(%q) = true, want false", bad)
		}
	}
}

func TestNetworkedCommandsHonorCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	repo := gitutil.Repo{Root: t.TempDir()}
	if _, _, err := readRemoteNotesRef(ctx, repo, "origin"); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("readRemoteNotesRef with canceled context = %v, want value-free canceled error", err)
	}
	if err := PushNotesRef(ctx, repo, "origin"); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("PushNotesRef with canceled context = %v, want value-free canceled error", err)
	}
}
