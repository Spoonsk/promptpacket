package canary_test

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testGoTool(t *testing.T) string {
	t.Helper()
	if testGoBin != "" {
		return testGoBin
	}
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	root := runtime.GOROOT()
	if root == "" {
		t.Fatal("go toolchain not found")
	}
	candidate := filepath.Join(root, "bin", "go")
	if runtime.GOOS == "windows" {
		candidate += ".exe"
	}
	return candidate
}

// buildPinnedBinaryVariant builds a tiny synthetic Go "promptpacket" module
// binary with chosen module path, optional dirty working tree and optional VCS
// metadata (never the repository's own working tree).
func buildPinnedBinaryVariant(t *testing.T, modulePath string, dirty, withVCS bool) ([]byte, string) {
	t.Helper()
	if modulePath == "" {
		modulePath = "github.com/Spoonsk/promptpacket"
	}
	repoDir := t.TempDir()
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "go.mod"), []byte("module "+modulePath+"\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyConfig := filepath.Join(outDir, "gitconfig-empty")
	if err := os.WriteFile(emptyConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gitEnv := withEnv(os.Environ(), map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   emptyConfig,
		"GIT_TERMINAL_PROMPT": "0",
	})
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "go.mod", "main.go"},
		{"-c", "user.name=Canary Pinned", "-c", "user.email=canary@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Synthetic pinned binary variant commit"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = gitEnv
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("variant git %v failed: %v\n%s", args, err, out)
		}
	}
	rev := exec.Command("git", "rev-parse", "HEAD")
	rev.Dir = repoDir
	rev.Env = gitEnv
	revOut, err := rev.CombinedOutput()
	if err != nil {
		t.Fatalf("variant git rev-parse HEAD: %v\n%s", err, revOut)
	}
	commit := strings.TrimSpace(string(revOut))
	if dirty {
		// A tracked modification after the commit makes vcs.modified=true while
		// keeping vcs.revision at the recorded commit.
		dirtySource := "package main\n\nfunc main() {}\n// synthetic dirty working-tree edit for the canary fixture\n"
		if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte(dirtySource), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	binaryPath := filepath.Join(outDir, "promptpacket-variant")
	args := []string{"build", "-trimpath", "-ldflags", "-s -w", "-o", binaryPath}
	if !withVCS {
		args = append(args, "-buildvcs=false")
	}
	args = append(args, ".")
	build := exec.Command(testGoTool(t), args...)
	build.Dir = repoDir
	build.Env = gitEnv
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("variant go build failed: %v\n%s", err, out)
	}
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	return data, commit
}

func setTargetRecordedCommit(t *testing.T, files map[string]string, commit string) {
	t.Helper()
	line := "# Upstream source: promptpacket examples/ (recorded upstream commit: " + commit + ")."
	for _, rel := range []string{githubTargetWorkflowPath, adoPipelinePath} {
		files[rel] = replaceRecordedUpstreamHeader(t, files[rel], line)
	}
}

const preflightProbeScript = `import importlib.util, sys, types
spec = importlib.util.spec_from_file_location("promptpacket_canary", sys.argv[1])
module = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(module)
forge = sys.argv[2]
clone_dir = sys.argv[3]
func_name = sys.argv[4]
settings = types.SimpleNamespace(forge=forge, organization="org", project="proj", repository=("canary/repo" if forge == "github" else "repo"))
try:
    getattr(module, func_name)(settings, clone_dir)
except module.CanaryError as exc:
    sys.stdout.write("ERR:" + exc.message + "\n")
else:
    sys.stdout.write("OK\n")
`

const validatorProbeScript = `import importlib.util, sys
spec = importlib.util.spec_from_file_location("promptpacket_canary", sys.argv[1])
module = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(module)
with open(sys.argv[2], "r", encoding="utf-8") as handle:
    body = handle.read()
func_name = sys.argv[3]
try:
    result = getattr(module, func_name)(body)
except module.CanaryError as exc:
    sys.stdout.write("ERR:" + exc.message + "\n")
else:
    sys.stdout.write("OK\n" if result is not False else "PENDING\n")
`

