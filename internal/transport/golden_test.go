package transport

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

func goldenRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

func goldenPath(t *testing.T, rel string) string {
	t.Helper()
	return filepath.Join(goldenRepoRoot(t), filepath.FromSlash(rel))
}

func goldenRead(t *testing.T, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(goldenPath(t, rel))
	if err != nil {
		t.Fatalf("read golden file %s: %v", rel, err)
	}
	return data
}

func goldenCompare(t *testing.T, rel string, got []byte) {
	t.Helper()
	path := goldenPath(t, rel)
	if os.Getenv("PROMPTRECEIPTS_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("update golden %s: %v", rel, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden file %s: %v", rel, err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("golden output mismatch for %s:\n--- got ---\n%s\n--- want ---\n%s", rel, got, want)
	}
}

func goldenGitEnv(t *testing.T) []string {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(t.TempDir(), "userconfig")
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GIT_") || strings.HasPrefix(upper, "PROMPTRECEIPTS_") || upper == "APPDATA" || upper == "XDG_CONFIG_HOME" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+global,
		"GIT_TERMINAL_PROMPT=0",
		"AppData="+configDir,
		"XDG_CONFIG_HOME="+configDir,
	)
	return env
}

func goldenRunGit(t *testing.T, dir string, env []string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, errBuf.String())
	}
	return out.Bytes()
}

