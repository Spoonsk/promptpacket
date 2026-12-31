package examples_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

var exampleBinary string

func TestMain(m *testing.M) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "examples: getwd: %v\n", err)
		os.Exit(1)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "examples: locate repository root: %v\n", err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "promptpacket-examples-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "examples: temp dir: %v\n", err)
		os.Exit(1)
	}
	defer os.RemoveAll(tmp)
	binName := "promptpacket"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	exampleBinary = filepath.Join(tmp, binName)
	goBin := "go"
	if p, lerr := exec.LookPath("go"); lerr == nil {
		goBin = p
	} else if goroot := runtime.GOROOT(); goroot != "" {
		candidate := filepath.Join(goroot, "bin", "go")
		if runtime.GOOS == "windows" {
			candidate += ".exe"
		}
		goBin = candidate
	}
	build := exec.Command(goBin, "build", "-o", exampleBinary, "./cmd/promptpacket")
	build.Dir = root
	if out, berr := build.CombinedOutput(); berr != nil {
		fmt.Fprintf(os.Stderr, "examples: go build failed: %v\n%s\n", berr, out)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func findRepoRoot(start string) (string, error) {
	dir := filepath.Clean(start)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", start)
		}
		dir = parent
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func readRepoText(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func squashSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func containsAll(t *testing.T, label, text string, wants []string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s missing %q", label, want)
		}
	}
}

func containsNone(t *testing.T, label, text string, forbidden []string) {
	t.Helper()
	for _, bad := range forbidden {
		if strings.Contains(text, bad) {
			t.Errorf("%s unexpectedly contains %q", label, bad)
		}
	}
}

func findPython(t *testing.T) string {
	t.Helper()
	for _, candidate := range []string{"python3", "python"} {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		res := runProcess(path, "", nil, "-c", "import sys; print(sys.version_info[0])")
		if res.code == 0 && strings.Contains(res.stdout, "3") {
			return path
		}
	}
	t.Skip("python3/python not available; skipping Python-backed example helper tests")
	return ""
}

func findBash() string {
	if runtime.GOOS == "windows" {
		for _, candidate := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
		} {
			if _, err := os.Stat(candidate); err == nil {
				return candidate
			}
		}
	}
	if path, err := exec.LookPath("bash"); err == nil {
		return path
	}
	return ""
}

type procResult struct {
	stdout string
	stderr string
	code   int
}

func runProcess(name, dir string, env []string, args ...string) procResult {
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if env != nil {
		cmd.Env = env
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			return procResult{stdout: out.String(), stderr: errBuf.String() + "\nrun error: " + err.Error(), code: -1}
		}
	}
	return procResult{stdout: out.String(), stderr: errBuf.String(), code: code}
}

func withEnv(base []string, overrides map[string]string) []string {
	upperOverrides := make(map[string]bool, len(overrides))
	for key := range overrides {
		upperOverrides[strings.ToUpper(key)] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		if upperOverrides[strings.ToUpper(key)] {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+overrides[key])
	}
	return out
}

func isolatedGitEnv(t *testing.T) []string {
	t.Helper()
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key = kv[:idx]
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GIT_") ||
			strings.HasPrefix(upper, "GITHUB_") ||
			strings.HasPrefix(upper, "SYSTEM_") ||
			strings.HasPrefix(upper, "PROMPTPACKET_") ||
			upper == "PR_NUMBER" || upper == "PR_RANGE" ||
			upper == "BUILD_REPOSITORY_ID" {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+global,
		"GIT_TERMINAL_PROMPT=0",
	)
	return env
}

func gitResult(t *testing.T, dir string, env []string, args ...string) procResult {
	t.Helper()
	return runProcess("git", dir, env, args...)
}

func gitOK(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	res := gitResult(t, dir, env, args...)
	if res.code != 0 {
		t.Fatalf("git %s failed (exit %d):\nstdout: %s\nstderr: %s", strings.Join(args, " "), res.code, res.stdout, res.stderr)
	}
	return res.stdout
}

func newGitRepo(t *testing.T, env []string) string {
	t.Helper()
	dir := t.TempDir()
	gitOK(t, dir, env, "init", "-q", "-b", "main")
	gitOK(t, dir, env, "config", "user.name", "Test User")
	gitOK(t, dir, env, "config", "user.email", "test@example.com")
	gitOK(t, dir, env, "config", "commit.gpgsign", "false")
	return dir
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func commitFile(t *testing.T, dir string, env []string, message, name, content string) string {
	t.Helper()
	writeFile(t, dir, name, content)
	gitOK(t, dir, env, "add", name)
	gitOK(t, dir, env, "commit", "-q", "-m", message)
	return strings.TrimSpace(gitOK(t, dir, env, "rev-parse", "HEAD"))
}

func TestExampleFilesAndStructure(t *testing.T) {
	ghYAML := readRepoText(t, "examples/github-actions/promptpacket-pr-comment.yml")
	adoYAML := readRepoText(t, "examples/azure-devops/promptpacket-pr-comment.yml")
	ghHelper := readRepoText(t, "examples/github-actions/upsert-pr-comment.py")
	adoHelper := readRepoText(t, "examples/azure-devops/upsert-pr-comment.py")
	examplesReadme := readRepoText(t, "examples/README.md")
	mainReadme := readRepoText(t, "README.md")

	if strings.Contains(ghYAML, "\t") {
		t.Errorf("GitHub example YAML contains tabs")
	}
	if strings.Contains(adoYAML, "\t") {
		t.Errorf("Azure DevOps example YAML contains tabs")
	}

	containsAll(t, "GitHub Actions example YAML", ghYAML, []string{
		"on:",
		"pull_request:",
		"types: [opened, synchronize, reopened]",
		"contents: read",
		"pull-requests: write",
		"fetch-depth: 0",
		"refs/notes/promptpacket",
		"git ls-remote --exit-code origin refs/notes/promptpacket",
		`git fetch --no-tags --force origin "+refs/notes/promptpacket:refs/notes/promptpacket"`,
		"PR_BASE_SHA",
		"PR_HEAD_SHA",
		"git merge-base",
		`range="${base}..${PR_HEAD_SHA}"`,
		`"$bin" extract "$PR_RANGE"`,
		"PROMPTPACKET_VIEW: table",
		`view="${PROMPTPACKET_VIEW:-table}"`,
		"PROMPTPACKET_VIEW must be 'table' or 'list'",
		"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR",
		"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING",
		"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE",
		"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH",
		`"$bin" review-table --table-only --view "$view" "$PR_RANGE"`,
		"upsert-pr-comment.py",
		"--extract-json",
		"--body-file",
		"secrets.GITHUB_TOKEN",
		"python3",
	})
	containsNone(t, "GitHub Actions example YAML", ghYAML, []string{
		"--criteria",
		"--verdict",
		"webhook",
		"pull_request_target",
	})

	containsAll(t, "Azure DevOps example YAML", adoYAML, []string{
		"trigger: none",
		"vmImage: ubuntu-latest",
		"condition: and(succeeded(), eq(variables['Build.Reason'], 'PullRequest'))",
		"checkout: self",
		"fetchDepth: 0",
		"persistCredentials: true",
		"refs/notes/promptpacket",
		"git ls-remote --exit-code origin refs/notes/promptpacket",
		`git fetch --no-tags --force origin "+refs/notes/promptpacket:refs/notes/promptpacket"`,
		"PR_SOURCE_COMMIT_ID",
		"PR_SOURCE_BRANCH",
		"PR_TARGET_BRANCH",
		"git merge-base",
		`range="${base}..${head_sha}"`,
		`"$bin" extract "$PR_RANGE"`,
		"view=\"${PROMPTPACKET_VIEW:-table}\"",
		"PROMPTPACKET_VIEW must be 'table' or 'list'",
		"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR",
		"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING",
		"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE",
		"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH",
		`"$bin" review-table --table-only --view "$view" "$PR_RANGE"`,
		"SYSTEM_ACCESSTOKEN: $(System.AccessToken)",
		"SYSTEM_TEAMFOUNDATIONCOLLECTIONURI",
		"SYSTEM_TEAMPROJECTID",
		"BUILD_REPOSITORY_ID",
		"SYSTEM_PULLREQUEST_PULLREQUESTID",
		"upsert-pr-comment.py",
		"--extract-json",
		"--body-file",
		"python3",
	})
	containsNone(t, "Azure DevOps example YAML", adoYAML, []string{
		"--criteria",
		"--verdict",
		"webhook",
		"AZURE_DEVOPS_EXT_PAT",
		"curl ",
		"${{ secrets.",
		"\n      - name:",
		"  PROMPTPACKET_BIN: promptpacket",
		"PROMPTPACKET_VIEW: table",
	})
	for _, line := range strings.Split(adoYAML, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "pr:") {
			t.Errorf("Azure DevOps example YAML has a YAML pr trigger line: %q", trimmed)
		}
	}

	for label, helper := range map[string]string{
		"GitHub helper":       ghHelper,
		"Azure DevOps helper": adoHelper,
	} {
		containsAll(t, label, helper, []string{
			"<!-- promptpacket-pr-comment -->",
			"No prompt log attached",
			"No prompt entries attached",
			"refs/notes/promptpacket",
			"--extract-json",
			"--body-file",
			"Authorization",
			"Bearer",
			"advisory only",
		})
		containsNone(t, label, helper, []string{
			"import requests",
		})
	}

	examplesNorm := squashSpace(examplesReadme)
	containsAll(t, "examples/README.md", examplesNorm, []string{
		"copy and own",
		"never installs, writes, or manages pipeline files",
		"Checking for example updates",
		"git diff <recorded-upstream-commit>..origin/main -- examples/",
		"No prompt log attached",
		"refs/notes/promptpacket",
		"pull-requests: write",
		"System.AccessToken",
		"Build validation",
		"Manual test checklist",
		"exercised",
		"self-hosted agent",
		"PromptPacket binary",
		"PROMPTPACKET_VIEW",
		"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR",
		"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING",
		"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE",
		"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH",
		"pipeline environment variables",
		"word boundary",
		"label/value blocks",
		"horizontal rule",
	})
	mainNorm := squashSpace(mainReadme)
	containsAll(t, "README.md", mainNorm, []string{
		"Example PR pipelines (copy and own)",
		"Copy-and-own contract",
		"does not install, write or manage pipeline files",
		"Checking for example updates",
		"git diff <recorded-upstream-commit>..origin/main -- examples/",
		"<!-- promptpacket-pr-comment -->",
		"No prompt log attached",
		"examples/README.md",
	})
}