func writePreflightTarget(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		writeFile(t, dir, filepath.FromSlash(name), content)
	}
	return dir
}

func preflightProbeEnv(t *testing.T) []string {
	t.Helper()
	return withEnv(isolatedEnv(t), map[string]string{
		"PROMPTPACKET_CANARY_GO_BIN": testGoBin,
		"PYTHONIOENCODING":           "utf-8",
	})
}

func runPreflightFunction(t *testing.T, python, forge, cloneDir, funcName string) string {
	t.Helper()
	scriptFile := writeFile(t, t.TempDir(), "preflight_probe.py", preflightProbeScript)
	canaryScript := filepath.Join(repoRoot(t), "canary", "canary.py")
	res := runProcess(python, "", preflightProbeEnv(t), scriptFile, canaryScript, forge, cloneDir, funcName)
	if res.code != 0 {
		t.Fatalf("preflight probe %s failed (exit %d):\nstdout: %s\nstderr: %s", funcName, res.code, res.stdout, res.stderr)
	}
	line := strings.TrimSpace(res.stdout)
	if line == "OK" {
		return ""
	}
	if strings.HasPrefix(line, "ERR:") {
		return strings.TrimPrefix(line, "ERR:")
	}
	t.Fatalf("preflight probe %s returned unexpected output: %q (stderr: %s)", funcName, res.stdout, res.stderr)
	return ""
}

func runValidatorFailure(t *testing.T, python, validatorName, body string) string {
	t.Helper()
	scriptFile := writeFile(t, t.TempDir(), "validator_probe.py", validatorProbeScript)
	bodyFile := writeFile(t, t.TempDir(), "body.txt", body)
	canaryScript := filepath.Join(repoRoot(t), "canary", "canary.py")
	env := withEnv(isolatedEnv(t), map[string]string{"PYTHONIOENCODING": "utf-8"})
	res := runProcess(python, "", env, scriptFile, canaryScript, bodyFile, validatorName)
	if res.code != 0 {
		t.Fatalf("validator probe %s failed (exit %d):\nstdout: %s\nstderr: %s", validatorName, res.code, res.stdout, res.stderr)
	}
	line := strings.TrimSpace(res.stdout)
	if line == "OK" || line == "PENDING" {
		t.Fatalf("validator %s unexpectedly accepted the body (output %q)", validatorName, line)
	}
	if !strings.HasPrefix(line, "ERR:") {
		t.Fatalf("validator %s returned unexpected output: %q (stderr: %s)", validatorName, res.stdout, res.stderr)
	}
	return strings.TrimPrefix(line, "ERR:")
}

