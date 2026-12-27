package gitutil

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestMain lets the test binary act as a fake stuck `git` executable when it is
// re-executed with PROMPTRECEIPTS_GITUTIL_TEST_HELPER=stuck (cross-platform,
// no shell wrapper needed). It writes a marker proving it started, then sleeps
// long enough that only a real exec.CommandContext cancellation can make the
// caller return promptly.
func TestMain(m *testing.M) {
	if os.Getenv("PROMPTRECEIPTS_GITUTIL_TEST_HELPER") == "stuck" {
		marker := os.Getenv("PROMPTRECEIPTS_GITUTIL_TEST_MARKER")
		if marker != "" {
			_ = os.WriteFile(marker, []byte("started\n"), 0o644)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func copyTestExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open test executable: %v", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatalf("create fake git executable: %v", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		t.Fatalf("copy fake git executable: %v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close fake git executable: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dst, 0o755); err != nil {
			t.Fatalf("chmod fake git executable: %v", err)
		}
	}
}

// TestRunContextKillsStuckGitChild directly proves the cancellation mechanics
// used by the commit-path timeout: exec.CommandContext kills a real stuck child
// process (here the test binary copied as a fake `git` that sleeps for 60s),
// WaitDelay/runGitContext returns promptly after cancel, and the goroutine
// unblocks. No shell wrapper or platform-specific script is involved.
func TestRunContextKillsStuckGitChild(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	binDir := t.TempDir()
	gitName := "git"
	if runtime.GOOS == "windows" {
		gitName = "git.exe"
	}
	copyTestExecutable(t, self, filepath.Join(binDir, gitName))

	markerDir := t.TempDir()
	marker := filepath.Join(markerDir, "helper-started")
	oldPath := os.Getenv("PATH")
	t.Setenv("PROMPTRECEIPTS_GITUTIL_TEST_HELPER", "stuck")
	t.Setenv("PROMPTRECEIPTS_GITUTIL_TEST_MARKER", marker)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+oldPath)

	repo := Repo{Root: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, _, runErr := repo.RunContext(ctx)
		errCh <- runErr
	}()

	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, statErr := os.Stat(marker); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("fake stuck git helper did not start (marker not written)")
		}
		time.Sleep(10 * time.Millisecond)
	}
	start := time.Now()
	cancel()
	select {
	case runErr := <-errCh:
		elapsed := time.Since(start)
		if runErr == nil {
			t.Fatal("RunContext returned nil error for a cancelled stuck git child")
		}
		if ctx.Err() != context.Canceled {
			t.Fatalf("context error = %v, want context.Canceled", ctx.Err())
		}
		if elapsed > 5*time.Second {
			t.Fatalf("RunContext took %s after cancel; stuck child was not killed promptly", elapsed)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("RunContext did not return after cancel; stuck child was not killed")
	}
}