func TestYAMLParsesWithPyYAML(t *testing.T) {
	python := findPython(t)
	if res := runProcess(python, "", nil, "-c", "import yaml"); res.code != 0 {
		t.Skip("PyYAML not available; structural YAML checks still ran")
	}
	gh := filepath.Join(repoRoot(t), "examples", "github-actions", "promptpacket-pr-comment.yml")
	ado := filepath.Join(repoRoot(t), "examples", "azure-devops", "promptpacket-pr-comment.yml")
	script := `import sys
import yaml

gh_path, ado_path = sys.argv[1], sys.argv[2]
with open(gh_path, "r", encoding="utf-8") as handle:
    gh = yaml.safe_load(handle)
with open(ado_path, "r", encoding="utf-8") as handle:
    ado = yaml.safe_load(handle)

if not isinstance(gh, dict) or "jobs" not in gh:
    raise SystemExit("GitHub YAML is not a mapping with jobs")
pr = gh.get("on") if "on" in gh else gh.get(True)
if not isinstance(pr, dict) or "pull_request" not in pr:
    raise SystemExit("GitHub YAML missing pull_request trigger")
if not isinstance(ado, dict) or "jobs" not in ado or "pool" not in ado:
    raise SystemExit("Azure DevOps YAML is not a mapping with pool/jobs")
print("parsed both example YAML files")
`
	scriptPath := writeFile(t, t.TempDir(), "parse_yaml.py", script)
	res := runProcess(python, "", nil, scriptPath, gh, ado)
	if res.code != 0 {
		t.Fatalf("YAML parse failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stdout, "parsed both") {
		t.Errorf("YAML parse output unexpected: %q", res.stdout)
	}
}

func leadingSpaces(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

func collectBlock(lines []string, keyLine int) (string, int) {
	keyIndent := leadingSpaces(lines[keyLine])
	if strings.HasPrefix(strings.TrimSpace(lines[keyLine]), "- ") {
		keyIndent += 2
	}
	var block []string
	j := keyLine + 1
	for ; j < len(lines); j++ {
		if strings.TrimSpace(lines[j]) == "" {
			block = append(block, "")
			continue
		}
		if leadingSpaces(lines[j]) <= keyIndent {
			break
		}
		block = append(block, lines[j])
	}
	minIndent := -1
	for _, line := range block {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if ind := leadingSpaces(line); minIndent < 0 || ind < minIndent {
			minIndent = ind
		}
	}
	dedented := make([]string, len(block))
	for i, line := range block {
		if strings.TrimSpace(line) == "" {
			dedented[i] = ""
		} else if minIndent >= 0 && len(line) >= minIndent {
			dedented[i] = line[minIndent:]
		} else {
			dedented[i] = strings.TrimSpace(line)
		}
	}
	return strings.Join(dedented, "\n"), j - 1
}

func extractAllShellBlocks(yamlText string) []string {
	lines := strings.Split(strings.ReplaceAll(yamlText, "\r\n", "\n"), "\n")
	var blocks []string
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "run: |" || trimmed == "bash: |" || trimmed == "- bash: |" || trimmed == "script: |" {
			block, end := collectBlock(lines, i)
			blocks = append(blocks, block)
			i = end
		}
	}
	return blocks
}

func extractStepBlock(t *testing.T, yamlText, stepName, key string) string {
	t.Helper()
	lines := strings.Split(strings.ReplaceAll(yamlText, "\r\n", "\n"), "\n")
	start := -1
	stepIndent := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "- ") {
			continue
		}
		indent := leadingSpaces(line)
		matched := strings.HasPrefix(trimmed, "- name: "+stepName)
		if !matched && strings.HasPrefix(trimmed, "- bash: |") {
			for j := i + 1; j < len(lines); j++ {
				inner := strings.TrimSpace(lines[j])
				if inner != "" && leadingSpaces(lines[j]) <= indent && strings.HasPrefix(inner, "- ") {
					break
				}
				if inner == "displayName: "+stepName {
					matched = true
					break
				}
			}
		}
		if matched {
			start = i
			stepIndent = indent
			break
		}
	}
	if start < 0 {
		t.Fatalf("step %q not found", stepName)
	}
	if strings.TrimSpace(lines[start]) == "- "+key+": |" {
		block, _ := collectBlock(lines, start)
		return block
	}
	for i := start + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "" && leadingSpaces(lines[i]) <= stepIndent && strings.HasPrefix(trimmed, "- ") {
			break
		}
		if trimmed == key+": |" || trimmed == "- "+key+": |" {
			block, _ := collectBlock(lines, i)
			return block
		}
	}
	t.Fatalf("step %q has no %s: | block", stepName, key)
	return ""
}

