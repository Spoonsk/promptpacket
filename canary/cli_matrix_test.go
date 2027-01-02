package canary_test

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func matrixScriptPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "canary", "cli_matrix.py")
}

func runMatrixScript(t *testing.T, python string, env []string) procResult {
	t.Helper()
	slots := canaryRunLimiter()
	slots <- struct{}{}
	defer func() { <-slots }()
	return runProcess(python, repoRoot(t), env, matrixScriptPath(t))
}

func assertMatrixValueFree(t *testing.T, label, text string) {
	t.Helper()
	containsNone(t, label, text, []string{
		"sk-CORPUS",
		"ghp_CORPUS",
		"CANARYRULE",
		"CANARY-CAPTURE",
		"CANARY-FIXTURE",
		"CANARY-FEATURE",
		"synthetic fake",
		"Traceback (most recent call last)",
	})
}

func TestCLIFeatureMatrixPassesAgainstBuiltBinary(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
	env := withEnv(baseEnv, map[string]string{
		"PROMPTPACKET_BIN":                 canaryBinary,
		"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
		"PROMPTPACKET_CLI_MATRIX_SKIP":     "",
	})
	res := runMatrixScript(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("CLI feature matrix exit = %d, want 0; output:\n%s", res.code, combined)
	}
	containsAll(t, "CLI feature matrix output", combined, []string{
		"cli-feature-canary: scenario capture-providers PASS",
		"cli-feature-canary: scenario orchestrator-capture PASS",
		"cli-feature-canary: scenario hooks-publication PASS",
		"cli-feature-canary: scenario config-doctor-uninstall-rules PASS",
		"cli-feature-canary: scenario review-table-history-skills PASS",
		"cli-feature-canary: PASS: CLI feature matrix completed cleanly (5 scenarios)",
	})
	line := readSummaryFile(t, summaryPath)
	const wantSummary = "cli-feature-canary: PASS: CLI feature matrix completed cleanly (5 scenarios)"
	if line != wantSummary {
		t.Errorf("matrix pass summary = %q, want %q", line, wantSummary)
	}
	assertMatrixValueFree(t, "CLI feature matrix output", combined)
	assertMatrixValueFree(t, "CLI feature matrix summary", line)
	assertTempClean(t, runTemp)
}