// TestGoldenCaptureFixtureToNote exercises layer 1 of the integration testing
// strategy (docs/integration-testing.md): synthetic schema-shaped capture
// fixture entries (fake passwords/connection strings, synthetic markers) run
// through schema validation, defensive redaction, canonical note-container
// encoding and real git-notes attachment, compared byte-for-byte against
// checked-in golden files. Capture mapping itself arrives with capture work;
// this fixture starts at the schema-shaped capture output seam.
func TestGoldenCaptureFixtureToNote(t *testing.T) {
	fixture := goldenRead(t, "internal/transport/testdata/golden/capture-fixture.json")
	entries, err := logschema.ParseStream(fixture)
	if err != nil {
		t.Fatalf("parse synthetic capture fixture: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("fixture entries = %d, want 2", len(entries))
	}
	rawFakeValues := []string{
		"postgres://golden_user:CORPUSfakePass@db.golden.internal:5432/app",
		"CORPUS-golden-tail-9981",
		"sk-CORPUSfakekey000000000000000000000000",
		"CORPUS golden pass 42",
		"db.golden.internal",
		"AKIAFAKEGOLDEN123456",
	}
	fixtureText := string(fixture)
	for _, value := range rawFakeValues {
		if !strings.Contains(fixtureText, value) {
			t.Errorf("synthetic capture fixture is missing raw fake value %q (fixture must exercise redaction)", value)
		}
	}
	for i, entry := range entries {
		lower := strings.ToLower(entry.Prompt)
		if !strings.Contains(lower, "synthetic") || !strings.Contains(lower, "fake") {
			t.Errorf("fixture entry %d prompt lacks synthetic/fake marker words", i+1)
		}
	}

	normalized, summary, err := NormalizeEntries(entries)
	if err != nil {
		t.Fatalf("NormalizeEntries(fixture): %v", err)
	}
	if len(normalized) != 2 {
		t.Fatalf("normalized entries = %d, want 2", len(normalized))
	}
	container, err := logschema.EncodeContainer(normalized)
	if err != nil {
		t.Fatalf("EncodeContainer: %v", err)
	}
	if len(summary) == 0 {
		t.Fatal("redaction summary is empty; fixture should exercise redaction")
	}
	summaryBytes := []byte(summary + "\n")
	trailers := BuildTrailerLines(normalized, container)
	trailersBytes := []byte(strings.Join(trailers, "\n") + "\n")

	goldenCompare(t, "internal/transport/testdata/golden/note-container.golden.json", container)
	goldenCompare(t, "internal/transport/testdata/golden/trailers.golden.txt", trailersBytes)
	goldenCompare(t, "internal/transport/testdata/golden/redaction-summary.golden.txt", summaryBytes)

	for _, value := range rawFakeValues {
		if strings.Contains(string(container), value) {
			t.Errorf("golden note container contains raw synthetic fake value %q", value)
		}
		if strings.Contains(summary, value) {
			t.Errorf("redaction summary contains raw synthetic fake value %q", value)
		}
	}
	if !strings.Contains(string(container), "[REDACTED:") {
		t.Errorf("golden note container contains no redaction placeholders")
	}

	// Idempotence: running the defensive pass again changes nothing and
	// reports no further redactions.
	again, againSummary, err := NormalizeEntries(normalized)
	if err != nil {
		t.Fatalf("second NormalizeEntries: %v", err)
	}
	againContainer, err := logschema.EncodeContainer(again)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(againContainer, container) || againSummary != "" {
		t.Errorf("golden normalization is not idempotent: summary %q", againSummary)
	}

	// Attachment: write the exact container bytes as a git note and read the
	// note back byte-for-byte.
	env := goldenGitEnv(t)
	repo := t.TempDir()
	goldenRunGit(t, repo, env, "init", "-q", "-b", "main")
	goldenRunGit(t, repo, env, "config", "user.name", "Golden Test")
	goldenRunGit(t, repo, env, "config", "user.email", "golden@example.invalid")
	goldenRunGit(t, repo, env, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("golden fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	goldenRunGit(t, repo, env, "add", "file.txt")
	goldenRunGit(t, repo, env, "commit", "-q", "-m", "Golden fixture commit")
	commit := strings.TrimSpace(string(goldenRunGit(t, repo, env, "rev-parse", "HEAD")))
	noteFile := filepath.Join(repo, "golden-note.json")
	if err := os.WriteFile(noteFile, container, 0o644); err != nil {
		t.Fatal(err)
	}
	goldenRunGit(t, repo, env, "notes", "--ref", logschema.NoteRef, "add", "-F", noteFile, commit)
	attached := goldenRunGit(t, repo, env, "notes", "--ref", logschema.NoteRef, "show", commit)
	if !bytes.Equal(attached, container) {
		t.Errorf("attached note bytes differ from canonical container golden output:\n--- attached ---\n%q\n--- container ---\n%q", attached, container)
	}
	parsed, err := logschema.ParseStream(attached)
	if err != nil {
		t.Fatalf("parse attached note: %v", err)
	}
	if len(parsed) != len(normalized) {
		t.Errorf("parsed attached note entries = %d, want %d", len(parsed), len(normalized))
	}
	for _, entry := range parsed {
		if err := logschema.ValidateEntry(entry); err != nil {
			t.Errorf("attached note entry failed schema validation: %v", err)
		}
	}

	// The golden container is also the source of the trailer hash anchor.
	if !strings.Contains(string(trailersBytes), logschema.HashNoteBody(container)) {
		t.Errorf("trailers golden output lacks the note-body hash anchor")
	}

	// Unknown but compatible optional fields in the fixture are preserved.
	if !bytes.Contains(container, []byte(`"outcomes":{"tests":"passed"}`)) {
		t.Errorf("optional outcomes field was not preserved in golden container")
	}
	// v0.2 branch attribution fields (known and explicit unknown) are encoded
	// without null values.
	if !bytes.Contains(container, []byte(`"branch":"feature/golden-synthetic","branchBasis":"reflog"`)) {
		t.Errorf("known branch attribution missing from golden container")
	}
	if !bytes.Contains(container, []byte(`"branchBasis":"unknown"`)) {
		t.Errorf("explicit unknown branch attribution missing from golden container")
	}
	if bytes.Contains(container, []byte(`"branch":null`)) || bytes.Contains(container, []byte(`"branchBasis":null`)) {
		t.Errorf("golden container emitted null branch fields")
	}
}

// TestLegacyV01LogFixtureParsesWithoutBranchFields keeps backward
// compatibility with old promptreceipts-log/0.1 logs: they parse and validate
// unchanged, carry no branch fields and gain no warning.
func TestLegacyV01LogFixtureParsesWithoutBranchFields(t *testing.T) {
	fixture := goldenRead(t, "internal/transport/testdata/golden/legacy-0.1-log.json")
	entries, err := logschema.ParseStream(fixture)
	if err != nil {
		t.Fatalf("parse legacy 0.1 fixture: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("legacy fixture entries = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.SchemaVersion != logschema.LegacySchemaVersion {
		t.Errorf("legacy fixture schemaVersion = %q, want %q", e.SchemaVersion, logschema.LegacySchemaVersion)
	}
	if err := logschema.ValidateEntry(e); err != nil {
		t.Errorf("legacy 0.1 entry rejected by validation: %v", err)
	}
	if e.Branch != "" || e.BranchBasis != "" {
		t.Errorf("legacy 0.1 entry unexpectedly has branch fields: %q/%q", e.Branch, e.BranchBasis)
	}
	if _, ok := e.Extra["branch"]; ok {
		t.Errorf("legacy entry stored branch in unknown-field carry-over")
	}
	out, err := logschema.EncodeContainer(entries)
	if err != nil {
		t.Fatalf("encode legacy fixture: %v", err)
	}
	for _, forbidden := range []string{`"branch"`, `"branchBasis"`, `null`} {
		if strings.Contains(string(out), forbidden) {
			t.Errorf("legacy 0.1 encoding contains %s: %s", forbidden, out)
		}
	}
}