func TestInlineShellSyntax(t *testing.T) {
	bash := findBash()
	if bash == "" {
		t.Skip("bash not available; skipping inline shell syntax check")
	}
	cases := []struct {
		name   string
		rel    string
		expect int
	}{
		{"GitHub Actions", "examples/github-actions/promptpacket-pr-comment.yml", 5},
		{"Azure DevOps", "examples/azure-devops/promptpacket-pr-comment.yml", 5},
	}
	for _, tc := range cases {
		blocks := extractAllShellBlocks(readRepoText(t, tc.rel))
		if len(blocks) != tc.expect {
			t.Fatalf("%s: extracted %d shell blocks, want %d", tc.name, len(blocks), tc.expect)
		}
		for i, block := range blocks {
			cmd := exec.Command(bash, "-n")
			cmd.Stdin = strings.NewReader(block)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("%s shell block %d failed bash -n: %v\n%s\n--- block ---\n%s", tc.name, i+1, err, out, block)
			}
		}
	}
}

func TestPythonHelpersParseAndStdlib(t *testing.T) {
	python := findPython(t)
	for _, rel := range []string{
		"examples/github-actions/upsert-pr-comment.py",
		"examples/azure-devops/upsert-pr-comment.py",
	} {
		helperPath := filepath.Join(repoRoot(t), filepath.FromSlash(rel))
		res := runProcess(python, "", nil, "-c",
			"import ast, sys; ast.parse(open(sys.argv[1], encoding='utf-8').read(), filename=sys.argv[1])", helperPath)
		if res.code != 0 {
			t.Errorf("%s failed Python parse: %s", rel, res.stderr)
		}
	}
}

type mockComment struct {
	ID   int
	Body string
}

type githubMock struct {
	mu         sync.Mutex
	comments   []mockComment
	nextID     int
	postCount  int
	patchCount int
	badAuth    bool
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (m *githubMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer test-token" {
		m.badAuth = true
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/issues/42/comments"):
		page := 1
		if v := r.URL.Query().Get("page"); v != "" {
			page, _ = strconv.Atoi(v)
		}
		perPage := 100
		if v := r.URL.Query().Get("per_page"); v != "" {
			if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
				perPage = parsed
			}
		}
		start := (page - 1) * perPage
		if start > len(m.comments) {
			start = len(m.comments)
		}
		end := start + perPage
		if end > len(m.comments) {
			end = len(m.comments)
		}
		out := make([]map[string]any, 0, end-start)
		for _, c := range m.comments[start:end] {
			out = append(out, map[string]any{"id": c.ID, "body": c.Body})
		}
		writeJSON(w, http.StatusOK, out)
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/issues/42/comments"):
		var payload struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.nextID++
		comment := mockComment{ID: m.nextID, Body: payload.Body}
		m.comments = append(m.comments, comment)
		m.postCount++
		writeJSON(w, http.StatusCreated, map[string]any{"id": comment.ID, "body": comment.Body})
	case r.Method == http.MethodPatch && strings.Contains(path, "/issues/comments/"):
		idStr := path[strings.LastIndex(path, "/")+1:]
		id, _ := strconv.Atoi(idStr)
		var payload struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		found := false
		for i := range m.comments {
			if m.comments[i].ID == id {
				m.comments[i].Body = payload.Body
				found = true
				break
			}
		}
		if !found {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		m.patchCount++
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "body": payload.Body})
	default:
		http.Error(w, "unexpected request "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (m *githubMock) snapshot() (comments []mockComment, posts, patches int, badAuth bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mockComment{}, m.comments...), m.postCount, m.patchCount, m.badAuth
}

func runHelper(t *testing.T, python, helper, extractJSON, bodyFile string, env []string) procResult {
	t.Helper()
	res := runProcess(python, "", env, helper, "--extract-json", extractJSON, "--body-file", bodyFile)
	if res.code != 0 {
		t.Fatalf("helper %s failed (exit %d):\nstdout: %s\nstderr: %s", filepath.Base(helper), res.code, res.stdout, res.stderr)
	}
	return res
}

func extractJSONFile(t *testing.T, dir, state string) string {
	t.Helper()
	return writeFile(t, dir, "extract-"+state+".json", fmt.Sprintf(`{"range":"base..head","state":%q,"commits":[],"commitsWithoutNotes":[],"notesFound":0,"warnings":[],"entries":[]}`, state))
}

func TestGitHubHelperUpsertIdempotencyAndMissingNotice(t *testing.T) {
	python := findPython(t)
	helper := filepath.Join(repoRoot(t), "examples", "github-actions", "upsert-pr-comment.py")
	mock := &githubMock{}
	// An unrelated human comment must never be touched or matched.
	mock.comments = append(mock.comments, mockComment{ID: 1, Body: "unrelated human comment"})
	mock.nextID = 1
	server := httptest.NewServer(mock)
	defer server.Close()

	dir := t.TempDir()
	env := withEnv(os.Environ(), map[string]string{
		"GITHUB_REPOSITORY": "example/repo",
		"PR_NUMBER":         "42",
		"GITHUB_TOKEN":      "test-token",
		"GITHUB_API_URL":    server.URL,
		"PYTHONIOENCODING":  "utf-8",
	})
	missingJSON := extractJSONFile(t, dir, "missing")
	presentJSON := extractJSONFile(t, dir, "present")
	emptyJSON := extractJSONFile(t, dir, "empty")
	bodyMissing := writeFile(t, dir, "body-missing.md", "# promptpacket review table\n\nNo prompt/model table: missing prompt log.\n")
	bodyTable := writeFile(t, dir, "body-table.md", "# promptpacket review table\n\n| Conversation (short) | Prompt (redacted, quoted data) | Model |\n| --- | --- | --- |\n| opencode/ses_example_… | \"synthetic example\" | Claude Sonnet 4.5 |\n")
	bodyEmpty := writeFile(t, dir, "body-empty.md", "# promptpacket review table\n\nNo prompt/model table: the prompt log is empty.\n")

	first := runHelper(t, python, helper, missingJSON, bodyMissing, env)
	comments, posts, patches, badAuth := mock.snapshot()
	if badAuth {
		t.Errorf("helper sent wrong Authorization header")
	}
	if posts != 1 || patches != 0 {
		t.Errorf("first run posts/patches = %d/%d, want 1/0", posts, patches)
	}
	if len(comments) != 2 {
		t.Fatalf("comments after first run = %d, want 2 (human + bot): %+v", len(comments), comments)
	}
	if comments[0].Body != "unrelated human comment" {
		t.Errorf("unrelated comment was modified: %q", comments[0].Body)
	}
	firstBody := comments[1].Body
	if !strings.HasPrefix(firstBody, "<!-- promptpacket-pr-comment -->") {
		t.Errorf("created comment missing marker prefix: %q", firstBody)
	}
	containsAll(t, "first GitHub comment", firstBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt log attached**",
		"refs/notes/promptpacket",
		"advisory finding",
		"promptpacket review table",
		"No prompt/model table: missing prompt log.",
		"advisory only",
	})
	if !strings.Contains(first.stdout, "created") {
		t.Errorf("first run stdout = %q, want created action", first.stdout)
	}
	if strings.Contains(first.stdout+first.stderr, "test-token") {
		t.Errorf("helper output leaked the token")
	}

	second := runHelper(t, python, helper, presentJSON, bodyTable, env)
	comments, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 1 {
		t.Errorf("second run posts/patches = %d/%d, want 1/1", posts, patches)
	}
	if len(comments) != 2 {
		t.Fatalf("comments after second run = %d, want 2 (no duplicate)", len(comments))
	}
	if comments[1].ID != 2 {
		t.Errorf("marker comment id changed: %d", comments[1].ID)
	}
	secondBody := comments[1].Body
	containsAll(t, "second GitHub comment", secondBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"| opencode/ses_example_… | \"synthetic example\" | Claude Sonnet 4.5 |",
		"promptpacket review table",
	})
	if strings.Contains(secondBody, "No prompt log attached") {
		t.Errorf("present-log comment still has missing notice:\n%s", secondBody)
	}
	if !strings.Contains(second.stdout, "updated") {
		t.Errorf("second run stdout = %q, want updated action", second.stdout)
	}

	third := runHelper(t, python, helper, emptyJSON, bodyEmpty, env)
	comments, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 2 {
		t.Errorf("third run posts/patches = %d/%d, want 1/2", posts, patches)
	}
	if len(comments) != 2 {
		t.Fatalf("comments after third run = %d, want 2", len(comments))
	}
	thirdBody := comments[1].Body
	containsAll(t, "third GitHub comment", thirdBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt entries attached**",
		"empty prompt log",
	})
	if strings.Contains(thirdBody, "No prompt log attached") {
		t.Errorf("empty-log comment shows missing notice:\n%s", thirdBody)
	}
	if !strings.Contains(third.stdout, "updated") {
		t.Errorf("third run stdout = %q, want updated action", third.stdout)
	}
}