func TestCLIFeatureMatrixSummaryAndFailurePaths(t *testing.T) {
	t.Parallel()
	python := findPython(t)

	t.Run("skip exit 0 writes SKIPPED summary", func(t *testing.T) {
		t.Parallel()
		runTemp, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_BIN":                 canaryBinary,
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
			"PROMPTPACKET_CLI_MATRIX_SKIP":     "true",
		})
		res := runMatrixScript(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 0 {
			t.Fatalf("matrix skip exit = %d, want 0; output:\n%s", res.code, combined)
		}
		containsAll(t, "matrix skip output", combined, []string{"cli-feature-canary: SKIPPED:", "PROMPTPACKET_CLI_MATRIX_SKIP"})
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "matrix skip summary", line, []string{"cli-feature-canary: SKIPPED:", "PROMPTPACKET_CLI_MATRIX_SKIP"})
		assertMatrixValueFree(t, "matrix skip output", combined)
		assertMatrixValueFree(t, "matrix skip summary", line)
		assertTempClean(t, runTemp)
	})

	t.Run("config error exit 2 writes error summary", func(t *testing.T) {
		t.Parallel()
		runTemp, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
		missingBinary := filepath.Join(t.TempDir(), "missing", "promptpacket")
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_BIN":                 missingBinary,
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
		})
		res := runMatrixScript(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 2 {
			t.Fatalf("matrix config error exit = %d, want 2; output:\n%s", res.code, combined)
		}
		containsAll(t, "matrix config error output", combined, []string{"cli-feature-canary: error:", "PROMPTPACKET_BIN"})
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "matrix config error summary", line, []string{"cli-feature-canary: error:", "PROMPTPACKET_BIN"})
		assertMatrixValueFree(t, "matrix config error output", combined)
		assertMatrixValueFree(t, "matrix config error summary", line)
		assertTempClean(t, runTemp)
	})

	t.Run("simulated failure exit 1 fixed value-free message", func(t *testing.T) {
		t.Parallel()
		runTemp, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_BIN":                     canaryBinary,
			"PROMPTPACKET_CANARY_SUMMARY_FILE":     summaryPath,
			"PROMPTPACKET_CANARY_SIMULATE_FAILURE": "true",
		})
		res := runMatrixScript(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("matrix simulated failure exit = %d, want 1; output:\n%s", res.code, combined)
		}
		const want = "canary: FAIL: simulated canary failure (manual dispatch input)"
		containsAll(t, "matrix simulated failure output", combined, []string{want})
		line := readSummaryFile(t, summaryPath)
		if line != want {
			t.Errorf("matrix simulated failure summary = %q, want %q", line, want)
		}
		assertMatrixValueFree(t, "matrix simulated failure output", combined)
		assertMatrixValueFree(t, "matrix simulated failure summary", line)
		assertTempClean(t, runTemp)
	})

	t.Run("unexpected error exit 1 writes value-free summary", func(t *testing.T) {
		t.Parallel()
		_, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
		script := `import importlib.util, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("promptpacket_cli_matrix", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
def boom(*args, **kwargs):
    raise RuntimeError("synthetic unexpected failure for matrix test")
module.resolve_binary = lambda: "unused-matrix-binary"
module.run_matrix = boom
sys.exit(module.main([]))
`
		scriptFile := writeFile(t, t.TempDir(), "matrix_unexpected_error.py", script)
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
			"PYTHONIOENCODING":                 "utf-8",
		})
		res := runProcess(python, "", env, scriptFile, matrixScriptPath(t))
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("matrix unexpected error exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "matrix unexpected error output", combined, []string{
			"cli-feature-canary: FAIL: unexpected error:",
			"RuntimeError",
		})
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "matrix unexpected error summary", line, []string{"cli-feature-canary: FAIL: unexpected error:"})
		containsNone(t, "matrix unexpected error output", combined, []string{"Traceback (most recent call last)"})
		assertMatrixValueFree(t, "matrix unexpected error output", combined)
		assertMatrixValueFree(t, "matrix unexpected error summary", line)
	})

	t.Run("summary is bounded single-line and scrubs synthetic markers", func(t *testing.T) {
		t.Parallel()
		_, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "matrix-summary.txt")
		script := `import importlib.util, os, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("promptpacket_cli_matrix", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
message = ("cli-feature-canary: FAIL: line one\nline two\twith sk-CORPUSfakeCORPUSfake\r\n"
           + "ghp_CORPUSfakeCORPUSfakeCORPUSfake CANARY-CAPTURE-OPENCODE CANARY_FEATURE_MATRIX " + ("B" * 600))
module.write_summary(message)
`
		scriptFile := writeFile(t, t.TempDir(), "matrix_write_summary_bound.py", script)
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
			"PYTHONIOENCODING":                 "utf-8",
		})
		res := runProcess(python, "", env, scriptFile, matrixScriptPath(t))
		if res.code != 0 {
			t.Fatalf("matrix direct write_summary script failed (exit %d): %s%s", res.code, res.stdout, res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		if len(line) != 400 {
			t.Errorf("bounded matrix summary length = %d, want 400", len(line))
		}
		if !strings.HasSuffix(line, "...") {
			t.Errorf("bounded matrix summary should end with ... truncation marker: %q", line)
		}
		containsAll(t, "bounded matrix summary", line, []string{"cli-feature-canary: FAIL: line one line two with", "[REDACTED]"})
		containsNone(t, "bounded matrix summary", line, []string{
			"sk-CORPUSfakeCORPUSfake",
			"ghp_CORPUSfakeCORPUSfakeCORPUSfake",
			"CANARY-CAPTURE-OPENCODE",
			strings.Repeat("B", 500),
		})
	})
}

