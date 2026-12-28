package capture

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func windowsShortPath(t *testing.T, path string) string {
	t.Helper()
	longPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatalf("UTF16PtrFromString: %v", err)
	}
	buf := make([]uint16, 32768)
	n, err := syscall.GetShortPathName(longPtr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) >= len(buf) {
		t.Skipf("8.3 short path unavailable for %q (err=%v n=%d)", path, err, n)
	}
	return syscall.UTF16ToString(buf[:n])
}

func TestWindowsShortPathCaseAndSeparatorNormalization(t *testing.T) {
	root := t.TempDir()
	shortRoot := windowsShortPath(t, root)
	if pathKey(shortRoot) == pathKey(root) {
		t.Skip("temp path has no 8.3 short form on this runner")
	}
	sub := filepath.Join(root, "src", "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	// Existing short-path root and a missing file under it must canonicalize to
	// the same path as the long-form root.
	if !pathsEqual(shortRoot, root) {
		t.Errorf("short root %q != long root %q", shortRoot, root)
	}
	shortMissing := filepath.Join(shortRoot, "src", "nested", "missing.go")
	if !isWithin(root, shortMissing) {
		t.Errorf("short-path missing file %q not within long root %q (canonical file %q)", shortMissing, root, normalizeAbs(shortMissing))
	}
	rel, ok := repoRelative(root, "", shortMissing)
	if !ok || rel != "src/nested/missing.go" {
		t.Errorf("repoRelative(root, short missing) = %q, %v", rel, ok)
	}

	// Lower-case drive letter and forward slashes (workspace.json/tool evidence
	// shapes) canonicalize identically.
	lowerDrive := strings.ToLower(root[:1]) + root[1:]
	forwardSlash := strings.ReplaceAll(filepath.Join(lowerDrive, "src", "nested", "missing.go"), `\`, "/")
	if !pathsEqual(lowerDrive, root) || !isWithin(root, forwardSlash) {
		t.Errorf("drive-case/forward-slash path %q not recognized within %q", forwardSlash, root)
	}
	if rel, ok := repoRelative(root, "", forwardSlash); !ok || rel != "src/nested/missing.go" {
		t.Errorf("repoRelative(root, forward-slash short path) = %q, %v", rel, ok)
	}

	// OpenCode stores forward-slash paths; a lower-case drive short path must
	// normalize to the same canonical root.
	canonicalRoot := normalizeAbs(root)
	ocDir := strings.ToLower(filepath.ToSlash(shortRoot))
	if got := normalizeOpenCodeDir(ocDir); pathKey(got) != pathKey(canonicalRoot) {
		t.Errorf("normalizeOpenCodeDir(%q) = %q, want %q", ocDir, got, canonicalRoot)
	}

	// Outside-repo safety: a short-path sibling must remain outside the root.
	outside := filepath.Join(shortRoot, "..", "sibling-not-this-repo", "other.go")
	if isWithin(root, outside) {
		t.Errorf("short-path outside sibling %q classified within %q", outside, root)
	}
	if rel, ok := repoRelative(root, "", outside); ok || rel != "" {
		t.Errorf("repoRelative(root, short outside sibling) = %q, %v; want rejected", rel, ok)
	}

	// Provider targeting and repo-relative filesChanged use missing evidence
	// under the short-path root exactly as they do under the long-path root.
	session := CapturedSession{Source: SourceCopilot, ConversationID: "short-conv", Direct: false}
	rec := PromptRecord{PathHints: []string{shortMissing}, FilesChanged: []string{shortMissing}}
	include, changed, reason := targetPromptForRepo(rec, session, root)
	if !include || len(changed) != 1 || changed[0] != "src/nested/missing.go" {
		t.Errorf("short-path targeting include=%v changed=%v reason=%q", include, changed, reason)
	}
	if got := repoRelativePaths(shortRoot, []string{shortMissing}); len(got) != 1 || got[0] != "src/nested/missing.go" {
		t.Errorf("short-path repoRelativePaths = %v", got)
	}
	// Session classification with short directory and long canonical root (and
	// direct provider options) matches without losing the missing leaf.
	if dir, relevant, direct := openCodeSessionDirectory(shortRoot, root, canonicalRoot); !relevant || !direct || pathKey(dir) != pathKey(canonicalRoot) {
		t.Errorf("openCodeSessionDirectory(shortRoot,longRoot) = %q relevant=%v direct=%v", dir, relevant, direct)
	}
}

func TestWindowsNonLocalPathsRejected(t *testing.T) {
	nonLocal := []string{
		`\\server\share\repo`,
		`//server/share/repo`,
		`\\?\C:\repo`,
		`\\.\pipe\name`,
		`\\?\UNC\server\share\repo`,
		`//?/C:/repo`,
	}
	for _, p := range nonLocal {
		if !isNonLocalWindowsPath(p) {
			t.Errorf("isNonLocalWindowsPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{`C:\repo`, `/tmp/repo`, `relative/path`, `C:/repo`} {
		if isNonLocalWindowsPath(p) {
			t.Errorf("isNonLocalWindowsPath(%q) = true, want false", p)
		}
	}
	root := t.TempDir()
	if got := resolveToolPath(root, `\\server\share\repo\src\a.go`); got != "" {
		t.Errorf("resolveToolPath accepted UNC path: %q", got)
	}
	if got := resolveToolPath(root, `//server/share/repo/src/a.go`); got != "" {
		t.Errorf("resolveToolPath accepted forward-slash UNC path: %q", got)
	}
	if got := resolveToolPath(root, `\\?\C:\repo\src\a.go`); got != "" {
		t.Errorf("resolveToolPath accepted device namespace path: %q", got)
	}
	if got := normalizeOpenCodeDir(`\\server\share\repo`); got != "" {
		t.Errorf("normalizeOpenCodeDir accepted UNC path: %q", got)
	}
	if _, relevant, _ := openCodeSessionDirectory(`\\server\share\repo`, root, root); relevant {
		t.Errorf("openCodeSessionDirectory accepted UNC session directory")
	}
	if isReadableDir(`\\server\share\repo`) {
		t.Errorf("isReadableDir accepted UNC path")
	}
	if _, _, err := ResolveOpenCodeDBPath(`\\server\share\opencode.db`); err == nil {
		t.Errorf("ResolveOpenCodeDBPath accepted UNC database path")
	}
	if _, err := LoadCopilotSessionFile(`\\server\share\session.jsonl`); err == nil {
		t.Errorf("LoadCopilotSessionFile accepted UNC session file path")
	}
	// Local paths remain fully usable.
	local := filepath.Join(root, "src", "missing.go")
	if got := resolveToolPath(root, local); got == "" || !isWithin(root, got) {
		t.Errorf("resolveToolPath rejected local path %q (got %q)", local, got)
	}
}