// assertPreflightFailureEndToEnd keeps full canary-script coverage of preflight
// failures (exit 1, loud STALE output, no PR/branch/note/API mutation, temp
// cleanup, no token leak) while the variant matrices run the real preflight
// functions directly without repeating the full canary process.
func assertPreflightFailureEndToEnd(t *testing.T, python, forge string, mutate func(t *testing.T, files map[string]string), want []string) {
	t.Helper()
	runTemp, baseEnv := newRunEnv(t)
	bare, baseSHA := createTargetBareWithFiles(t, baseEnv, func(files map[string]string) {
		mutate(t, files)
	})
	if forge == "github" {
		const token = "CANARY_FAKE_GITHUB_TOKEN_PREFLIGHT_E2E_123"
		mock := newGHMock(token, "/repos/canary/repo", 61, commentBody(false))
		server := httptest.NewServer(mock)
		defer server.Close()
		env := githubEnv(baseEnv, server.URL, bare, token)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("preflight-failure github target exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "preflight-failure github target output", combined, want)
		containsNone(t, "preflight-failure github target output", combined, []string{token})
		preflight, create, close, poll, badAuth, _, _, _ := mock.snapshot()
		if badAuth || preflight != 1 || create != 0 || close != 0 || poll != 0 {
			t.Errorf("preflight-failure github target counts badAuth=%v preflight/create/close/poll = %d/%d/%d/%d, want false/1/0/0/0",
				badAuth, preflight, create, close, poll)
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
		return
	}
	const pat = "CANARY_FAKE_ADO_PAT_PREFLIGHT_E2E_123"
	const basePath = "/proj/_apis/git/repositories/repo"
	mock := newADOMock(pat, basePath, 62, commentBody(false))
	server := httptest.NewServer(mock)
	defer server.Close()
	env := adoEnv(baseEnv, server.URL, bare, pat)
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 1 {
		t.Fatalf("preflight-failure ado target exit = %d, want 1; output:\n%s", res.code, combined)
	}
	containsAll(t, "preflight-failure ado target output", combined, want)
	containsNone(t, "preflight-failure ado target output", combined, []string{pat})
	preflight, create, abandon, poll, badAuth, _, _, _ := mock.snapshot()
	if badAuth || preflight != 1 || create != 0 || abandon != 0 || poll != 0 {
		t.Errorf("preflight-failure ado target counts badAuth=%v preflight/create/abandon/poll = %d/%d/%d/%d, want false/1/0/0/0",
			badAuth, preflight, create, abandon, poll)
	}
	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

func TestCanaryPythonParserHelpers(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	script := `import importlib.util, sys
spec = importlib.util.spec_from_file_location("promptpacket_canary", sys.argv[1])
module = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(module)
commit = "0123456789abcdef0123456789abcdef01234567"
sample = """synthetic-pinned-promptpacket: go1.27.5
\tpath\tgithub.com/Spoonsk/promptpacket/cmd/promptpacket
\tmod\tgithub.com/Spoonsk/promptpacket\tv0.2.2\t
\tbuild\t-buildmode=exe
\tbuild\tvcs=git
\tbuild\tvcs.revision=0123456789abcdef0123456789abcdef01234567
\tbuild\tvcs.modified=false
"""
info = module.parse_go_build_info(sample)
assert info["path"] == "github.com/Spoonsk/promptpacket/cmd/promptpacket", info
assert info["mod"] == "github.com/Spoonsk/promptpacket", info
assert info["module_version"] == "v0.2.2", info
assert info["vcs"] == "git", info
assert info["vcs_revision"] == commit, info
assert info["vcs_modified"] == "false", info
assert module.binary_module_matches(info)
wrong_module = sample.replace("github.com/Spoonsk/promptpacket", "example.invalid/not-promptpacket")
assert not module.binary_module_matches(module.parse_go_build_info(wrong_module))
assert module.parse_recorded_upstream_commit("# Upstream source: promptpacket examples/ (recorded upstream commit: " + commit + ").") == commit
assert module.parse_recorded_upstream_commit("# Upstream source: promptpacket examples/ (record the commit/tag you copied here: ____).") == ""
assert module.parse_recorded_upstream_commit("no upstream header here " + commit) == ""
assert module.parse_recorded_upstream_commit("# Upstream source: promptpacket examples/ (short " + commit[:39] + ").") == ""
print("parser helpers verified")
`
	scriptFile := writeFile(t, t.TempDir(), "verify_parser_helpers.py", script)
	canaryScript := filepath.Join(repoRoot(t), "canary", "canary.py")
	res := runProcess(python, "", nil, scriptFile, canaryScript)
	if res.code != 0 || !strings.Contains(res.stdout, "parser helpers verified") {
		t.Fatalf("canary parser helper checks failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
}

func TestCanaryPinnedBinaryFreshnessPreflight(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	dirtyBytes, dirtyCommit := buildPinnedBinaryVariant(t, "", true, true)
	noVCSBytes, noVCSCommit := buildPinnedBinaryVariant(t, "", false, false)
	wrongModuleBytes, wrongModuleCommit := buildPinnedBinaryVariant(t, "example.invalid/not-promptpacket", false, true)
	recordedMismatch := strings.Repeat("a", 40)
	nonGoBytes := []byte("synthetic fake not-a-go-binary file (never real data)\n")

	cases := []struct {
		name   string
		forge  string
		mutate func(t *testing.T, files map[string]string)
		want   []string
		forbid []string
	}{
		{
			name:  "github revision mismatch fails naming pinned binary and recorded commit",
			forge: "github",
			mutate: func(t *testing.T, files map[string]string) {
				setTargetRecordedCommit(t, files, recordedMismatch)
			},
			want: []string{
				"STALE CANARY TARGET",
				"github canary target repository canary/repo",
				"bin/promptpacket",
				testPinnedBinaryCommit,
				recordedMismatch,
				"docs/canary.md",
			},
		},
		{
			name:  "azure devops revision mismatch fails naming pinned exe and recorded commit",
			forge: "azuredevops",
			mutate: func(t *testing.T, files map[string]string) {
				setTargetRecordedCommit(t, files, recordedMismatch)
			},
			want: []string{
				"STALE CANARY TARGET",
				"azuredevops canary target repository org/proj/repo",
				"bin/promptpacket.exe",
				testPinnedBinaryCommit,
				recordedMismatch,
				"docs/canary.md",
			},
		},
		{
			name:  "github dirty build (vcs.modified=true) fails",
			forge: "github",
			mutate: func(t *testing.T, files map[string]string) {
				files["bin/promptpacket"] = string(dirtyBytes)
				files["bin/promptpacket.exe"] = string(dirtyBytes)
				setTargetRecordedCommit(t, files, dirtyCommit)
			},
			want: []string{
				"STALE CANARY TARGET",
				"canary/repo",
				"bin/promptpacket",
				"vcs.modified=true",
				dirtyCommit,
				"docs/canary.md",
			},
		},
		{
			name:  "azure devops missing VCS build metadata fails",
			forge: "azuredevops",
			mutate: func(t *testing.T, files map[string]string) {
				files["bin/promptpacket"] = string(noVCSBytes)
				files["bin/promptpacket.exe"] = string(noVCSBytes)
				setTargetRecordedCommit(t, files, noVCSCommit)
			},
			want: []string{
				"STALE CANARY TARGET",
				"org/proj/repo",
				"bin/promptpacket.exe",
				"no embedded VCS revision",
				noVCSCommit,
				"docs/canary.md",
			},
		},
		{
			name:  "github module mismatch fails",
			forge: "github",
			mutate: func(t *testing.T, files map[string]string) {
				files["bin/promptpacket"] = string(wrongModuleBytes)
				files["bin/promptpacket.exe"] = string(wrongModuleBytes)
				setTargetRecordedCommit(t, files, wrongModuleCommit)
			},
			want: []string{
				"STALE CANARY TARGET",
				"canary/repo",
				"bin/promptpacket",
				"is not a github.com/Spoonsk/promptpacket build",
				"example.invalid/not-promptpacket",
				wrongModuleCommit,
				"docs/canary.md",
			},
		},
		{
			name:  "github missing pinned binary fails",
			forge: "github",
			mutate: func(t *testing.T, files map[string]string) {
				delete(files, "bin/promptpacket")
			},
			want: []string{
				"STALE CANARY TARGET",
				"canary/repo",
				"missing pinned binary at bin/promptpacket",
				testPinnedBinaryCommit,
				"docs/canary.md",
			},
		},
		{
			name:  "azure devops missing pinned binary fails",
			forge: "azuredevops",
			mutate: func(t *testing.T, files map[string]string) {
				delete(files, "bin/promptpacket.exe")
			},
			want: []string{
				"STALE CANARY TARGET",
				"org/proj/repo",
				"missing pinned binary at bin/promptpacket.exe",
				testPinnedBinaryCommit,
				"docs/canary.md",
			},
		},
		{
			name:  "github unreadable non-Go pinned binary build metadata fails clearly",
			forge: "github",
			mutate: func(t *testing.T, files map[string]string) {
				files["bin/promptpacket"] = string(nonGoBytes)
				files["bin/promptpacket.exe"] = string(nonGoBytes)
			},
			want: []string{
				"STALE CANARY TARGET",
				"canary/repo",
				"could not read build metadata for pinned binary bin/promptpacket",
				testPinnedBinaryCommit,
				"docs/canary.md",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := defaultTargetFiles(t)
			tc.mutate(t, files)
			cloneDir := writePreflightTarget(t, files)
			message := runPreflightFunction(t, python, tc.forge, cloneDir, "check_pinned_binary_freshness")
			if message == "" {
				t.Fatalf("pinned binary freshness preflight unexpectedly passed for %s", tc.name)
			}
			containsAll(t, "stale pinned target preflight message", message, tc.want)
			containsNone(t, "stale pinned target preflight message", message, tc.forbid)
		})
	}
}

func TestCanaryPinnedBinaryFreshnessPreflightEndToEnd(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	recordedMismatch := strings.Repeat("a", 40)
	t.Run("github revision mismatch", func(t *testing.T) {
		t.Parallel()
		assertPreflightFailureEndToEnd(t, python, "github", func(t *testing.T, files map[string]string) {
			setTargetRecordedCommit(t, files, recordedMismatch)
		}, []string{
			"STALE CANARY TARGET",
			"github canary target repository canary/repo",
			"bin/promptpacket",
			testPinnedBinaryCommit,
			recordedMismatch,
			"docs/canary.md",
		})
	})
	t.Run("azure devops missing pinned binary", func(t *testing.T) {
		t.Parallel()
		assertPreflightFailureEndToEnd(t, python, "azuredevops", func(t *testing.T, files map[string]string) {
			delete(files, "bin/promptpacket.exe")
		}, []string{
			"STALE CANARY TARGET",
			"azuredevops canary target repository org/proj/repo",
			"missing pinned binary at bin/promptpacket.exe",
			testPinnedBinaryCommit,
			"docs/canary.md",
		})
	})
}

func TestCanaryTargetFixturesDriftPreflight(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	cases := []struct {
		name        string
		forge       string
		targetRel   string
		upstreamRel string
		mutate      func(files map[string]string)
	}{
		{
			name:        "github missing fixture mirror file",
			forge:       "github",
			targetRel:   "canary-fixtures/notes/pr-present.json",
			upstreamRel: "canary/fixtures/notes/pr-present.json",
			mutate: func(files map[string]string) {
				delete(files, "canary-fixtures/notes/pr-present.json")
			},
		},
		{
			name:        "github stale fixture mirror file",
			forge:       "github",
			targetRel:   "canary-fixtures/notes/second-commit.json",
			upstreamRel: "canary/fixtures/notes/second-commit.json",
			mutate: func(files map[string]string) {
				files["canary-fixtures/notes/second-commit.json"] += "\n"
			},
		},
		{
			name:        "azure devops missing fixture mirror file",
			forge:       "azuredevops",
			targetRel:   "canary-fixtures/capture/opencode/seed.json",
			upstreamRel: "canary/fixtures/capture/opencode/seed.json",
			mutate: func(files map[string]string) {
				delete(files, "canary-fixtures/capture/opencode/seed.json")
			},
		},
		{
			name:        "azure devops stale fixture mirror file",
			forge:       "azuredevops",
			targetRel:   "canary-fixtures/adversarial/adversarial-packet.json",
			upstreamRel: "canary/fixtures/adversarial/adversarial-packet.json",
			mutate: func(files map[string]string) {
				files["canary-fixtures/adversarial/adversarial-packet.json"] += "\n"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := defaultTargetFiles(t)
			tc.mutate(files)
			cloneDir := writePreflightTarget(t, files)
			message := runPreflightFunction(t, python, tc.forge, cloneDir, "check_target_fixtures_drift")
			if message == "" {
				t.Fatalf("canary fixture drift preflight unexpectedly passed for %s", tc.name)
			}
			containsAll(t, "stale fixture target preflight message", message, []string{
				"STALE CANARY TARGET",
				tc.targetRel,
				"(canary fixture: " + tc.upstreamRel + ")",
				"docs/canary.md",
				"canary fixtures",
			})
		})
	}
}

func TestCanaryTargetFixturesDriftPreflightEndToEnd(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	t.Run("github missing fixture mirror file", func(t *testing.T) {
		t.Parallel()
		assertPreflightFailureEndToEnd(t, python, "github", func(t *testing.T, files map[string]string) {
			delete(files, "canary-fixtures/notes/pr-present.json")
		}, []string{
			"STALE CANARY TARGET",
			"canary target repository canary/repo",
			"canary-fixtures/notes/pr-present.json",
			"(canary fixture: canary/fixtures/notes/pr-present.json)",
			"docs/canary.md",
			"canary fixtures",
		})
	})
	t.Run("azure devops stale fixture mirror file", func(t *testing.T) {
		t.Parallel()
		assertPreflightFailureEndToEnd(t, python, "azuredevops", func(t *testing.T, files map[string]string) {
			files["canary-fixtures/adversarial/adversarial-packet.json"] += "\n"
		}, []string{
			"STALE CANARY TARGET",
			"canary target repository org/proj/repo",
			"canary-fixtures/adversarial/adversarial-packet.json",
			"(canary fixture: canary/fixtures/adversarial/adversarial-packet.json)",
			"docs/canary.md",
			"canary fixtures",
		})
	})
}

func TestCanaryPinnedBinaryFreshnessMatchingMetadataPasses(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	// Full-flow preflight success is also exercised by the GitHub and Azure
	// DevOps success scenarios; here both forges' matching metadata are checked
	// directly without repeating the full canary process.
	for _, forge := range []string{"github", "azuredevops"} {
		cloneDir := writePreflightTarget(t, defaultTargetFiles(t))
		if message := runPreflightFunction(t, python, forge, cloneDir, "check_pinned_binary_freshness"); message != "" {
			t.Errorf("matching pinned binary metadata preflight failed for %s: %s", forge, message)
		}
	}
}

func TestGitHubCanaryOldCommentWithoutBRAndOriginFails(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	replaceHeader := func(body, replacement string) string {
		return strings.Replace(body, "| Conversation (short) | Origin | Prompt (redacted, quoted data) | Model |", replacement, 1)
	}
	cases := []struct {
		name string
		body func() string
		want string
	}{
		{
			name: "old pinned binary comment lacks br and Origin",
			body: oldStylePresentCommentBody,
			want: "| Origin |",
		},
		{
			name: "comment lacks Origin column",
			body: func() string {
				return replaceHeader(presentCommentBodyFirst(), "| Conversation (short) | Prompt (redacted, quoted data) | Model |")
			},
			want: "| Origin |",
		},
		{
			name: "comment lacks br line breaks",
			body: func() string {
				return strings.ReplaceAll(presentCommentBodyFirst(), "<br>", "\\n")
			},
			want: "<br>",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if i > 0 {
				// The old-style full-flow canary failure below covers exit code,
				// PR cleanup and token safety; the remaining variants run the
				// real comment validator directly without repeating the full
				// canary process.
				message := runValidatorFailure(t, python, "present_first_validator", tc.body())
				containsAll(t, "old-comment validator failure", message, []string{
					"PR comment assertion failed",
					"missing required content",
					tc.want,
				})
				return
			}
			runTemp, baseEnv := newRunEnv(t)
			bare, baseSHA := createTargetBare(t, baseEnv)
			const token = "CANARY_FAKE_GITHUB_TOKEN_OLD_COMMENT_123"
			mock := newGHMock(token, "/repos/canary/repo", 81, tc.body())
			server := httptest.NewServer(mock)
			defer server.Close()
			env := githubEnv(baseEnv, server.URL, bare, token)
			res := runCanary(t, python, env)
			combined := res.stdout + res.stderr
			if res.code != 1 {
				t.Fatalf("old-comment canary exit = %d, want 1; output:\n%s", res.code, combined)
			}
			containsAll(t, "old-comment failure output", combined, []string{
				"FAIL",
				"PR comment assertion failed",
				"missing required content",
				tc.want,
			})
			containsNone(t, "old-comment failure output", combined, []string{token})
			preflight, create, close, poll, badAuth, _, closePayload, _ := mock.snapshot()
			if badAuth || preflight != 1 || create != 1 || close != 1 || poll < 1 {
				t.Errorf("old-comment counts badAuth=%v preflight/create/close/poll = %d/%d/%d/%d, want false/1/1/1/>=1",
					badAuth, preflight, create, close, poll)
			}
			if closePayload["state"] != "closed" {
				t.Errorf("old-comment PR close payload state = %v, want closed", closePayload["state"])
			}
			assertBareCleanedUp(t, bare, baseSHA, baseEnv)
			assertTempClean(t, runTemp)
		})
	}
}

func TestGitHubCanaryMissingLogWrongBodyFails(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	cases := []struct {
		name   string
		mutate func(body string) string
		want   string
	}{
		{
			name: "missing No prompt log attached notice",
			mutate: func(body string) string {
				return strings.Replace(body, "**No prompt log attached**", "**Prompt log notice missing**", 1)
			},
			want: "**No prompt log attached**",
		},
		{
			name: "wrong log state present instead of missing",
			mutate: func(body string) string {
				return strings.Replace(body, "Log state: **missing**", "Log state: **present**", 1)
			},
			want: "Log state: **missing**",
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if i > 0 {
				message := runValidatorFailure(t, python, "missing_log_validator", tc.mutate(missingCommentBody()))
				containsAll(t, "wrong missing-log body validator failure", message, []string{
					"PR comment assertion failed",
					"missing required content",
					tc.want,
				})
				return
			}
			runTemp, baseEnv := newRunEnv(t)
			bare, baseSHA := createTargetBare(t, baseEnv)
			const token = "CANARY_FAKE_GITHUB_TOKEN_WRONG_MISSING_123"
			sim := scriptedCanaryBodyProvider(82, 83, 0)
			mock := newGHMock(token, "/repos/canary/repo", 82, commentBody(false))
			mock.bodyProvider = func(prNumber int, head string) string {
				body := sim(prNumber, head)
				if strings.Contains(body, "Log state: **missing**") {
					return tc.mutate(body)
				}
				return body
			}
			server := httptest.NewServer(mock)
			defer server.Close()
			env := githubEnv(baseEnv, server.URL, bare, token)
			res := runCanary(t, python, env)
			combined := res.stdout + res.stderr
			if res.code != 1 {
				t.Fatalf("wrong missing-log body canary exit = %d, want 1; output:\n%s", res.code, combined)
			}
			containsAll(t, "wrong missing-log body output", combined, []string{
				"FAIL",
				"PR comment assertion failed",
				"missing required content",
				tc.want,
			})
			containsNone(t, "wrong missing-log body output", combined, []string{token})
			preflight, create, close, poll, badAuth, _, closePayload, _ := mock.snapshot()
			if badAuth || preflight != 1 || create != 2 || close != 2 || poll < 2 {
				t.Errorf("wrong missing-log body counts badAuth=%v preflight/create/close/poll = %d/%d/%d/%d, want false/1/2/2/>=2",
					badAuth, preflight, create, close, poll)
			}
			if closePayload["state"] != "closed" {
				t.Errorf("wrong missing-log body close payload state = %v, want closed", closePayload["state"])
			}
			mock.mu.Lock()
			closedCount := len(mock.closedPRNumbers)
			createdCount := len(mock.createdPRs)
			mock.mu.Unlock()
			if closedCount != createdCount {
				t.Errorf("wrong missing-log body closed %d of %d created PRs, want all closed", closedCount, createdCount)
			}
			assertBareCleanedUp(t, bare, baseSHA, baseEnv)
			assertTempClean(t, runTemp)
		})
	}
}

func TestGitHubCanarySecondCommitDuplicateOrChangedCommentFails(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	cases := []struct {
		name      string
		duplicate bool
		mutateID  bool
		want      []string
	}{
		{
			name:      "duplicate marker comment after second commit",
			duplicate: true,
			want:      []string{"PR comment assertion failed", "expected exactly one comment with the promptpacket marker, found 2"},
		},
		{
			name:     "new comment id after second commit",
			mutateID: true,
			want: []string{
				"PR comment assertion failed",
				"changed the marker comment identity",
				"expected the same comment updated in place with no duplicate",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runTemp, baseEnv := newRunEnv(t)
			bare, baseSHA := createTargetBare(t, baseEnv)
			const token = "CANARY_FAKE_GITHUB_TOKEN_SECOND_COMMIT_FAIL_123"
			mock := newGHMock(token, "/repos/canary/repo", 83, commentBody(false))
			mock.bodyProvider = scriptedCanaryBodyProvider(83, 0, 0)
			mock.duplicateOnUpdate = tc.duplicate
			mock.mutateIDOnUpdate = tc.mutateID
			server := httptest.NewServer(mock)
			defer server.Close()
			env := githubEnv(baseEnv, server.URL, bare, token)
			res := runCanary(t, python, env)
			combined := res.stdout + res.stderr
			if res.code != 1 {
				t.Fatalf("second-commit failure canary exit = %d, want 1; output:\n%s", res.code, combined)
			}
			containsAll(t, "second-commit failure output", combined, append([]string{"FAIL"}, tc.want...))
			containsNone(t, "second-commit failure output", combined, []string{token})
			preflight, create, close, poll, badAuth, _, closePayload, _ := mock.snapshot()
			if badAuth || preflight != 1 || create != 1 || close != 1 || poll < 2 {
				t.Errorf("second-commit failure counts badAuth=%v preflight/create/close/poll = %d/%d/%d/%d, want false/1/1/1/>=2",
					badAuth, preflight, create, close, poll)
			}
			if closePayload["state"] != "closed" {
				t.Errorf("second-commit failure close payload state = %v, want closed", closePayload["state"])
			}
			assertBareCleanedUp(t, bare, baseSHA, baseEnv)
			assertTempClean(t, runTemp)
		})
	}
}

func TestAzureDevOpsCanaryOldCommentAndSecondCommitDuplicateFail(t *testing.T) {
	t.Parallel()
	python := findPython(t)
	const pat = "CANARY_FAKE_ADO_PAT_NEGATIVE_SCENARIO_123"
	const basePath = "/proj/_apis/git/repositories/repo"
	t.Run("old comment lacks br and Origin", func(t *testing.T) {
		t.Parallel()
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBare(t, baseEnv)
		mock := newADOMock(pat, basePath, 91, oldStylePresentCommentBody())
		server := httptest.NewServer(mock)
		defer server.Close()
		env := adoEnv(baseEnv, server.URL, bare, pat)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("ADO old-comment canary exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "ADO old-comment failure output", combined, []string{
			"FAIL",
			"PR comment assertion failed",
			"missing required content",
			"| Origin |",
		})
		containsNone(t, "ADO old-comment failure output", combined, []string{pat})
		preflight, create, abandon, poll, badAuth, _, abandonPayload, _ := mock.snapshot()
		if badAuth || preflight != 1 || create != 1 || abandon != 1 || poll < 1 {
			t.Errorf("ADO old-comment counts badAuth=%v preflight/create/abandon/poll = %d/%d/%d/%d, want false/1/1/1/>=1",
				badAuth, preflight, create, abandon, poll)
		}
		if abandonPayload["status"] != "abandoned" {
			t.Errorf("ADO old-comment abandon payload status = %v, want abandoned", abandonPayload["status"])
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
	t.Run("duplicate marker thread after second commit", func(t *testing.T) {
		t.Parallel()
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBare(t, baseEnv)
		mock := newADOMock(pat, basePath, 92, commentBody(false))
		mock.bodyProvider = scriptedCanaryBodyProvider(92, 0, 0)
		mock.duplicateOnUpdate = true
		server := httptest.NewServer(mock)
		defer server.Close()
		env := adoEnv(baseEnv, server.URL, bare, pat)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("ADO second-commit duplicate canary exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "ADO second-commit duplicate output", combined, []string{
			"FAIL",
			"PR comment assertion failed",
			"expected exactly one comment with the promptpacket marker, found 2",
		})
		containsNone(t, "ADO second-commit duplicate output", combined, []string{pat})
		preflight, create, abandon, poll, badAuth, _, abandonPayload, _ := mock.snapshot()
		if badAuth || preflight != 1 || create != 1 || abandon != 1 || poll < 2 {
			t.Errorf("ADO second-commit duplicate counts badAuth=%v preflight/create/abandon/poll = %d/%d/%d/%d, want false/1/1/1/>=2",
				badAuth, preflight, create, abandon, poll)
		}
		if abandonPayload["status"] != "abandoned" {
			t.Errorf("ADO second-commit duplicate abandon payload status = %v, want abandoned", abandonPayload["status"])
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
}