func TestCLIFeatureMatrixCleanupOnFailure(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	script := `import importlib.util, os, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("promptpacket_cli_matrix", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
fixtures = module.fixtures_root()
temp_dir = os.environ["TEMP"]

def temp_matrix_dirs():
    return sorted(name for name in os.listdir(temp_dir) if name.startswith("promptpacket-cli-matrix-"))

def failing_scenario(ctx):
    with open(os.path.join(ctx.workdir, "partial-work.txt"), "w", encoding="utf-8") as handle:
        handle.write("partial synthetic work")
    raise module.MatrixError("synthetic scenario assertion failure")

module.SCENARIOS = (("failing-scenario", failing_scenario),)
try:
    module.run_matrix("unused-matrix-binary", fixtures)
    raise SystemExit("expected MatrixError from failing scenario")
except module.MatrixError as exc:
    if "failing-scenario" not in exc.message or "synthetic scenario assertion failure" not in exc.message:
        raise SystemExit("unexpected scenario failure message: %s" % exc.message)
if temp_matrix_dirs():
    raise SystemExit("matrix left temp workdir after scenario failure: %r" % temp_matrix_dirs())

def crashing_scenario(ctx):
    raise RuntimeError("synthetic crash")

module.SCENARIOS = (("crashing-scenario", crashing_scenario),)
try:
    module.run_matrix("unused-matrix-binary", fixtures)
    raise SystemExit("expected failure from crashing scenario")
except RuntimeError:
    pass
if temp_matrix_dirs():
    raise SystemExit("matrix left temp workdir after scenario exception: %r" % temp_matrix_dirs())

module.SCENARIOS = (("ok-scenario", lambda ctx: None),)
original_cleanup = module.cleanup_workdir
captured = []
def failing_cleanup(path):
    captured.append(path)
    return "synthetic cleanup failure"
module.cleanup_workdir = failing_cleanup
try:
    try:
        module.run_matrix("unused-matrix-binary", fixtures)
        raise SystemExit("expected cleanup failure MatrixError")
    except module.MatrixError as exc:
        if "cleanup failed" not in exc.message:
            raise SystemExit("unexpected cleanup failure message: %s" % exc.message)
finally:
    module.cleanup_workdir = original_cleanup
for path in captured:
    module.cleanup_workdir(path)
if temp_matrix_dirs():
    raise SystemExit("matrix selftest left temp workdir behind: %r" % temp_matrix_dirs())
print("cleanup on failure verified")
`
	scriptFile := writeFile(t, t.TempDir(), "matrix_cleanup_failure.py", script)
	env := withEnv(baseEnv, map[string]string{"PYTHONIOENCODING": "utf-8"})
	res := runProcess(python, "", env, scriptFile, matrixScriptPath(t))
	if res.code != 0 || !strings.Contains(res.stdout, "cleanup on failure verified") {
		t.Fatalf("matrix cleanup-on-failure selftest failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
}

func TestCanaryFailureReporterCliFeatureMatrixFailure(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_CLI_MATRIX_123"
	mock := newReporterMock(token, "/repos/canary/repo", nil)
	server := httptest.NewServer(mock)
	defer server.Close()
	const matrixSummary = "cli-feature-canary: FAIL: hooks-publication: publish preview changed remote refs"
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "success",
		"githubSummary": "canary: PASS: github canary completed cleanly",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
		"cli":           "failure",
		"cliSummary":    matrixSummary,
	}))
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, combined)
	}
	containsNone(t, "reporter output", combined, []string{token})
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 1 || len(mock.updatePayloads) != 0 || len(mock.commentBodies) != 0 {
		t.Fatalf("reporter create/update/comment counts = %d/%d/%d, want 1/0/0",
			len(mock.createPayloads), len(mock.updatePayloads), len(mock.commentBodies))
	}
	body, _ := mock.createPayloads[0]["body"].(string)
	containsAll(t, "matrix failure tracker body", body, []string{
		"<!-- promptpacket-canary-failure-tracker -->",
		"CLI feature canary",
		"`cli-feature-canary`",
		"failure",
		matrixSummary,
		"https://example.invalid/canary/repo/actions/runs/1234567890",
		"docs/canary.md",
		"Inspect the failed run log",
		"comments on this issue and closes it",
	})
	containsNone(t, "matrix failure tracker body", body, []string{token})
	for _, raw := range mock.createRawBodies {
		containsNone(t, "matrix failure create request body", raw, []string{token})
	}
}