func TestGitHubHelperFindsMarkerOnLaterPage(t *testing.T) {
	python := findPython(t)
	helper := filepath.Join(repoRoot(t), "examples", "github-actions", "upsert-pr-comment.py")
	mock := &githubMock{nextID: 100}
	for i := 1; i <= 100; i++ {
		mock.comments = append(mock.comments, mockComment{ID: i, Body: fmt.Sprintf("unrelated comment %d", i)})
	}
	mock.comments = append(mock.comments, mockComment{ID: 101, Body: "<!-- promptpacket-pr-comment -->\nold body"})
	server := httptest.NewServer(mock)
	defer server.Close()

	dir := t.TempDir()
	env := withEnv(os.Environ(), map[string]string{
		"GITHUB_REPOSITORY": "example/repo",
		"PR_NUMBER":         "42",
		"GITHUB_TOKEN":      "test-token",
		"GITHUB_API_URL":    server.URL,
	})
	presentJSON := extractJSONFile(t, dir, "present")
	body := writeFile(t, dir, "body.md", "# promptpacket review table\n\nnew table body\n")
	res := runHelper(t, python, helper, presentJSON, body, env)
	comments, posts, patches, _ := mock.snapshot()
	if posts != 0 || patches != 1 {
		t.Errorf("paginated update posts/patches = %d/%d, want 0/1", posts, patches)
	}
	if len(comments) != 101 {
		t.Errorf("comments after paginated update = %d, want 101", len(comments))
	}
	if !strings.Contains(comments[100].Body, "new table body") {
		t.Errorf("marker comment on later page was not updated: %q", comments[100].Body)
	}
	if !strings.Contains(res.stdout, "updated") {
		t.Errorf("stdout = %q, want updated", res.stdout)
	}
}

type mockThread struct {
	ID        int
	IsDeleted bool
	Comments  []mockComment
}

type adoMock struct {
	mu              sync.Mutex
	threads         []mockThread
	nextThreadID    int
	nextCommentID   int
	postCount       int
	patchCount      int
	badAuth         bool
	paginateThreads bool
}

func (m *adoMock) threadJSON(thread mockThread) map[string]any {
	comments := make([]map[string]any, 0, len(thread.Comments))
	for _, c := range thread.Comments {
		comments = append(comments, map[string]any{
			"id":        c.ID,
			"content":   c.Body,
			"isDeleted": false,
		})
	}
	return map[string]any{
		"id":        thread.ID,
		"isDeleted": thread.IsDeleted,
		"comments":  comments,
	}
}

