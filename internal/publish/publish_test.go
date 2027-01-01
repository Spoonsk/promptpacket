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

func TestPreviewNotesBoundedAndSorted(t *testing.T) {
	// Deleted candidates need no git blob read, so the bounded list/sort/
	// remainder behaviour is testable without a repository.
	candidates := make([]noteCandidate, 0, MaxPreviewNotes+3)
	for i := 0; i < MaxPreviewNotes+3; i++ {
		candidates = append(candidates, noteCandidate{
			action: "deleted",
			target: fmt.Sprintf("%040x", MaxPreviewNotes+10-i),
		})
	}
	listed, total, remainder, err := previewNotes(context.Background(), gitutil.Repo{}, candidates)
	if err != nil {
		t.Fatalf("previewNotes: %v", err)
	}
	if total != MaxPreviewNotes+3 || len(listed) != MaxPreviewNotes || remainder != 3 {
		t.Fatalf("previewNotes bounds = total %d listed %d remainder %d", total, len(listed), remainder)
	}
	for i := 1; i < len(listed); i++ {
		if listed[i-1].Commit >= listed[i].Commit {
			t.Errorf("previewNotes not sorted ascending: %s >= %s", listed[i-1].Commit, listed[i].Commit)
		}
	}
	if listed[0].Action != "deleted" || listed[0].Bytes != 0 || listed[0].Entries != 0 || listed[0].ShortCommit != listed[0].Commit[:7] {
		t.Errorf("deleted preview = %+v", listed[0])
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

func TestTreeParsersIgnoreNonNotePaths(t *testing.T) {
	const a = "1111111111111111111111111111111111111111"
	const b = "2222222222222222222222222222222222222222"
	const blob = "3333333333333333333333333333333333333333"
	ls := fmt.Sprintf("100644 blob %s\t%s/%s\n100644 blob %s\t.gitkeep\n", blob, a[:2], a[2:], blob)
	got := fromLS(ls)
	if len(got) != 1 || got[0].action != "added" || got[0].target != a || got[0].blob != blob {
		t.Errorf("fromLS = %+v", got)
	}
	diff := fmt.Sprintf(":100644 100644 %s %s A\t%s/%s\n:100644 000000 %s 0000000000000000000000000000000000000000 D\t%s/%s\n",
		strings.Repeat("0", 40), blob, a[:2], a[2:], blob, b[:2], b[2:])
	diffGot := fromDiffTree(diff)
	if len(diffGot) != 2 {
		t.Fatalf("fromDiffTree = %+v", diffGot)
	}
	if diffGot[0].action != "added" || diffGot[0].target != a || diffGot[0].blob != blob {
		t.Errorf("fromDiffTree added = %+v", diffGot[0])
	}
	// fromDiffTree keeps tree order; previewNotes sorts by target SHA.
	if diffGot[1].action != "deleted" || diffGot[1].target != b || diffGot[1].blob != "" {
		t.Errorf("fromDiffTree deleted = %+v", diffGot[1])
	}
}
