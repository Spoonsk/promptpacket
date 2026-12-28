package capture

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPathNormalizationResolvesExistingAncestorForMissingDescendants(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "already", "exists")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Missing file under an existing directory: must stay within the canonical
	// repository root and produce a clean repo-relative changed path.
	missingFile := filepath.Join(sub, "missing.go")
	if !isWithin(root, missingFile) {
		t.Errorf("missing file under existing directory is not within repo root: root=%q file=%q canonical=%q", root, missingFile, normalizeAbs(missingFile))
	}
	wantCanonical := filepath.Join(normalizeAbs(root), "already", "exists", "missing.go")
	if !pathsEqual(missingFile, wantCanonical) {
		t.Errorf("missing file path %q not canonical-equal to %q", normalizeAbs(missingFile), wantCanonical)
	}
	rel, ok := repoRelative(root, "", missingFile)
	if !ok || rel != "already/exists/missing.go" {
		t.Errorf("repoRelative(root, missing file) = %q, %v; want already/exists/missing.go", rel, ok)
	}

	// Deeply missing descendant under an existing root: ancestor canonicalization
	// must still match the canonical repo root (this is the Windows CI short-path
	// failure form: existing root canonicalizes, missing descendants do not).
	deepMissing := filepath.Join(root, "not-yet-created", "nested", "file.go")
	if !isWithin(root, deepMissing) {
		t.Errorf("deep missing descendant not within canonical root")
	}
	rel, ok = repoRelative(root, "", deepMissing)
	if !ok || rel != "not-yet-created/nested/file.go" {
		t.Errorf("repoRelative(root, deep missing) = %q, %v", rel, ok)
	}
	// A missing sibling outside the root stays outside: canonicalizing ancestors
	// must not weaken the outside-repo safety rule.
	outside := filepath.Join(filepath.Dir(root), "sibling-outside", "other.go")
	if isWithin(root, outside) {
		t.Errorf("outside path %q classified within %q", outside, root)
	}
	if rel, ok := repoRelative(root, "", outside); ok || rel != "" {
		t.Errorf("repoRelative(root, outside) = %q, %v; want rejected", rel, ok)
	}
}

func TestResolveToolPathNormalizationForMissingEvidence(t *testing.T) {
	root := t.TempDir()
	// Workspace-relative tool/evidence path with a missing leaf resolves to an
	// absolute canonical path inside the workspace root.
	rel := filepath.Join("src", "not-created-yet.go")
	abs := resolveToolPath(root, rel)
	if !isWithin(root, abs) {
		t.Errorf("resolved tool path %q not within workspace %q", abs, root)
	}
	if want := filepath.Join(normalizeAbs(root), rel); pathKey(abs) != pathKey(want) {
		t.Errorf("resolved tool path = %q, want %q", abs, want)
	}
	// Forward-slash tool paths (OpenCode/Copilot evidence shapes) resolve
	// identically to native separators.
	absSlash := resolveToolPath(root, "src/not-created-yet.go")
	if !isWithin(root, absSlash) || pathKey(absSlash) != pathKey(abs) {
		t.Errorf("forward-slash tool path %q != %q", absSlash, abs)
	}
}