func (m *adoMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer test-token" {
		m.badAuth = true
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	base := "/proj/_apis/git/repositories/repo-id/pullRequests/7/threads"
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == base:
		if m.paginateThreads && len(m.threads) > 1 {
			token := r.URL.Query().Get("continuationToken")
			if token == "" {
				writeJSON(w, http.StatusOK, map[string]any{
					"value":             []map[string]any{m.threadJSON(m.threads[0])},
					"count":             1,
					"continuationToken": "next-page",
				})
				return
			}
			out := make([]map[string]any, 0, len(m.threads)-1)
			for _, th := range m.threads[1:] {
				out = append(out, m.threadJSON(th))
			}
			writeJSON(w, http.StatusOK, map[string]any{"value": out, "count": len(out)})
			return
		}
		out := make([]map[string]any, 0, len(m.threads))
		for _, th := range m.threads {
			out = append(out, m.threadJSON(th))
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": out, "count": len(out)})
	case r.Method == http.MethodPost && path == base:
		var payload struct {
			Comments []struct {
				ParentCommentID int    `json:"parentCommentId"`
				Content         string `json:"content"`
				CommentType     int    `json:"commentType"`
			} `json:"comments"`
			Status int `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Comments) != 1 {
			http.Error(w, "bad thread payload", http.StatusBadRequest)
			return
		}
		m.nextThreadID++
		m.nextCommentID++
		thread := mockThread{
			ID:       m.nextThreadID,
			Comments: []mockComment{{ID: m.nextCommentID, Body: payload.Comments[0].Content}},
		}
		m.threads = append(m.threads, thread)
		m.postCount++
		writeJSON(w, http.StatusOK, m.threadJSON(thread))
	case r.Method == http.MethodPatch && strings.HasPrefix(path, base+"/") &&
		strings.Contains(path, "/comments/"):
		rest := strings.TrimPrefix(path, base+"/")
		parts := strings.Split(rest, "/")
		if len(parts) != 3 || parts[1] != "comments" {
			http.Error(w, "unexpected PATCH path "+path, http.StatusNotFound)
			return
		}
		threadID, _ := strconv.Atoi(parts[0])
		commentID, _ := strconv.Atoi(parts[2])
		var payload struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		found := false
		for ti := range m.threads {
			if m.threads[ti].ID != threadID {
				continue
			}
			for ci := range m.threads[ti].Comments {
				if m.threads[ti].Comments[ci].ID == commentID {
					m.threads[ti].Comments[ci].Body = payload.Content
					found = true
				}
			}
		}
		if !found {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		m.patchCount++
		writeJSON(w, http.StatusOK, map[string]any{"id": commentID, "content": payload.Content})
	default:
		http.Error(w, "unexpected request "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (m *adoMock) snapshot() (threads []mockThread, posts, patches int, badAuth bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	threads = make([]mockThread, 0, len(m.threads))
	for _, th := range m.threads {
		copied := th
		copied.Comments = append([]mockComment{}, th.Comments...)
		threads = append(threads, copied)
	}
	return threads, m.postCount, m.patchCount, m.badAuth
}

func adoEnv(t *testing.T, serverURL string) []string {
	t.Helper()
	return withEnv(os.Environ(), map[string]string{
		"SYSTEM_TEAMFOUNDATIONCOLLECTIONURI": serverURL + "/",
		"SYSTEM_TEAMPROJECTID":               "proj",
		"BUILD_REPOSITORY_ID":                "repo-id",
		"SYSTEM_PULLREQUEST_PULLREQUESTID":   "7",
		"SYSTEM_ACCESSTOKEN":                 "test-token",
		"PYTHONIOENCODING":                   "utf-8",
	})
}

func TestAzureDevOpsHelperUpsertIdempotencyAndMissingNotice(t *testing.T) {
	python := findPython(t)
	helper := filepath.Join(repoRoot(t), "examples", "azure-devops", "upsert-pr-comment.py")
	mock := &adoMock{nextThreadID: 10, nextCommentID: 50}
	mock.threads = append(mock.threads, mockThread{
		ID:       1,
		Comments: []mockComment{{ID: 1, Body: "unrelated human comment"}},
	})
	server := httptest.NewServer(mock)
	defer server.Close()

	dir := t.TempDir()
	env := adoEnv(t, server.URL)
	missingJSON := extractJSONFile(t, dir, "missing")
	presentJSON := extractJSONFile(t, dir, "present")
	emptyJSON := extractJSONFile(t, dir, "empty")
	bodyMissing := writeFile(t, dir, "body-missing.md", "# promptpacket review table\n\nNo prompt/model table: missing prompt log.\n")
	bodyTable := writeFile(t, dir, "body-table.md", "# promptpacket review table\n\n| Conversation (short) | Prompt (redacted, quoted data) | Model |\n| --- | --- | --- |\n| opencode/ses_example_… | \"synthetic example\" | Claude Sonnet 4.5 |\n")
	bodyEmpty := writeFile(t, dir, "body-empty.md", "# promptpacket review table\n\nNo prompt/model table: the prompt log is empty.\n")

	first := runHelper(t, python, helper, missingJSON, bodyMissing, env)
	threads, posts, patches, badAuth := mock.snapshot()
	if badAuth {
		t.Errorf("helper sent wrong Authorization header")
	}
	if posts != 1 || patches != 0 {
		t.Errorf("first run posts/patches = %d/%d, want 1/0", posts, patches)
	}
	if len(threads) != 2 {
		t.Fatalf("threads after first run = %d, want 2 (human + bot): %+v", len(threads), threads)
	}
	if threads[0].Comments[0].Body != "unrelated human comment" {
		t.Errorf("unrelated comment was modified: %q", threads[0].Comments[0].Body)
	}
	firstBody := threads[1].Comments[0].Body
	if !strings.HasPrefix(firstBody, "<!-- promptpacket-pr-comment -->") {
		t.Errorf("created comment missing marker prefix: %q", firstBody)
	}
	containsAll(t, "first ADO comment", firstBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt log attached**",
		"refs/notes/promptpacket",
		"advisory finding",
		"promptpacket review table",
		"No prompt/model table: missing prompt log.",
		"advisory only",
	})
	if !strings.Contains(first.stdout, "created") {
		t.Errorf("first run stdout = %q, want created action", first.stdout)
	}
	if strings.Contains(first.stdout+first.stderr, "test-token") {
		t.Errorf("helper output leaked the token")
	}

	second := runHelper(t, python, helper, presentJSON, bodyTable, env)
	threads, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 1 {
		t.Errorf("second run posts/patches = %d/%d, want 1/1", posts, patches)
	}
	if len(threads) != 2 {
		t.Fatalf("threads after second run = %d, want 2 (no duplicate)", len(threads))
	}
	if threads[1].ID != 11 {
		t.Errorf("marker thread changed: %d", threads[1].ID)
	}
	secondBody := threads[1].Comments[0].Body
	containsAll(t, "second ADO comment", secondBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"| opencode/ses_example_… | \"synthetic example\" | Claude Sonnet 4.5 |",
		"promptpacket review table",
	})
	if strings.Contains(secondBody, "No prompt log attached") {
		t.Errorf("present-log comment still has missing notice:\n%s", secondBody)
	}
	if !strings.Contains(second.stdout, "updated") {
		t.Errorf("second run stdout = %q, want updated action", second.stdout)
	}

	third := runHelper(t, python, helper, emptyJSON, bodyEmpty, env)
	threads, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 2 {
		t.Errorf("third run posts/patches = %d/%d, want 1/2", posts, patches)
	}
	if len(threads) != 2 {
		t.Fatalf("threads after third run = %d, want 2", len(threads))
	}
	thirdBody := threads[1].Comments[0].Body
	containsAll(t, "third ADO comment", thirdBody, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt entries attached**",
		"empty prompt log",
	})
	if strings.Contains(thirdBody, "No prompt log attached") {
		t.Errorf("empty-log comment shows missing notice:\n%s", thirdBody)
	}
	if !strings.Contains(third.stdout, "updated") {
		t.Errorf("third run stdout = %q, want updated action", third.stdout)
	}
}

func TestAzureDevOpsHelperFollowsContinuationToken(t *testing.T) {
	python := findPython(t)
	helper := filepath.Join(repoRoot(t), "examples", "azure-devops", "upsert-pr-comment.py")
	mock := &adoMock{nextThreadID: 20, nextCommentID: 80, paginateThreads: true}
	mock.threads = append(mock.threads,
		mockThread{ID: 1, Comments: []mockComment{{ID: 1, Body: "unrelated comment"}}},
		mockThread{ID: 2, Comments: []mockComment{{ID: 2, Body: "<!-- promptpacket-pr-comment -->\nold body"}}},
	)
	server := httptest.NewServer(mock)
	defer server.Close()

	dir := t.TempDir()
	presentJSON := extractJSONFile(t, dir, "present")
	body := writeFile(t, dir, "body.md", "# promptpacket review table\n\nnew table body\n")
	res := runHelper(t, python, helper, presentJSON, body, adoEnv(t, server.URL))
	threads, posts, patches, _ := mock.snapshot()
	if posts != 0 || patches != 1 {
		t.Errorf("paginated ADO update posts/patches = %d/%d, want 0/1", posts, patches)
	}
	if len(threads) != 2 || !strings.Contains(threads[1].Comments[0].Body, "new table body") {
		t.Errorf("marker thread on later page was not updated: %+v", threads)
	}
	if !strings.Contains(res.stdout, "updated") {
		t.Errorf("stdout = %q, want updated", res.stdout)
	}
}

func TestExamplePipelineRenderingWithRealLog(t *testing.T) {
	python := findPython(t)
	env := isolatedGitEnv(t)
	repo := newGitRepo(t, env)
	base := commitFile(t, repo, env, "Base commit", "base.txt", "base\n")
	feature := commitFile(t, repo, env, "Feature commit", "feature.txt", "feature\n")

	entry := logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       "entry-example-1",
		Conversation:  logschema.Conversation{Source: "opencode", ID: "ses_example_1234567890"},
		Sequence:      1,
		Timestamp:     "2026-12-26T00:00:00Z",
		Prompt:        "Use the synthetic example prompt with [REDACTED:api-key] | keep table intact",
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-example"},
	}
	noteBody, err := logschema.EncodeContainer([]logschema.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	notePath := writeFile(t, repo, "note.json", string(noteBody))
	gitOK(t, repo, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", notePath, feature)

	rangeSpec := base + ".." + feature
	extractRes := runProcess(exampleBinary, repo, env, "extract", rangeSpec)
	if extractRes.code != 0 {
		t.Fatalf("extract failed (exit %d): %s", extractRes.code, extractRes.stderr)
	}
	var extracted struct {
		State      string `json:"state"`
		NotesFound int    `json:"notesFound"`
	}
	if err := json.Unmarshal([]byte(extractRes.stdout), &extracted); err != nil {
		t.Fatalf("extract JSON: %v\n%s", err, extractRes.stdout)
	}
	if extracted.State != "present" || extracted.NotesFound != 1 {
		t.Errorf("extract state/notesFound = %q/%d, want present/1", extracted.State, extracted.NotesFound)
	}

	tableRes := runProcess(exampleBinary, repo, env, "review-table", "--table-only", rangeSpec)
	if tableRes.code != 0 {
		t.Fatalf("review-table --table-only failed (exit %d): %s", tableRes.code, tableRes.stderr)
	}
	table := tableRes.stdout
	containsAll(t, "review-table present output", table, []string{
		"Log state: **present** — 1 entries across 1 conversation(s)",
		"| Conversation (short) | Prompt (redacted, quoted data) | Model |",
		"| opencode/ses_example_… |",
		`"Use the synthetic example prompt with \[REDACTED:api-key\] \| keep table intact"`,
		"| Claude Sonnet 4.5 |",
	})
	containsNone(t, "review-table present output", table, []string{
		"Acceptance criteria",
		"## Findings",
		"## Verdict",
		"No verdict",
		"Verdict: **",
		"Advisory only",
	})

	listRes := runProcess(exampleBinary, repo, env, "review-table", "--table-only", "--view", "list", rangeSpec)
	if listRes.code != 0 {
		t.Fatalf("review-table --table-only --view list failed (exit %d): %s", listRes.code, listRes.stderr)
	}
	containsAll(t, "review-table list output", listRes.stdout, []string{
		"Log state: **present** — 1 entries across 1 conversation(s)",
		"## Prompt/model list",
		"**Conversation (short):** opencode/ses_example_…",
		`**Prompt (redacted, quoted data):** "Use the synthetic example prompt with \[REDACTED:api-key\] \| keep table intact"`,
		"**Model:** Claude Sonnet 4.5",
	})
	containsNone(t, "review-table list output", listRes.stdout, []string{
		"Acceptance criteria",
		"## Findings",
		"## Verdict",
		"No verdict",
		"Advisory only",
		"## Prompt/model table",
		"| Conversation (short) |",
		"\n---\n",
	})

	// Feed the real CLI output into the helper against a mock API.
	mock := &githubMock{}
	server := httptest.NewServer(mock)
	defer server.Close()
	dir := t.TempDir()
	extractPath := writeFile(t, dir, "extract-present.json", extractRes.stdout)
	bodyPath := writeFile(t, dir, "body-present.md", table)
	helper := filepath.Join(repoRoot(t), "examples", "github-actions", "upsert-pr-comment.py")
	helperEnv := withEnv(os.Environ(), map[string]string{
		"GITHUB_REPOSITORY": "example/repo",
		"PR_NUMBER":         "42",
		"GITHUB_TOKEN":      "test-token",
		"GITHUB_API_URL":    server.URL,
		"PYTHONIOENCODING":  "utf-8",
	})
	runHelper(t, python, helper, extractPath, bodyPath, helperEnv)
	comments, posts, patches, _ := mock.snapshot()
	if posts != 1 || patches != 0 || len(comments) != 1 {
		t.Fatalf("present-log helper run posts/patches/comments = %d/%d/%d, want 1/0/1", posts, patches, len(comments))
	}
	posted := comments[0].Body
	containsAll(t, "posted present comment", posted, []string{
		"<!-- promptpacket-pr-comment -->",
		"| opencode/ses_example_… |",
		"| Claude Sonnet 4.5 |",
	})
	containsNone(t, "posted present comment", posted, []string{
		"Acceptance criteria",
		"## Findings",
		"## Verdict",
		"No verdict",
	})
	if strings.Contains(posted, "No prompt log attached") {
		t.Errorf("present comment contains missing notice:\n%s", posted)
	}

	// Missing-log range: explicit extract state, review-table output and notice.
	missingExtract := runProcess(exampleBinary, repo, env, "extract", base)
	if missingExtract.code != 0 {
		t.Fatalf("extract missing failed (exit %d): %s", missingExtract.code, missingExtract.stderr)
	}
	var missingState struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(missingExtract.stdout), &missingState); err != nil {
		t.Fatalf("missing extract JSON: %v\n%s", err, missingExtract.stdout)
	}
	if missingState.State != "missing" {
		t.Errorf("extract state for base commit = %q, want missing", missingState.State)
	}
	missingTable := runProcess(exampleBinary, repo, env, "review-table", "--table-only", base)
	if missingTable.code != 0 {
		t.Fatalf("review-table missing failed (exit %d): %s", missingTable.code, missingTable.stderr)
	}
	containsAll(t, "review-table missing output", missingTable.stdout, []string{
		"Log state: **missing**",
		"No prompt/model table: missing prompt log",
	})
	containsNone(t, "review-table missing output", missingTable.stdout, []string{
		"Acceptance criteria",
		"## Findings",
		"## Verdict",
		"No verdict",
	})
	missingExtractPath := writeFile(t, dir, "extract-missing.json", missingExtract.stdout)
	missingBodyPath := writeFile(t, dir, "body-missing.md", missingTable.stdout)
	runHelper(t, python, helper, missingExtractPath, missingBodyPath, helperEnv)
	comments, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 1 || len(comments) != 1 {
		t.Fatalf("missing-log helper run posts/patches/comments = %d/%d/%d, want 1/1/1", posts, patches, len(comments))
	}
	missingPosted := comments[0].Body
	containsAll(t, "posted missing-log comment", missingPosted, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt log attached**",
		"Log state: **missing**",
		"No prompt/model table: missing prompt log",
	})

	// Empty-log range: distinct explicit notice, same comment updated in place.
	emptyCommit := commitFile(t, repo, env, "Empty note commit", "empty.txt", "empty\n")
	gitOK(t, repo, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-m", `{"entries":[]}`, emptyCommit)
	emptyExtract := runProcess(exampleBinary, repo, env, "extract", emptyCommit)
	if emptyExtract.code != 0 {
		t.Fatalf("extract empty failed (exit %d): %s", emptyExtract.code, emptyExtract.stderr)
	}
	emptyTable := runProcess(exampleBinary, repo, env, "review-table", "--table-only", emptyCommit)
	if emptyTable.code != 0 {
		t.Fatalf("review-table empty failed (exit %d): %s", emptyTable.code, emptyTable.stderr)
	}
	containsAll(t, "review-table empty output", emptyTable.stdout, []string{
		"Log state: **empty**",
		"No prompt/model table: the prompt log is empty",
	})
	containsNone(t, "review-table empty output", emptyTable.stdout, []string{
		"Acceptance criteria",
		"## Findings",
		"## Verdict",
		"No verdict",
	})
	emptyExtractPath := writeFile(t, dir, "extract-empty.json", emptyExtract.stdout)
	emptyBodyPath := writeFile(t, dir, "body-empty.md", emptyTable.stdout)
	runHelper(t, python, helper, emptyExtractPath, emptyBodyPath, helperEnv)
	comments, posts, patches, _ = mock.snapshot()
	if posts != 1 || patches != 2 || len(comments) != 1 {
		t.Fatalf("empty-log helper run posts/patches/comments = %d/%d/%d, want 1/2/1", posts, patches, len(comments))
	}
	emptyPosted := comments[0].Body
	containsAll(t, "posted empty-log comment", emptyPosted, []string{
		"<!-- promptpacket-pr-comment -->",
		"**No prompt entries attached**",
		"empty prompt log",
		"Log state: **empty**",
	})
	if strings.Contains(emptyPosted, "No prompt log attached") {
		t.Errorf("empty-log comment contains missing notice:\n%s", emptyPosted)
	}
}

func TestExampleRenderStepsSelectViewAndRejectInvalid(t *testing.T) {
	bash := findBash()
	if bash == "" {
		t.Skip("bash not available; skipping shell step execution tests")
	}
	ghYAML := readRepoText(t, "examples/github-actions/promptpacket-pr-comment.yml")
	adoYAML := readRepoText(t, "examples/azure-devops/promptpacket-pr-comment.yml")
	blocks := []struct {
		name   string
		script string
	}{
		{"GitHub Actions", extractStepBlock(t, ghYAML, "Render prompt/model review section", "run")},
		{"Azure DevOps", extractStepBlock(t, adoYAML, "Render prompt/model review section", "bash")},
	}

	env := isolatedGitEnv(t)
	repo := newGitRepo(t, env)
	base := commitFile(t, repo, env, "Base commit", "base.txt", "base\n")
	feature := commitFile(t, repo, env, "Feature commit", "feature.txt", "feature\n")
	entry := logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       "entry-render-view-1",
		Conversation:  logschema.Conversation{Source: "opencode", ID: "ses_example_1234567890"},
		Sequence:      1,
		Timestamp:     "2026-12-26T00:00:00Z",
		Prompt:        "Use the synthetic example prompt with [REDACTED:api-key] | keep section intact",
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5-example"},
	}
	noteBody, err := logschema.EncodeContainer([]logschema.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	notePath := writeFile(t, repo, "note.json", string(noteBody))
	gitOK(t, repo, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", notePath, feature)
	rangeSpec := base + ".." + feature

	for _, b := range blocks {
		t.Run(b.name+" list view", func(t *testing.T) {
			work := filepath.ToSlash(t.TempDir())
			stepEnv := withEnv(env, map[string]string{
				"PROMPTPACKET_BIN":  filepath.ToSlash(exampleBinary),
				"PR_RANGE":          rangeSpec,
				"GITHUB_ENV":        filepath.ToSlash(filepath.Join(t.TempDir(), "github-env")),
				"WORK_DIR":          work + "/promptpacket-pr-comment",
				"RUNNER_TEMP":       work,
				"PROMPTPACKET_VIEW": "list",
			})
			res := runProcess(bash, repo, stepEnv, "-c", b.script)
			if res.code != 0 {
				t.Fatalf("render step (list) failed (exit %d):\nstdout: %s\nstderr: %s\n--- script ---\n%s", res.code, res.stdout, res.stderr, b.script)
			}
			data, err := os.ReadFile(filepath.Join(work, "promptpacket-pr-comment", "body.md"))
			if err != nil {
				t.Fatalf("render step did not write body.md: %v", err)
			}
			text := string(data)
			containsAll(t, "render step list body", text, []string{
				"## Prompt/model list",
				"**Conversation (short):** opencode/ses_example_…",
				"**Model:** Claude Sonnet 4.5",
			})
			containsNone(t, "render step list body", text, []string{
				"## Prompt/model table", "Acceptance criteria", "## Findings", "## Verdict",
			})
		})
		t.Run(b.name+" default table view", func(t *testing.T) {
			work := filepath.ToSlash(t.TempDir())
			stepEnv := withEnv(env, map[string]string{
				"PROMPTPACKET_BIN": filepath.ToSlash(exampleBinary),
				"PR_RANGE":         rangeSpec,
				"GITHUB_ENV":       filepath.ToSlash(filepath.Join(t.TempDir(), "github-env")),
				"WORK_DIR":         work + "/promptpacket-pr-comment",
				"RUNNER_TEMP":      work,
			})
			res := runProcess(bash, repo, stepEnv, "-c", b.script)
			if res.code != 0 {
				t.Fatalf("render step (default) failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
			}
			data, err := os.ReadFile(filepath.Join(work, "promptpacket-pr-comment", "body.md"))
			if err != nil {
				t.Fatalf("render step did not write body.md: %v", err)
			}
			text := string(data)
			containsAll(t, "render step default body", text, []string{
				"## Prompt/model table",
				"| Conversation (short) | Prompt (redacted, quoted data) | Model |",
			})
			containsNone(t, "render step default body", text, []string{"## Prompt/model list"})
		})
		t.Run(b.name+" invalid view fails loudly", func(t *testing.T) {
			work := filepath.ToSlash(t.TempDir())
			stepEnv := withEnv(env, map[string]string{
				"PROMPTPACKET_BIN":  filepath.ToSlash(exampleBinary),
				"PR_RANGE":          rangeSpec,
				"GITHUB_ENV":        filepath.ToSlash(filepath.Join(t.TempDir(), "github-env")),
				"WORK_DIR":          work + "/promptpacket-pr-comment",
				"RUNNER_TEMP":       work,
				"PROMPTPACKET_VIEW": "cards",
			})
			res := runProcess(bash, repo, stepEnv, "-c", b.script)
			if res.code == 0 {
				t.Fatalf("render step accepted invalid PROMPTPACKET_VIEW; stdout: %s", res.stdout)
			}
			if !strings.Contains(res.stdout+res.stderr, "PROMPTPACKET_VIEW must be 'table' or 'list'") {
				t.Errorf("invalid view output unexpected: stdout %q stderr %q", res.stdout, res.stderr)
			}
			if _, err := os.Stat(filepath.Join(work, "promptpacket-pr-comment", "body.md")); !os.IsNotExist(err) {
				t.Errorf("invalid view still wrote body.md (err=%v)", err)
			}
		})
	}
}

func TestExampleFetchNotesStepAgainstRealRemote(t *testing.T) {
	bash := findBash()
	if bash == "" {
		t.Skip("bash not available; skipping shell step execution tests")
	}
	ghYAML := readRepoText(t, "examples/github-actions/promptpacket-pr-comment.yml")
	adoYAML := readRepoText(t, "examples/azure-devops/promptpacket-pr-comment.yml")
	blocks := []struct {
		name   string
		script string
	}{
		{"GitHub Actions", extractStepBlock(t, ghYAML, "Fetch promptpacket notes ref explicitly", "run")},
		{"Azure DevOps", extractStepBlock(t, adoYAML, "Fetch promptpacket notes ref explicitly", "bash")},
	}

	env := isolatedGitEnv(t)
	work := t.TempDir()
	source := newGitRepo(t, env)
	base := commitFile(t, source, env, "Base commit", "base.txt", "base\n")
	head := commitFile(t, source, env, "Feature commit", "feature.txt", "feature\n")
	noteBody := `{"entries":[{"schemaVersion":"promptpacket-log/0.1"}]}`
	notePath := writeFile(t, source, "note.json", noteBody)
	gitOK(t, source, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", notePath, head)

	bareWithNotes := filepath.Join(work, "remote-with-notes.git")
	gitOK(t, work, env, "init", "-q", "--bare", bareWithNotes)
	gitOK(t, source, env, "push", "-q", bareWithNotes, "main")
	gitOK(t, source, env, "push", "-q", bareWithNotes, "refs/notes/promptpacket:refs/notes/promptpacket")

	bareNoNotes := filepath.Join(work, "remote-no-notes.git")
	gitOK(t, work, env, "init", "-q", "--bare", bareNoNotes)
	gitOK(t, source, env, "push", "-q", bareNoNotes, "main")

	clone := func(name, bare string) string {
		dir := filepath.Join(work, name)
		gitOK(t, work, env, "clone", "-q", bare, dir)
		gitOK(t, dir, env, "config", "user.name", "Test User")
		gitOK(t, dir, env, "config", "user.email", "test@example.com")
		return dir
	}

	for _, b := range blocks {
		t.Run(b.name+" fetches existing notes ref", func(t *testing.T) {
			repo := clone("clone-with-notes-"+strings.ReplaceAll(b.name, " ", "-"), bareWithNotes)
			if res := gitResult(t, repo, env, "rev-parse", "--verify", "refs/notes/promptpacket"); res.code == 0 {
				t.Fatalf("fresh clone unexpectedly has notes ref before explicit fetch")
			}
			res := runProcess(bash, repo, env, "-c", b.script)
			if res.code != 0 {
				t.Fatalf("fetch step failed (exit %d):\nstdout: %s\nstderr: %s\n--- script ---\n%s", res.code, res.stdout, res.stderr, b.script)
			}
			if !strings.Contains(res.stdout, "Fetched refs/notes/promptpacket") {
				t.Errorf("fetch step output missing fetched notice: %q", res.stdout)
			}
			if out := gitOK(t, repo, env, "rev-parse", "--verify", "refs/notes/promptpacket"); strings.TrimSpace(out) == "" {
				t.Errorf("notes ref missing after fetch step")
			}
			if out := gitOK(t, repo, env, "notes", "--ref", "refs/notes/promptpacket", "show", head); !strings.Contains(out, "promptpacket-log/0.1") {
				t.Errorf("note for head not fetched: %q", out)
			}
			extract := runProcess(exampleBinary, repo, env, "extract", base+".."+head)
			if extract.code != 0 || !strings.Contains(extract.stdout, `"state": "present"`) {
				t.Errorf("extract after fetch = code %d stdout %q stderr %q", extract.code, extract.stdout, extract.stderr)
			}
		})
		t.Run(b.name+" tolerates absent notes ref", func(t *testing.T) {
			repo := clone("clone-no-notes-"+strings.ReplaceAll(b.name, " ", "-"), bareNoNotes)
			res := runProcess(bash, repo, env, "-c", b.script)
			if res.code != 0 {
				t.Fatalf("fetch step failed with no remote notes ref (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
			}
			if !strings.Contains(res.stdout, "No refs/notes/promptpacket ref on origin yet") {
				t.Errorf("absent-notes output missing notice: %q", res.stdout)
			}
			extract := runProcess(exampleBinary, repo, env, "extract", base+".."+head)
			if extract.code != 0 || !strings.Contains(extract.stdout, `"state": "missing"`) {
				t.Errorf("extract without notes = code %d stdout %q stderr %q", extract.code, extract.stdout, extract.stderr)
			}
		})
	}
}

func TestExampleRangeStepsAreDeterministic(t *testing.T) {
	bash := findBash()
	if bash == "" {
		t.Skip("bash not available; skipping shell step execution tests")
	}
	ghYAML := readRepoText(t, "examples/github-actions/promptpacket-pr-comment.yml")
	adoYAML := readRepoText(t, "examples/azure-devops/promptpacket-pr-comment.yml")
	ghBlock := extractStepBlock(t, ghYAML, "Compute PR commit range deterministically", "run")
	adoBlock := extractStepBlock(t, adoYAML, "Compute PR commit range deterministically", "bash")

	env := isolatedGitEnv(t)
	work := t.TempDir()
	source := newGitRepo(t, env)
	base := commitFile(t, source, env, "Base commit", "base.txt", "base\n")
	gitOK(t, source, env, "checkout", "-q", "-b", "feature")
	commitFile(t, source, env, "Feature commit 1", "feature1.txt", "one\n")
	head := commitFile(t, source, env, "Feature commit 2", "feature2.txt", "two\n")

	bare := filepath.Join(work, "remote.git")
	gitOK(t, work, env, "init", "-q", "--bare", bare)
	gitOK(t, source, env, "push", "-q", bare, "main", "feature")
	repo := filepath.Join(work, "clone")
	gitOK(t, work, env, "clone", "-q", bare, repo)
	gitOK(t, repo, env, "config", "user.name", "Test User")
	gitOK(t, repo, env, "config", "user.email", "test@example.com")

	t.Run("GitHub Actions range", func(t *testing.T) {
		githubEnvFile := filepath.Join(work, "github-env")
		stepEnv := withEnv(env, map[string]string{
			"PR_BASE_SHA": base,
			"PR_HEAD_SHA": head,
			"GITHUB_ENV":  githubEnvFile,
		})
		res := runProcess(bash, repo, stepEnv, "-c", ghBlock)
		if res.code != 0 {
			t.Fatalf("GitHub range step failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
		}
		wantRange := base + ".." + head
		envData, err := os.ReadFile(githubEnvFile)
		if err != nil {
			t.Fatalf("GITHUB_ENV not written: %v", err)
		}
		if !strings.Contains(string(envData), "PR_RANGE="+wantRange) {
			t.Errorf("GITHUB_ENV = %q, want PR_RANGE=%s", string(envData), wantRange)
		}
		if !strings.Contains(res.stdout, "PR commit range: "+wantRange) {
			t.Errorf("stdout missing range notice: %q", res.stdout)
		}
	})

	t.Run("Azure DevOps range", func(t *testing.T) {
		stepEnv := withEnv(env, map[string]string{
			"PR_SOURCE_COMMIT_ID": head,
			"PR_SOURCE_BRANCH":    "refs/heads/feature",
			"PR_TARGET_BRANCH":    "refs/heads/main",
		})
		res := runProcess(bash, repo, stepEnv, "-c", adoBlock)
		if res.code != 0 {
			t.Fatalf("ADO range step failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
		}
		wantRange := base + ".." + head
		if !strings.Contains(res.stdout, "PR commit range: "+wantRange) {
			t.Errorf("stdout missing range notice: %q", res.stdout)
		}
		wantVar := "##vso[task.setvariable variable=PROMPTPACKET_PR_RANGE]" + wantRange
		if !strings.Contains(res.stdout, wantVar) {
			t.Errorf("stdout missing task variable line %q: %q", wantVar, res.stdout)
		}
	})

	t.Run("Azure DevOps range rejects missing PR variables", func(t *testing.T) {
		stepEnv := withEnv(env, map[string]string{
			"PR_SOURCE_COMMIT_ID": "$(System.PullRequest.SourceCommitId)",
			"PR_SOURCE_BRANCH":    "$(System.PullRequest.SourceBranch)",
			"PR_TARGET_BRANCH":    "$(System.PullRequest.TargetBranch)",
		})
		res := runProcess(bash, repo, stepEnv, "-c", adoBlock)
		if res.code == 0 {
			t.Errorf("ADO range step succeeded without PR variables; stdout: %q", res.stdout)
		}
		if !strings.Contains(res.stdout, "System.PullRequest variables are not available") {
			t.Errorf("ADO range error message unexpected: %q", res.stdout)
		}
	})
}

func TestInitDoesNotInstallPipelines(t *testing.T) {
	env := isolatedGitEnv(t)
	repo := newGitRepo(t, env)
	commitFile(t, repo, env, "Base commit", "base.txt", "base\n")
	res := runProcess(exampleBinary, repo, env, "init", "--no-review-skill", "--accept-public-repo", filepath.Base(repo))
	if res.code != 0 {
		t.Fatalf("init failed (exit %d): %s", res.code, res.stderr)
	}
	for _, rel := range []string{
		".github/workflows/promptpacket-pr-comment.yml",
		".github/promptpacket/upsert-pr-comment.py",
		"azure-pipelines/promptpacket-pr-comment.yml",
		"azure-pipelines/upsert-pr-comment.py",
	} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err == nil {
			t.Errorf("init created pipeline file %s", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".github", "workflows")); err == nil {
		t.Errorf("init created .github/workflows")
	}
	cfg, err := os.ReadFile(filepath.Join(repo, ".promptpacket.json"))
	if err != nil {
		t.Fatalf("init did not write .promptpacket.json: %v", err)
	}
	if !strings.Contains(string(cfg), `"reviewSkill": false`) {
		t.Errorf(".promptpacket.json = %s, want reviewSkill false", cfg)
	}
}
