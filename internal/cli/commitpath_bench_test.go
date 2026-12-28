package cli

import (
	"sort"
	"strings"
	"testing"
	"time"
)

func logCommitPathFixture(tb testing.TB, f *commitPathFixture) {
	tb.Helper()
	tb.Logf("fixture %s: repo_history_commits=%d workspace_session_units=%d workspace_session_entries=%d warmup_captured_entries=%d pending_raw_entries=%d pending_stored_entries=%d guards=%s rules=%s",
		f.name, f.historyCommits, f.sessionFiles, f.sessionEntries, len(f.expectedCaptureIDs), f.pendingRaw, f.storedExpected,
		map[bool]string{true: "exclusion+stale+orchestrator+future-skew+reflog attribution", false: "exclusion config read+reflog attribution"}[f.large],
		map[bool]string{true: "committed repo rules + cached org rules", false: "built-ins only"}[f.large])
}

// BenchmarkCommitPath measures the real commit path (commit-msg + post-commit
// through the built binary and installed hook shims) on a typical small commit
// and on a large synthetic long-lived workspace/history fixture with all #25/#26
// guards and rule layers active. Reported ns/op is the mean wall-clock latency
// per `git commit` (pending spool staging is excluded via StopTimer/StartTimer).
// CI runs this as a reporting step; no tight wall-clock failure is asserted here
// because runner speed varies, especially on Windows.
func BenchmarkCommitPath(b *testing.B) {
	b.Run("small", func(b *testing.B) {
		benchCommitPath(b, false)
	})
	b.Run("large_history_guards", func(b *testing.B) {
		benchCommitPath(b, true)
	})
}

func benchCommitPath(b *testing.B, large bool) {
	b.Helper()
	env := newE2EEnv(b)
	f := newCommitPathFixture(b, env, large)
	logCommitPathFixture(b, f)
	f.stagePending()
	f.verifyWarmup(f.commitOnce(b))
	b.ResetTimer()
	// ReportMetric after ResetTimer (ResetTimer clears metrics reported before
	// it).
	b.ReportMetric(float64(f.sessionFiles), "session_files")
	b.ReportMetric(float64(f.sessionEntries), "history_entries")
	b.ReportMetric(float64(f.pendingRaw), "pending_entries")
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		f.stagePending()
		b.StartTimer()
		res := f.commitOnce(b)
		if res.code != 0 {
			b.Fatalf("commit %d failed (code %d):\nstdout: %s\nstderr: %s", i+1, res.code, res.stdout, res.stderr)
		}
	}
	b.StopTimer()
}

// TestCommitPathLatencyReport runs the same real commit path a few times per
// fixture, verifies every commit attached its note without hitting the hook
// timeout, and logs median/mean/min/max latency. Like the benchmark it is a
// reporting test: the only wall-clock guard is a generous pathological bound
// far above the 500ms budget (and far above slower Windows CI runners), never a
// tight CI performance assertion. Regressions are visible in the reported
// numbers/benchmark output.
func TestCommitPathLatencyReport(t *testing.T) {
	const samples = 5
	const pathologicalBound = 60 * time.Second
	cases := []struct {
		name  string
		large bool
	}{
		{"small", false},
		{"large_history_guards", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newE2EEnv(t)
			f := newCommitPathFixture(t, env, tc.large)
			logCommitPathFixture(t, f)
			f.stagePending()
			f.verifyWarmup(f.commitOnce(t))
			durations := make([]time.Duration, 0, samples)
			for i := 0; i < samples; i++ {
				f.stagePending()
				start := time.Now()
				res := f.commitOnce(t)
				elapsed := time.Since(start)
				if res.code != 0 {
					t.Fatalf("commit %d failed (code %d):\nstdout: %s\nstderr: %s", i+1, res.code, res.stdout, res.stderr)
				}
				if strings.Contains(res.stderr, "internal commit-path timeout") {
					t.Fatalf("commit %d hit the internal hook timeout (missing note allowed, but fixture should stay within budget):\n%s", i+1, res.stderr)
				}
				if strings.Contains(res.stderr, "trailer is missing or does not match") {
					t.Fatalf("commit %d trailer/note mismatch:\n%s", i+1, res.stderr)
				}
				durations = append(durations, elapsed)
				// Verify each commit attached the expected note (outside timing).
				noteBody, ok := f.repo.note(strings.TrimSpace(f.repo.git("rev-parse", "HEAD")))
				if !ok {
					t.Fatalf("commit %d did not attach a promptreceipts note", i+1)
				}
				entries := strings.Count(noteBody, `"entryId"`)
				if entries != f.storedExpected {
					t.Fatalf("commit %d note entry count = %d, want %d", i+1, entries, f.storedExpected)
				}
			}
			sorted := append([]time.Duration(nil), durations...)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
			var total time.Duration
			for _, d := range durations {
				total += d
			}
			mean := total / time.Duration(len(durations))
			median := sorted[len(sorted)/2]
			t.Logf("commit-path latency (%s): samples=%d median=%s mean=%s min=%s max=%s", tc.name, samples, median, mean, sorted[0], sorted[len(sorted)-1])
			if median > pathologicalBound {
				t.Fatalf("commit-path median latency %s exceeds the generous pathological bound %s (reported fixture=%s)", median, pathologicalBound, tc.name)
			}
		})
	}
}
