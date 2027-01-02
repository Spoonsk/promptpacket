package canary_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

var canaryBinary string

func TestMain(m *testing.M) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "canary: getwd: %v\n", err)
		os.Exit(1)
	}
	root, err := findRepoRoot(cwd)
	if err != nil {
		fmt.Fprintf(os.Stderr, "canary: locate repository root: %v\n", err)
		os.Exit(1)
	}
	tmp, err := os.MkdirTemp("", "promptpacket-canary-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "canary: temp dir: %v\n", err)
		os.Exit(1)
	}
	binName := "promptpacket"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	canaryBinary = filepath.Join(tmp, binName)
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
	build := exec.Command(goBin, "build", "-o", canaryBinary, "./cmd/promptpacket")
	build.Dir = root
	if out, berr := build.CombinedOutput(); berr != nil {
		fmt.Fprintf(os.Stderr, "canary: go build failed: %v\n%s\n", berr, out)
		os.RemoveAll(tmp)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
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
	t.Skip("python3/python not available; skipping Python-backed canary script tests")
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
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}

func isolatedEnv(t *testing.T) []string {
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
			strings.HasPrefix(upper, "GH_") ||
			strings.HasPrefix(upper, "GITHUB_") ||
			strings.HasPrefix(upper, "AZURE_") ||
			strings.HasPrefix(upper, "SYSTEM_") ||
			strings.HasPrefix(upper, "BUILD_") ||
			strings.HasPrefix(upper, "PR_") ||
			strings.HasPrefix(upper, "PROMPTPACKET_") {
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

func newRunEnv(t *testing.T) (string, []string) {
	t.Helper()
	runTemp := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(runTemp, 0o755); err != nil {
		t.Fatal(err)
	}
	env := withEnv(isolatedEnv(t), map[string]string{
		"TEMP":             runTemp,
		"TMP":              runTemp,
		"TMPDIR":           runTemp,
		"PYTHONIOENCODING": "utf-8",
	})
	return runTemp, env
}

func assertTempClean(t *testing.T, runTemp string) {
	t.Helper()
	entries, err := os.ReadDir(runTemp)
	if err != nil {
		t.Fatalf("read temp dir: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("canary left temp entries behind: %v", names)
	}
}

func runCanary(t *testing.T, python string, env []string) procResult {
	t.Helper()
	script := filepath.Join(repoRoot(t), "canary", "canary.py")
	return runProcess(python, repoRoot(t), env, script)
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

func newSeedRepo(t *testing.T, env []string) string {
	t.Helper()
	dir := t.TempDir()
	gitOK(t, dir, env, "init", "-q", "-b", "main")
	gitOK(t, dir, env, "config", "user.name", "Canary Test")
	gitOK(t, dir, env, "config", "user.email", "canary@example.invalid")
	gitOK(t, dir, env, "config", "commit.gpgsign", "false")
	return dir
}

func commitFile(t *testing.T, dir string, env []string, message, name, content string) string {
	t.Helper()
	writeFile(t, dir, name, content)
	gitOK(t, dir, env, "add", name)
	gitOK(t, dir, env, "commit", "-q", "-m", message)
	return strings.TrimSpace(gitOK(t, dir, env, "rev-parse", "HEAD"))
}

const (
	githubTargetWorkflowPath = ".github/workflows/promptpacket-pr-comment.yml"
	githubTargetHelperPath   = ".github/promptpacket/upsert-pr-comment.py"
	adoPipelinePath          = "azure-pipelines/promptpacket-pr-comment.yml"
	adoHelperPath            = "azure-pipelines/upsert-pr-comment.py"
	githubUpstreamWorkflow   = "examples/github-actions/promptpacket-pr-comment.yml"
	githubUpstreamHelper     = "examples/github-actions/upsert-pr-comment.py"
	adoUpstreamPipeline      = "examples/azure-devops/promptpacket-pr-comment.yml"
	adoUpstreamHelper        = "examples/azure-devops/upsert-pr-comment.py"
)

func replaceExactlyOnce(t *testing.T, label, text, old, new string) string {
	t.Helper()
	if count := strings.Count(text, old); count != 1 {
		t.Fatalf("%s: expected exactly one occurrence of %q, got %d", label, old, count)
	}
	return strings.Replace(text, old, new, 1)
}

func adaptedGitHubTargetWorkflow(t *testing.T) string {
	t.Helper()
	src := readRepoText(t, githubUpstreamWorkflow)
	return replaceExactlyOnce(t, "github target workflow PROMPTPACKET_BIN",
		src,
		"\n      PROMPTPACKET_BIN: promptpacket\n",
		"\n      PROMPTPACKET_BIN: bin/promptpacket\n",
	)
}

func adaptedAdoTargetPipeline(t *testing.T) string {
	t.Helper()
	src := readRepoText(t, adoUpstreamPipeline)
	src = replaceExactlyOnce(t, "ado target pool",
		src,
		"\npool:\n  vmImage: ubuntu-latest\n",
		"\npool: Default\n",
	)
	return replaceExactlyOnce(t, "ado target python fallback",
		src,
		"\n          python3 \"${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}\" \\\n",
		"\n          if command -v python >/dev/null 2>&1; then python_bin=python; else python_bin=python3; fi\n          \"$python_bin\" \"${PROMPTPACKET_COMMENT_SCRIPT:-$BUILD_SOURCESDIRECTORY/azure-pipelines/upsert-pr-comment.py}\" \\\n",
	)
}

func defaultTargetFiles(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"base.txt":               "base synthetic fixture\n",
		githubTargetWorkflowPath: adaptedGitHubTargetWorkflow(t),
		githubTargetHelperPath:   readRepoText(t, githubUpstreamHelper),
		adoPipelinePath:          adaptedAdoTargetPipeline(t),
		adoHelperPath:            readRepoText(t, adoUpstreamHelper),
	}
}

func commitFiles(t *testing.T, dir string, env []string, message string, files map[string]string) string {
	t.Helper()
	names := make([]string, 0, len(files))
	for name, content := range files {
		writeFile(t, dir, name, content)
		names = append(names, name)
	}
	for _, name := range names {
		gitOK(t, dir, env, "add", name)
	}
	gitOK(t, dir, env, "commit", "-q", "-m", message)
	return strings.TrimSpace(gitOK(t, dir, env, "rev-parse", "HEAD"))
}

// createTargetBare creates a local bare "canary target" repository with a main
// branch commit and an unrelated base-commit note (to prove cleanup preserves
// notes it did not create). The base commit includes the GitHub and Azure
// DevOps target copies adapted from the repo examples, matching the canary
// drift preflight contract.
func createTargetBare(t *testing.T, env []string) (string, string) {
	t.Helper()
	return createTargetBareWithFiles(t, env, nil)
}

func createTargetBareWithFiles(t *testing.T, env []string, mutate func(files map[string]string)) (string, string) {
	t.Helper()
	seed := newSeedRepo(t, env)
	files := defaultTargetFiles(t)
	if mutate != nil {
		mutate(files)
	}
	baseSHA := commitFiles(t, seed, env, "Base commit", files)
	notePath := writeFile(t, seed, "base-note.json", `{"entries":[]}`+"\n")
	gitOK(t, seed, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", notePath, baseSHA)

	bareParent := t.TempDir()
	bare := filepath.Join(bareParent, "target.git")
	gitOK(t, bareParent, env, "init", "-q", "--bare", "--initial-branch=main", bare)
	gitOK(t, seed, env, "push", "-q", bare, "main")
	gitOK(t, seed, env, "push", "-q", bare, "refs/notes/promptpacket:refs/notes/promptpacket")
	return bare, baseSHA
}

func createOrgRulesBare(t *testing.T, env []string, rulesContent string) (bare, commit, digest string) {
	t.Helper()
	seed := newSeedRepo(t, env)
	commit = commitFile(t, seed, env, "Synthetic org rules fixture", "rules.json", rulesContent)
	bareParent := t.TempDir()
	bare = filepath.Join(bareParent, "org-rules.git")
	gitOK(t, bareParent, env, "init", "-q", "--bare", "--initial-branch=main", bare)
	gitOK(t, seed, env, "push", "-q", bare, "main")
	sum := sha256.Sum256([]byte(rulesContent))
	return bare, commit, "sha256:" + hex.EncodeToString(sum[:])
}

func bareCanaryBranches(t *testing.T, bare string, env []string) []string {
	t.Helper()
	res := gitResult(t, "", env, "--git-dir", bare, "for-each-ref", "--format=%(refname)", "refs/heads/canary")
	if res.code != 0 {
		t.Fatalf("list bare canary branches: %s", res.stderr)
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(res.stdout), "\n") {
		if strings.TrimSpace(line) != "" {
			branches = append(branches, strings.TrimSpace(line))
		}
	}
	return branches
}

func bareNoteTargets(t *testing.T, bare string, env []string) []string {
	t.Helper()
	res := gitResult(t, "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptpacket", "list")
	if res.code != 0 {
		return nil
	}
	var targets []string
	for _, line := range strings.Split(strings.TrimSpace(res.stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			targets = append(targets, fields[1])
		}
	}
	return targets
}

func assertBareCleanedUp(t *testing.T, bare, baseSHA string, env []string) {
	t.Helper()
	if branches := bareCanaryBranches(t, bare, env); len(branches) != 0 {
		t.Errorf("remote canary branches were not deleted: %v", branches)
	}
	targets := bareNoteTargets(t, bare, env)
	if len(targets) != 1 || targets[0] != baseSHA {
		t.Errorf("remote notes ref should contain only the unrelated base note %s, got %v", baseSHA, targets)
	}
}

type prObservation struct {
	branchNames  []string
	branchSHA    string
	noteTargets  []string
	branchNote   string
	branchConfig string
	errs         []string
}

func inspectBareTarget(env []string, bare string, wantConfig bool) prObservation {
	var obs prObservation
	res := runProcess("git", "", env, "--git-dir", bare, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/canary")
	if res.code != 0 {
		obs.errs = append(obs.errs, "for-each-ref: "+res.stderr)
		return obs
	}
	for _, line := range strings.Split(strings.TrimSpace(res.stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			obs.branchNames = append(obs.branchNames, fields[0])
			obs.branchSHA = fields[1]
		}
	}
	notes := runProcess("git", "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptpacket", "list")
	if notes.code == 0 {
		for _, line := range strings.Split(strings.TrimSpace(notes.stdout), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				obs.noteTargets = append(obs.noteTargets, fields[1])
			}
		}
	} else {
		obs.errs = append(obs.errs, "notes list: "+notes.stderr)
	}
	if obs.branchSHA != "" {
		note := runProcess("git", "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptpacket", "show", obs.branchSHA)
		if note.code == 0 {
			obs.branchNote = note.stdout
		} else {
			obs.errs = append(obs.errs, "notes show: "+note.stderr)
		}
		if wantConfig {
			cfg := runProcess("git", "", env, "--git-dir", bare, "show", obs.branchSHA+":.promptpacket.json")
			if cfg.code == 0 {
				obs.branchConfig = cfg.stdout
			} else {
				obs.errs = append(obs.errs, "show config: "+cfg.stderr)
			}
		}
	}
	return obs
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func commentBody(org bool) string {
	prompt := "Synthetic fake canary prompt: confirm the review table renders \\[REDACTED:api-key\\] for the synthetic fixture."
	if org {
		prompt = "Synthetic fake canary prompt for org rules: use \\[REDACTED:secret\\] and \\[REDACTED:token\\] in the synthetic fixture."
	}
	return "<!-- promptpacket-pr-comment -->\n\n" +
		"# promptpacket review table\n\n" +
		"Range: \"base..head\"\n" +
		"Log state: **present** — 1 entries across 1 conversation(s); notes found: 1.\n\n" +
		"## Prompt/model table\n\n" +
		"| Conversation (short) | Prompt (redacted, quoted data) | Model |\n" +
		"| --- | --- | --- |\n" +
		"| opencode/ses_canary1 | \"" + prompt + "\" | Synthetic Canary Model 0.1 |\n\n" +
		"This comment is updated in place on new commits by the example promptpacket pipeline (advisory only; never blocks a PR and never replaces code review).\n"
}

type ghMock struct {
	mu              sync.Mutex
	expectedToken   string
	repoPath        string
	prNumber        int
	preflightStatus int
	commentBody     string
	noMarker        bool
	onPRCreate      func()
	obs             prObservation

	preflightCount int
	createCount    int
	closeCount     int
	pollCount      int
	badAuth        bool
	createPayload  map[string]any
	closePayload   map[string]any
}

func newGHMock(token, repoPath string, prNumber int, body string) *ghMock {
	return &ghMock{
		expectedToken: token,
		repoPath:      repoPath,
		prNumber:      prNumber,
		commentBody:   body,
	}
}

func (m *ghMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.expectedToken {
		m.mu.Lock()
		m.badAuth = true
		m.mu.Unlock()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	preflightStatus := m.preflightStatus
	noMarker := m.noMarker
	body := m.commentBody
	m.mu.Unlock()

	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == m.repoPath:
		m.mu.Lock()
		m.preflightCount++
		m.mu.Unlock()
		if preflightStatus != 0 && preflightStatus != http.StatusOK {
			http.Error(w, "unauthorized", preflightStatus)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": 1, "full_name": "canary/repo", "private": false})
	case r.Method == http.MethodPost && path == m.repoPath+"/pulls":
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.createCount++
		m.createPayload = payload
		cb := m.onPRCreate
		m.mu.Unlock()
		if cb != nil {
			cb()
		}
		writeJSON(w, http.StatusCreated, map[string]any{"number": m.prNumber})
	case r.Method == http.MethodGet && path == fmt.Sprintf("%s/issues/%d/comments", m.repoPath, m.prNumber):
		m.mu.Lock()
		m.pollCount++
		m.mu.Unlock()
		comments := []map[string]any{{"id": 1, "body": "unrelated human comment"}}
		if !noMarker {
			comments = append(comments, map[string]any{"id": 2, "body": body})
		}
		writeJSON(w, http.StatusOK, comments)
	case r.Method == http.MethodPatch && path == fmt.Sprintf("%s/pulls/%d", m.repoPath, m.prNumber):
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.closeCount++
		m.closePayload = payload
		m.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"number": m.prNumber, "state": payload["state"]})
	default:
		http.Error(w, "unexpected request "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (m *ghMock) snapshot() (preflight, create, close, poll int, badAuth bool, createPayload, closePayload map[string]any, obs prObservation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.preflightCount, m.createCount, m.closeCount, m.pollCount, m.badAuth,
		m.createPayload, m.closePayload, m.obs
}

type adoMock struct {
	mu              sync.Mutex
	expectedPat     string
	basePath        string
	prID            int
	preflightStatus int
	preflightHTML   bool
	commentBody     string
	noMarker        bool
	paginate        bool
	onPRCreate      func()
	obs             prObservation

	preflightCount int
	createCount    int
	abandonCount   int
	pollCount      int
	badAuth        bool
	createPayload  map[string]any
	abandonPayload map[string]any
}

func newADOMock(pat, basePath string, prID int, body string) *adoMock {
	return &adoMock{
		expectedPat: pat,
		basePath:    basePath,
		prID:        prID,
		commentBody: body,
	}
}

func (m *adoMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+m.expectedPat))
	if r.Header.Get("Authorization") != expectedAuth {
		m.mu.Lock()
		m.badAuth = true
		m.mu.Unlock()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	preflightStatus := m.preflightStatus
	preflightHTML := m.preflightHTML
	noMarker := m.noMarker
	paginate := m.paginate
	body := m.commentBody
	m.mu.Unlock()

	base := m.basePath
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == base:
		m.mu.Lock()
		m.preflightCount++
		m.mu.Unlock()
		if preflightHTML {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html><head><title>Sign in</title></head><body>Sign in to continue</body></html>"))
			return
		}
		if preflightStatus != 0 && preflightStatus != http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(preflightStatus)
			_, _ = w.Write([]byte(`{"error":"synthetic preflight failure"}`))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": "repo-id", "name": "repo"})
	case r.Method == http.MethodPost && path == base+"/pullRequests":
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.createCount++
		m.createPayload = payload
		cb := m.onPRCreate
		m.mu.Unlock()
		if cb != nil {
			cb()
		}
		writeJSON(w, http.StatusOK, map[string]any{"pullRequestId": m.prID})
	case r.Method == http.MethodGet && path == fmt.Sprintf("%s/pullRequests/%d/threads", base, m.prID):
		m.mu.Lock()
		m.pollCount++
		m.mu.Unlock()
		unrelated := map[string]any{
			"id":        1,
			"isDeleted": false,
			"comments": []map[string]any{
				{"id": 1, "content": "unrelated human comment", "isDeleted": false},
			},
		}
		marker := map[string]any{
			"id":        2,
			"isDeleted": false,
			"comments": []map[string]any{
				{"id": 2, "content": body, "isDeleted": false},
			},
		}
		if noMarker {
			writeJSON(w, http.StatusOK, map[string]any{"value": []map[string]any{unrelated}, "count": 1})
			return
		}
		if paginate && r.URL.Query().Get("continuationToken") == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"value":             []map[string]any{unrelated},
				"count":             1,
				"continuationToken": "next-page",
			})
			return
		}
		if paginate {
			writeJSON(w, http.StatusOK, map[string]any{"value": []map[string]any{marker}, "count": 1})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": []map[string]any{unrelated, marker}, "count": 2})
	case r.Method == http.MethodPatch && path == fmt.Sprintf("%s/pullRequests/%d", base, m.prID):
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.abandonCount++
		m.abandonPayload = payload
		m.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"pullRequestId": m.prID, "status": payload["status"]})
	default:
		http.Error(w, "unexpected request "+r.Method+" "+path, http.StatusNotFound)
	}
}

func (m *adoMock) snapshot() (preflight, create, abandon, poll int, badAuth bool, createPayload, abandonPayload map[string]any, obs prObservation) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.preflightCount, m.createCount, m.abandonCount, m.pollCount, m.badAuth,
		m.createPayload, m.abandonPayload, m.obs
}

func githubEnv(env []string, apiURL, gitURL, token string) []string {
	return withEnv(env, map[string]string{
		"PROMPTPACKET_CANARY_FORGE":              "github",
		"PROMPTPACKET_CANARY_GITHUB_REPOSITORY":  "canary/repo",
		"PROMPTPACKET_CANARY_GITHUB_TOKEN":       token,
		"PROMPTPACKET_CANARY_GITHUB_API_URL":     apiURL,
		"PROMPTPACKET_CANARY_GITHUB_GIT_URL":     gitURL,
		"PROMPTPACKET_CANARY_GITHUB_BASE_BRANCH": "main",
		"PROMPTPACKET_CANARY_POLL_TIMEOUT":       "5",
		"PROMPTPACKET_CANARY_POLL_INTERVAL":      "0.05",
	})
}

func adoEnv(env []string, collectionURL, gitURL, pat string) []string {
	return withEnv(env, map[string]string{
		"PROMPTPACKET_CANARY_FORGE":              "azuredevops",
		"PROMPTPACKET_CANARY_ADO_ORGANIZATION":   "org",
		"PROMPTPACKET_CANARY_ADO_PROJECT":        "proj",
		"PROMPTPACKET_CANARY_ADO_REPOSITORY":     "repo",
		"PROMPTPACKET_CANARY_ADO_PAT":            pat,
		"PROMPTPACKET_CANARY_ADO_COLLECTION_URI": collectionURL,
		"PROMPTPACKET_CANARY_ADO_GIT_URL":        gitURL,
		"PROMPTPACKET_CANARY_ADO_BASE_BRANCH":    "main",
		"PROMPTPACKET_CANARY_POLL_TIMEOUT":       "5",
		"PROMPTPACKET_CANARY_POLL_INTERVAL":      "0.05",
	})
}

func TestCanarySkipsCleanlyUnconfigured(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"forge absent", baseEnv, "PROMPTPACKET_CANARY_FORGE is not set"},
		{"github missing config", withEnv(baseEnv, map[string]string{"PROMPTPACKET_CANARY_FORGE": "github"}), "PROMPTPACKET_CANARY_GITHUB_REPOSITORY"},
		{"github missing token", withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_FORGE":             "github",
			"PROMPTPACKET_CANARY_GITHUB_REPOSITORY": "canary/repo",
		}), "PROMPTPACKET_CANARY_GITHUB_TOKEN"},
		{"ado missing config", withEnv(baseEnv, map[string]string{"PROMPTPACKET_CANARY_FORGE": "azuredevops"}), "PROMPTPACKET_CANARY_ADO_ORGANIZATION"},
		{"ado missing pat", withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_FORGE":            "azuredevops",
			"PROMPTPACKET_CANARY_ADO_ORGANIZATION": "org",
			"PROMPTPACKET_CANARY_ADO_PROJECT":      "proj",
			"PROMPTPACKET_CANARY_ADO_REPOSITORY":   "repo",
		}), "PROMPTPACKET_CANARY_ADO_PAT"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runCanary(t, python, tc.env)
			combined := res.stdout + res.stderr
			if res.code != 0 {
				t.Fatalf("unconfigured canary exit = %d, want 0; output:\n%s", res.code, combined)
			}
			containsAll(t, "skip output", combined, []string{"CANARY SKIPPED:", tc.want})
		})
	}
}

func TestCanaryInvalidForgeIsUsageError(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	t.Run("bad forge value", func(t *testing.T) {
		env := withEnv(baseEnv, map[string]string{"PROMPTPACKET_CANARY_FORGE": "bitbucket"})
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 2 {
			t.Errorf("bad forge exit = %d, want 2; output:\n%s", res.code, combined)
		}
		containsAll(t, "bad forge output", combined, []string{"error", "github", "azuredevops"})
		containsNone(t, "bad forge output", combined, []string{"CANARY SKIPPED"})
	})
	t.Run("malformed github repository", func(t *testing.T) {
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_FORGE":             "github",
			"PROMPTPACKET_CANARY_GITHUB_REPOSITORY": "not-a-slug",
			"PROMPTPACKET_CANARY_GITHUB_TOKEN":      "fake-token-not-a-secret",
		})
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 2 {
			t.Errorf("malformed repository exit = %d, want 2; output:\n%s", res.code, combined)
		}
		containsAll(t, "malformed repository output", combined, []string{"owner/repo"})
		containsNone(t, "malformed repository output", combined, []string{"fake-token-not-a-secret"})
	})
	t.Run("invalid poll timeout", func(t *testing.T) {
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_FORGE":        "github",
			"PROMPTPACKET_CANARY_POLL_TIMEOUT": "not-a-number",
		})
		res := runCanary(t, python, env)
		if res.code != 2 {
			t.Errorf("invalid poll timeout exit = %d, want 2; output:\n%s", res.code, res.stdout+res.stderr)
		}
	})
}

func TestGitHubCanarySuccessAndCleanup(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	bare, baseSHA := createTargetBare(t, baseEnv)
	const token = "CANARY_FAKE_GITHUB_TOKEN_SUCCESS_123"
	mock := newGHMock(token, "/repos/canary/repo", 7, commentBody(false))
	mock.onPRCreate = func() {
		obs := inspectBareTarget(baseEnv, bare, false)
		mock.mu.Lock()
		mock.obs = obs
		mock.mu.Unlock()
	}
	server := httptest.NewServer(mock)
	defer server.Close()

	env := githubEnv(baseEnv, server.URL, bare, token)
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("GitHub canary failed (exit %d):\n%s", res.code, combined)
	}
	containsAll(t, "GitHub canary output", combined, []string{"canary: PASS: github canary completed"})
	containsNone(t, "GitHub canary output", combined, []string{token})

	preflight, create, close, poll, badAuth, createPayload, closePayload, obs := mock.snapshot()
	if badAuth {
		t.Errorf("mock observed a bad Authorization header")
	}
	if preflight != 1 || create != 1 || close != 1 || poll < 1 {
		t.Errorf("mock counts preflight/create/close/poll = %d/%d/%d/%d, want 1/1/1/>=1", preflight, create, close, poll)
	}
	if closePayload["state"] != "closed" {
		t.Errorf("PR close payload state = %v, want closed", closePayload["state"])
	}
	head, _ := createPayload["head"].(string)
	if !strings.HasPrefix(head, "canary/github/") {
		t.Errorf("PR head branch = %q, want canary/github/...", head)
	}
	if createPayload["base"] != "main" {
		t.Errorf("PR base = %v, want main", createPayload["base"])
	}
	title, _ := createPayload["title"].(string)
	if !strings.Contains(strings.ToLower(title), "synthetic") || !strings.Contains(strings.ToLower(title), "fake") {
		t.Errorf("PR title lacks synthetic/fake markers: %q", title)
	}
	if len(obs.errs) != 0 {
		t.Errorf("observation errors at PR creation: %v", obs.errs)
	}
	if len(obs.branchNames) != 1 {
		t.Errorf("canary branch created at PR time = %d, want 1; obs=%+v", len(obs.branchNames), obs)
	}
	if len(obs.noteTargets) != 2 {
		t.Errorf("remote notes targets at PR time = %v, want base + canary notes", obs.noteTargets)
	}
	containsAll(t, "canary note at PR time", obs.branchNote, []string{"Synthetic fake canary prompt", "[REDACTED:api-key]"})
	if strings.Contains(obs.branchNote, "synthetic-secret-that-does-not-exist") {
		t.Errorf("canary note unexpectedly contained a raw value")
	}

	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

func TestGitHubCanaryFailureStillCleansUp(t *testing.T) {
	python := findPython(t)
	t.Run("missing marker timeout", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBare(t, baseEnv)
		const token = "CANARY_FAKE_GITHUB_TOKEN_TIMEOUT_456"
		mock := newGHMock(token, "/repos/canary/repo", 8, commentBody(false))
		mock.noMarker = true
		mock.onPRCreate = func() {
			obs := inspectBareTarget(baseEnv, bare, false)
			mock.mu.Lock()
			mock.obs = obs
			mock.mu.Unlock()
		}
		server := httptest.NewServer(mock)
		defer server.Close()

		env := githubEnv(baseEnv, server.URL, bare, token)
		env = withEnv(env, map[string]string{
			"PROMPTPACKET_CANARY_POLL_TIMEOUT":  "0.4",
			"PROMPTPACKET_CANARY_POLL_INTERVAL": "0.05",
		})
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("timeout canary exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "timeout output", combined, []string{"FAIL", "timed out waiting for the promptpacket PR comment marker"})
		containsNone(t, "timeout output", combined, []string{token, "CREDENTIAL ERROR"})

		_, create, close, poll, badAuth, _, closePayload, obs := mock.snapshot()
		if badAuth {
			t.Errorf("mock observed a bad Authorization header")
		}
		if create != 1 || close != 1 || poll < 2 {
			t.Errorf("timeout counts create/close/poll = %d/%d/%d, want 1/1/>=2", create, close, poll)
		}
		if closePayload["state"] != "closed" {
			t.Errorf("timeout PR close payload = %v", closePayload)
		}
		if len(obs.branchNames) != 1 || len(obs.noteTargets) != 2 {
			t.Errorf("timeout creation observation unexpected: branches=%v notes=%v", obs.branchNames, obs.noteTargets)
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})

	t.Run("marker comment assertion failure", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBare(t, baseEnv)
		const token = "CANARY_FAKE_GITHUB_TOKEN_ASSERT_789"
		badBody := strings.Replace(commentBody(false), "Log state: **present**", "Log state: **missing**", 1)
		mock := newGHMock(token, "/repos/canary/repo", 9, badBody)
		mock.onPRCreate = func() {
			obs := inspectBareTarget(baseEnv, bare, false)
			mock.mu.Lock()
			mock.obs = obs
			mock.mu.Unlock()
		}
		server := httptest.NewServer(mock)
		defer server.Close()

		env := githubEnv(baseEnv, server.URL, bare, token)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("assertion-failure canary exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "assertion failure output", combined, []string{"FAIL", "PR comment assertion failed"})
		containsNone(t, "assertion failure output", combined, []string{token})
		_, _, close, _, badAuth, _, _, _ := mock.snapshot()
		if badAuth || close != 1 {
			t.Errorf("assertion-failure mock badAuth=%v close=%d, want false/1", badAuth, close)
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
}

func TestGitHubCanaryOrgRulesScenario(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	bare, baseSHA := createTargetBare(t, baseEnv)
	const rules = "{\n  \"schemaVersion\": \"promptpacket-rules/0.1\",\n  \"rules\": [\n    {\n      \"id\": \"canary-org-only-token\",\n      \"pattern\": \"ORGONLY_[A-Za-z0-9]{12,}\",\n      \"type\": \"token\"\n    }\n  ]\n}\n"
	orgBare, orgCommit, orgDigest := createOrgRulesBare(t, baseEnv, rules)
	const token = "CANARY_FAKE_GITHUB_TOKEN_ORG_321"
	const rawHigh = "ORGONLY_FAKE1234567890"
	const rawLow = "ORGONLY_FAKEAAAAAAAA"
	mock := newGHMock(token, "/repos/canary/repo", 11, commentBody(true))
	mock.onPRCreate = func() {
		obs := inspectBareTarget(baseEnv, bare, true)
		mock.mu.Lock()
		mock.obs = obs
		mock.mu.Unlock()
	}
	server := httptest.NewServer(mock)
	defer server.Close()

	env := githubEnv(baseEnv, server.URL, bare, token)
	env = withEnv(env, map[string]string{
		"PROMPTPACKET_BIN":                     canaryBinary,
		"PROMPTPACKET_CANARY_ORG_RULES_SOURCE": orgBare,
		"PROMPTPACKET_CANARY_ORG_RULES_COMMIT": orgCommit,
		"PROMPTPACKET_CANARY_ORG_RULES_SHA256": orgDigest,
		"PROMPTPACKET_CANARY_ORG_RULES_PATH":   "rules.json",
		"PROMPTPACKET_CANARY_ORG_RULES_TOKEN":  token,
	})
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("org-rules canary failed (exit %d):\n%s", res.code, combined)
	}
	containsAll(t, "org-rules canary output", combined, []string{
		"canary: PASS: github canary completed",
		"org-rules bad-pin scenario: loud warning present (ORG REDACTION RULES ARE NOT IN FORCE)",
	})
	containsNone(t, "org-rules canary output", combined, []string{token, rawHigh, rawLow})

	_, create, close, _, badAuth, _, closePayload, obs := mock.snapshot()
	if badAuth || create != 1 || close != 1 || closePayload["state"] != "closed" {
		t.Errorf("org-rules mock badAuth=%v create=%d close=%d closePayload=%v", badAuth, create, close, closePayload)
	}
	if len(obs.errs) != 0 {
		t.Errorf("org-rules observation errors: %v", obs.errs)
	}
	if len(obs.branchNames) != 1 || len(obs.noteTargets) != 2 {
		t.Errorf("org-rules creation observation branches=%v notes=%v", obs.branchNames, obs.noteTargets)
	}
	containsAll(t, "org-rules canary note", obs.branchNote, []string{
		"[REDACTED:secret]",
		"[REDACTED:token]",
	})
	containsNone(t, "org-rules canary note", obs.branchNote, []string{rawHigh, rawLow})
	containsAll(t, "org-rules branch .promptpacket.json", obs.branchConfig, []string{
		`"orgRules"`,
		orgCommit,
		orgDigest,
		"rules.json",
	})
	containsNone(t, "org-rules branch config", obs.branchConfig, []string{token})
	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

func TestAzureDevOpsCanarySuccessAndCleanup(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	bare, baseSHA := createTargetBare(t, baseEnv)
	const pat = "CANARY_FAKE_ADO_PAT_SUCCESS_123"
	const basePath = "/proj/_apis/git/repositories/repo"
	mock := newADOMock(pat, basePath, 42, commentBody(false))
	mock.paginate = true
	mock.onPRCreate = func() {
		obs := inspectBareTarget(baseEnv, bare, false)
		mock.mu.Lock()
		mock.obs = obs
		mock.mu.Unlock()
	}
	server := httptest.NewServer(mock)
	defer server.Close()

	env := adoEnv(baseEnv, server.URL, bare, pat)
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("ADO canary failed (exit %d):\n%s", res.code, combined)
	}
	containsAll(t, "ADO canary output", combined, []string{
		"canary: PASS: azuredevops canary completed",
		"canary: org-rules sub-scenario SKIPPED:",
	})
	containsNone(t, "ADO canary output", combined, []string{pat})

	preflight, create, abandon, poll, badAuth, createPayload, abandonPayload, obs := mock.snapshot()
	if badAuth {
		t.Errorf("ADO mock observed a bad Authorization header")
	}
	if preflight != 1 || create != 1 || abandon != 1 || poll < 2 {
		t.Errorf("ADO mock preflight/create/abandon/poll = %d/%d/%d/%d, want 1/1/1/>=2", preflight, create, abandon, poll)
	}
	if abandonPayload["status"] != "abandoned" {
		t.Errorf("ADO abandon payload status = %v, want abandoned", abandonPayload["status"])
	}
	sourceRef, _ := createPayload["sourceRefName"].(string)
	if !strings.HasPrefix(sourceRef, "refs/heads/canary/azuredevops/") {
		t.Errorf("ADO sourceRefName = %q, want refs/heads/canary/azuredevops/...", sourceRef)
	}
	if createPayload["targetRefName"] != "refs/heads/main" {
		t.Errorf("ADO targetRefName = %v, want refs/heads/main", createPayload["targetRefName"])
	}
	if len(obs.errs) != 0 {
		t.Errorf("ADO observation errors at PR creation: %v", obs.errs)
	}
	if len(obs.branchNames) != 1 || len(obs.noteTargets) != 2 {
		t.Errorf("ADO creation observation branches=%v notes=%v", obs.branchNames, obs.noteTargets)
	}
	containsAll(t, "ADO canary note", obs.branchNote, []string{"Synthetic fake canary prompt", "[REDACTED:api-key]"})
	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

func TestAzureDevOpsCanaryFailureStillCleansUp(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	bare, baseSHA := createTargetBare(t, baseEnv)
	const pat = "CANARY_FAKE_ADO_PAT_FAILURE_456"
	const basePath = "/proj/_apis/git/repositories/repo"
	mock := newADOMock(pat, basePath, 43, commentBody(false))
	mock.noMarker = true
	mock.onPRCreate = func() {
		obs := inspectBareTarget(baseEnv, bare, false)
		mock.mu.Lock()
		mock.obs = obs
		mock.mu.Unlock()
	}
	server := httptest.NewServer(mock)
	defer server.Close()

	env := adoEnv(baseEnv, server.URL, bare, pat)
	env = withEnv(env, map[string]string{
		"PROMPTPACKET_CANARY_POLL_TIMEOUT":  "0.4",
		"PROMPTPACKET_CANARY_POLL_INTERVAL": "0.05",
	})
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 1 {
		t.Fatalf("ADO timeout exit = %d, want 1; output:\n%s", res.code, combined)
	}
	containsAll(t, "ADO timeout output", combined, []string{"FAIL", "timed out waiting for the promptpacket PR comment marker"})
	containsNone(t, "ADO timeout output", combined, []string{pat, "CREDENTIAL ERROR"})
	_, create, abandon, poll, badAuth, _, abandonPayload, obs := mock.snapshot()
	if badAuth || create != 1 || abandon != 1 || poll < 2 {
		t.Errorf("ADO failure mock badAuth=%v create=%d abandon=%d poll=%d", badAuth, create, abandon, poll)
	}
	if abandonPayload["status"] != "abandoned" {
		t.Errorf("ADO failure abandon status = %v", abandonPayload["status"])
	}
	if len(obs.branchNames) != 1 || len(obs.noteTargets) != 2 {
		t.Errorf("ADO failure creation observation branches=%v notes=%v", obs.branchNames, obs.noteTargets)
	}
	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

func TestAzureDevOpsCanaryPatExpiryIsLoudExit3(t *testing.T) {
	python := findPython(t)
	for _, tc := range []struct {
		name   string
		status int
		html   bool
		pat    string
	}{
		{"HTTP 401", http.StatusUnauthorized, false, "CANARY_FAKE_ADO_PAT_EXPIRED_401"},
		{"HTTP 203", http.StatusNonAuthoritativeInfo, false, "CANARY_FAKE_ADO_PAT_EXPIRED_203"},
		{"HTML sign-in", http.StatusOK, true, "CANARY_FAKE_ADO_PAT_EXPIRED_HTML"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runTemp, baseEnv := newRunEnv(t)
			const basePath = "/proj/_apis/git/repositories/repo"
			mock := newADOMock(tc.pat, basePath, 44, commentBody(false))
			mock.preflightStatus = tc.status
			mock.preflightHTML = tc.html
			server := httptest.NewServer(mock)
			defer server.Close()

			env := adoEnv(baseEnv, server.URL, "https://example.invalid/unused.git", tc.pat)
			res := runCanary(t, python, env)
			combined := res.stdout + res.stderr
			if res.code != 3 {
				t.Fatalf("PAT expiry exit = %d, want 3; output:\n%s", res.code, combined)
			}
			containsAll(t, "PAT expiry output", combined, []string{
				"CREDENTIAL ERROR",
				"Azure DevOps PAT is expired or invalid",
				"not a tool regression",
				"Rotate the PAT",
			})
			containsNone(t, "PAT expiry output", combined, []string{tc.pat})
			preflight, create, abandon, _, badAuth, _, _, _ := mock.snapshot()
			if badAuth {
				t.Errorf("ADO PAT expiry mock observed bad auth header")
			}
			if preflight != 1 || create != 0 || abandon != 0 {
				t.Errorf("ADO PAT expiry counts preflight/create/abandon = %d/%d/%d, want 1/0/0", preflight, create, abandon)
			}
			assertTempClean(t, runTemp)
		})
	}
}

func TestGitHubCanaryInvalidTokenLoudExit3(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	const token = "CANARY_FAKE_GITHUB_TOKEN_INVALID_789"
	mock := newGHMock(token, "/repos/canary/repo", 12, commentBody(false))
	mock.preflightStatus = http.StatusUnauthorized
	server := httptest.NewServer(mock)
	defer server.Close()

	env := githubEnv(baseEnv, server.URL, "https://example.invalid/unused.git", token)
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 3 {
		t.Fatalf("GitHub invalid token exit = %d, want 3; output:\n%s", res.code, combined)
	}
	containsAll(t, "GitHub invalid token output", combined, []string{
		"CREDENTIAL ERROR",
		"GitHub canary token is invalid or expired",
		"not a tool regression",
	})
	containsNone(t, "GitHub invalid token output", combined, []string{token})
	preflight, create, close, _, _, _, _, _ := mock.snapshot()
	if preflight != 1 || create != 0 || close != 0 {
		t.Errorf("GitHub invalid token counts preflight/create/close = %d/%d/%d, want 1/0/0", preflight, create, close)
	}
	assertTempClean(t, runTemp)
}

func TestCredentialHelperEnvAuth(t *testing.T) {
	python := findPython(t)
	_, env := newRunEnv(t)
	const token = "CANARY_FAKE_CREDENTIAL_HELPER_TOKEN_123"
	script := filepath.Join(repoRoot(t), "canary", "canary.py")
	quote := func(value string) string {
		return "'" + strings.ReplaceAll(strings.ReplaceAll(value, `\`, "/"), "'", `'\''`) + "'"
	}
	helper := "!" + quote(python) + " " + quote(script) + " git-credential"
	env = withEnv(env, map[string]string{
		"PROMPTPACKET_CANARY_GIT_AUTH_JSON": fmt.Sprintf(`{"entries":[{"host":"github.com","username":"x-access-token","token":"%s"}]}`, token),
	})
	cmd := exec.Command("git", "-c", "credential.helper=", "-c", "credential.helper="+helper, "credential", "fill")
	cmd.Dir = repoRoot(t)
	cmd.Env = env
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n\n")
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		t.Fatalf("git credential fill failed: %v\nstdout: %s\nstderr: %s", err, out.String(), errBuf.String())
	}
	output := out.String()
	containsAll(t, "credential helper output", output, []string{
		"protocol=https",
		"host=github.com",
		"username=x-access-token",
		"password=" + token,
	})
	if strings.Contains(helper, token) {
		t.Errorf("credential helper command line leaked token")
	}
}

func replaceInTargetFile(t *testing.T, rel, old, new string) func(map[string]string) {
	return func(files map[string]string) {
		files[rel] = replaceExactlyOnce(t, "mutate "+rel, files[rel], old, new)
	}
}

func TestCanaryTargetDriftPreflight(t *testing.T) {
	python := findPython(t)
	removeTargetFile := func(rel string) func(map[string]string) {
		return func(files map[string]string) {
			delete(files, rel)
		}
	}
	appendStaleHelper := func(rel string) func(map[string]string) {
		return func(files map[string]string) {
			files[rel] = files[rel] + "# stale canary helper copy\n"
		}
	}
	cases := []struct {
		name      string
		forge     string
		stalePath string
		upstream  string
		mutate    func(map[string]string)
	}{
		{
			name:      "stale github target workflow without table-only",
			forge:     "github",
			stalePath: githubTargetWorkflowPath,
			upstream:  githubUpstreamWorkflow,
			mutate:    replaceInTargetFile(t, githubTargetWorkflowPath, `review-table --table-only --view "$view"`, `review-table`),
		},
		{
			name:      "stale github target helper",
			forge:     "github",
			stalePath: githubTargetHelperPath,
			upstream:  githubUpstreamHelper,
			mutate:    appendStaleHelper(githubTargetHelperPath),
		},
		{
			name:      "missing github target file",
			forge:     "github",
			stalePath: githubTargetWorkflowPath,
			upstream:  githubUpstreamWorkflow,
			mutate:    removeTargetFile(githubTargetWorkflowPath),
		},
		{
			name:      "stale azure devops target pipeline without table-only",
			forge:     "azuredevops",
			stalePath: adoPipelinePath,
			upstream:  adoUpstreamPipeline,
			mutate:    replaceInTargetFile(t, adoPipelinePath, `review-table --table-only --view "$view"`, `review-table`),
		},
		{
			name:      "stale azure devops target helper",
			forge:     "azuredevops",
			stalePath: adoHelperPath,
			upstream:  adoUpstreamHelper,
			mutate:    appendStaleHelper(adoHelperPath),
		},
		{
			name:      "missing azure devops target file",
			forge:     "azuredevops",
			stalePath: adoHelperPath,
			upstream:  adoUpstreamHelper,
			mutate:    removeTargetFile(adoHelperPath),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runTemp, baseEnv := newRunEnv(t)
			bare, baseSHA := createTargetBareWithFiles(t, baseEnv, tc.mutate)
			if tc.forge == "github" {
				const token = "CANARY_FAKE_GITHUB_TOKEN_STALE_TARGET_123"
				mock := newGHMock(token, "/repos/canary/repo", 21, commentBody(false))
				server := httptest.NewServer(mock)
				defer server.Close()
				env := githubEnv(baseEnv, server.URL, bare, token)
				res := runCanary(t, python, env)
				combined := res.stdout + res.stderr
				if res.code != 1 {
					t.Fatalf("stale github target exit = %d, want 1; output:\n%s", res.code, combined)
				}
				containsAll(t, "stale github target output", combined, []string{
					"STALE CANARY TARGET",
					"canary/repo",
					tc.stalePath,
					tc.upstream,
					"docs/canary.md",
				})
				containsNone(t, "stale github target output", combined, []string{token})
				preflight, create, close, poll, badAuth, _, _, _ := mock.snapshot()
				if badAuth {
					t.Errorf("stale github target mock observed bad auth")
				}
				if preflight != 1 || create != 0 || close != 0 || poll != 0 {
					t.Errorf("stale github target counts preflight/create/close/poll = %d/%d/%d/%d, want 1/0/0/0",
						preflight, create, close, poll)
				}
				assertBareCleanedUp(t, bare, baseSHA, baseEnv)
				assertTempClean(t, runTemp)
				return
			}
			const pat = "CANARY_FAKE_ADO_PAT_STALE_TARGET_123"
			const basePath = "/proj/_apis/git/repositories/repo"
			mock := newADOMock(pat, basePath, 22, commentBody(false))
			server := httptest.NewServer(mock)
			defer server.Close()
			env := adoEnv(baseEnv, server.URL, bare, pat)
			res := runCanary(t, python, env)
			combined := res.stdout + res.stderr
			if res.code != 1 {
				t.Fatalf("stale ado target exit = %d, want 1; output:\n%s", res.code, combined)
			}
			containsAll(t, "stale ado target output", combined, []string{
				"STALE CANARY TARGET",
				"org/proj/repo",
				tc.stalePath,
				tc.upstream,
				"docs/canary.md",
			})
			containsNone(t, "stale ado target output", combined, []string{pat})
			preflight, create, abandon, poll, badAuth, _, _, _ := mock.snapshot()
			if badAuth {
				t.Errorf("stale ado target mock observed bad auth")
			}
			if preflight != 1 || create != 0 || abandon != 0 || poll != 0 {
				t.Errorf("stale ado target counts preflight/create/abandon/poll = %d/%d/%d/%d, want 1/0/0/0",
					preflight, create, abandon, poll)
			}
			assertBareCleanedUp(t, bare, baseSHA, baseEnv)
			assertTempClean(t, runTemp)
		})
	}
}

func replaceRecordedUpstreamHeader(t *testing.T, content, newLine string) string {
	t.Helper()
	lines := strings.Split(content, "\n")
	replaced := 0
	for i, line := range lines {
		if strings.HasPrefix(line, "# Upstream source: promptpacket examples/") {
			lines[i] = newLine
			replaced++
		}
	}
	if replaced != 1 {
		t.Fatalf("upstream header line count = %d, want 1", replaced)
	}
	return strings.Join(lines, "\n")
}

func allowedTargetVariationMutator(t *testing.T) func(map[string]string) {
	return func(files map[string]string) {
		const recorded = "# Upstream source: promptpacket examples/ (recorded upstream commit: 0123456789abcdef0123456789abcdef01234567)."
		for _, rel := range []string{githubTargetWorkflowPath, adoPipelinePath} {
			files[rel] = replaceRecordedUpstreamHeader(t, files[rel], recorded)
		}
		for name, content := range files {
			if name == "base.txt" {
				continue
			}
			files[name] = strings.ReplaceAll(content, "\n", "\r\n")
		}
	}
}

func TestCanaryTargetDriftAllowedVariations(t *testing.T) {
	python := findPython(t)
	t.Run("github target CRLF and different recorded header commit", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBareWithFiles(t, baseEnv, allowedTargetVariationMutator(t))
		const token = "CANARY_FAKE_GITHUB_TOKEN_VARIANT_123"
		mock := newGHMock(token, "/repos/canary/repo", 31, commentBody(false))
		server := httptest.NewServer(mock)
		defer server.Close()
		env := githubEnv(baseEnv, server.URL, bare, token)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 0 {
			t.Fatalf("variant github target canary exit = %d, want 0; output:\n%s", res.code, combined)
		}
		containsAll(t, "variant github canary output", combined, []string{"canary: PASS: github canary completed cleanly"})
		preflight, create, close, poll, badAuth, _, _, _ := mock.snapshot()
		if badAuth || preflight != 1 || create != 1 || close != 1 || poll < 1 {
			t.Errorf("variant github counts preflight/create/close/poll = %d/%d/%d/%d badAuth=%v",
				preflight, create, close, poll, badAuth)
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
	t.Run("azure devops target CRLF and different recorded header commit", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		bare, baseSHA := createTargetBareWithFiles(t, baseEnv, allowedTargetVariationMutator(t))
		const pat = "CANARY_FAKE_ADO_PAT_VARIANT_123"
		const basePath = "/proj/_apis/git/repositories/repo"
		mock := newADOMock(pat, basePath, 32, commentBody(false))
		server := httptest.NewServer(mock)
		defer server.Close()
		env := adoEnv(baseEnv, server.URL, bare, pat)
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 0 {
			t.Fatalf("variant ado target canary exit = %d, want 0; output:\n%s", res.code, combined)
		}
		containsAll(t, "variant ado canary output", combined, []string{"canary: PASS: azuredevops canary completed cleanly"})
		preflight, create, abandon, poll, badAuth, _, _, _ := mock.snapshot()
		if badAuth || preflight != 1 || create != 1 || abandon != 1 || poll < 1 {
			t.Errorf("variant ado counts preflight/create/abandon/poll = %d/%d/%d/%d badAuth=%v",
				preflight, create, abandon, poll, badAuth)
		}
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
}

func readSummaryFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read summary file: %v", err)
	}
	text := string(data)
	if strings.ContainsAny(strings.TrimSuffix(text, "\n"), "\r\n") {
		t.Errorf("summary file must contain exactly one single-line summary, got %q", text)
	}
	line := strings.TrimSuffix(text, "\n")
	if line == "" {
		t.Errorf("summary file is empty")
	}
	if len(line) > 403 {
		t.Errorf("summary line is not bounded (%d chars): %q", len(line), line)
	}
	return line
}

func assertSummarySecretSafe(t *testing.T, label, text, token string) {
	t.Helper()
	containsNone(t, label, text, []string{token, base64.StdEncoding.EncodeToString([]byte(":" + token))})
}

func TestCanarySummaryFile(t *testing.T) {
	python := findPython(t)
	t.Run("skip exit 0", func(t *testing.T) {
		_, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		const token = "CANARY_FAKE_GITHUB_TOKEN_SUMMARY_SKIP_123"
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_GITHUB_TOKEN": token,
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
		})
		res := runCanary(t, python, env)
		if res.code != 0 {
			t.Fatalf("skip exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "skip summary", line, []string{"CANARY SKIPPED:", "PROMPTPACKET_CANARY_FORGE"})
		assertSummarySecretSafe(t, "skip summary", line, token)
		assertSummarySecretSafe(t, "skip output", res.stdout+res.stderr, token)
	})
	t.Run("config error exit 2", func(t *testing.T) {
		_, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		const token = "CANARY_FAKE_GITHUB_TOKEN_SUMMARY_CONFIG_123"
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_FORGE":        "bitbucket",
			"PROMPTPACKET_CANARY_GITHUB_TOKEN": token,
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
		})
		res := runCanary(t, python, env)
		if res.code != 2 {
			t.Fatalf("config error exit = %d, want 2; output:\n%s", res.code, res.stdout+res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "config error summary", line, []string{"canary: error:", "github", "azuredevops"})
		assertSummarySecretSafe(t, "config error summary", line, token)
		assertSummarySecretSafe(t, "config error output", res.stdout+res.stderr, token)
	})
	t.Run("credential error exit 3", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		const token = "CANARY_FAKE_GITHUB_TOKEN_SUMMARY_CRED_789"
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		mock := newGHMock(token, "/repos/canary/repo", 41, commentBody(false))
		mock.preflightStatus = http.StatusUnauthorized
		server := httptest.NewServer(mock)
		defer server.Close()
		env := githubEnv(baseEnv, server.URL, "https://example.invalid/unused.git", token)
		env = withEnv(env, map[string]string{"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath})
		res := runCanary(t, python, env)
		if res.code != 3 {
			t.Fatalf("credential error exit = %d, want 3; output:\n%s", res.code, res.stdout+res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "credential error summary", line, []string{"canary: CREDENTIAL ERROR:", "GitHub canary token is invalid or expired"})
		assertSummarySecretSafe(t, "credential error summary", line, token)
		assertSummarySecretSafe(t, "credential error output", res.stdout+res.stderr, token)
		assertTempClean(t, runTemp)
	})
	t.Run("fail exit 1 scrubs token-bearing error", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		const token = "CANARY_FAKE_GITHUB_TOKEN_IN_PATH_654"
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		mock := newGHMock(token, "/repos/canary/repo", 42, commentBody(false))
		server := httptest.NewServer(mock)
		defer server.Close()
		badGitURL := filepath.Join(t.TempDir(), token, "missing-target.git")
		env := githubEnv(baseEnv, server.URL, badGitURL, token)
		env = withEnv(env, map[string]string{"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath})
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("fail exit = %d, want 1; output:\n%s", res.code, combined)
		}
		line := readSummaryFile(t, summaryPath)
		containsAll(t, "fail summary", line, []string{"canary: FAIL:", "[REDACTED]", "git clone"})
		assertSummarySecretSafe(t, "fail summary", line, token)
		assertSummarySecretSafe(t, "fail output", combined, token)
		assertTempClean(t, runTemp)
	})
	t.Run("pass exit 0", func(t *testing.T) {
		runTemp, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		bare, baseSHA := createTargetBare(t, baseEnv)
		const token = "CANARY_FAKE_GITHUB_TOKEN_SUMMARY_PASS_123"
		mock := newGHMock(token, "/repos/canary/repo", 43, commentBody(false))
		server := httptest.NewServer(mock)
		defer server.Close()
		env := githubEnv(baseEnv, server.URL, bare, token)
		env = withEnv(env, map[string]string{"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath})
		res := runCanary(t, python, env)
		if res.code != 0 {
			t.Fatalf("pass exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		if line != "canary: PASS: github canary completed cleanly" {
			t.Errorf("pass summary = %q", line)
		}
		assertSummarySecretSafe(t, "pass summary", line, token)
		assertBareCleanedUp(t, bare, baseSHA, baseEnv)
		assertTempClean(t, runTemp)
	})
	t.Run("bounded single-line summary", func(t *testing.T) {
		python := findPython(t)
		_, baseEnv := newRunEnv(t)
		summaryPath := filepath.Join(t.TempDir(), "summary.txt")
		const token = "CANARY_FAKE_GITHUB_TOKEN_SUMMARY_DIRECT_123"
		script := `import importlib.util, os, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("promptpacket_canary", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
token = os.environ["SUMMARY_TEST_TOKEN"]
module.register_secret(token)
message = "canary: FAIL: line one\nline two\twith " + token + "\r\n" + ("B" * 600)
module.write_summary(message)
`
		scriptFile := writeFile(t, t.TempDir(), "write_summary_bound.py", script)
		canaryScript := filepath.Join(repoRoot(t), "canary", "canary.py")
		env := withEnv(baseEnv, map[string]string{
			"PROMPTPACKET_CANARY_SUMMARY_FILE": summaryPath,
			"SUMMARY_TEST_TOKEN":               token,
		})
		res := runProcess(python, "", env, scriptFile, canaryScript)
		if res.code != 0 {
			t.Fatalf("direct write_summary script failed (exit %d): %s%s", res.code, res.stdout, res.stderr)
		}
		line := readSummaryFile(t, summaryPath)
		if len(line) != 400 {
			t.Errorf("bounded summary length = %d, want 400", len(line))
		}
		if !strings.HasSuffix(line, "...") {
			t.Errorf("bounded summary should end with ... truncation marker: %q", line)
		}
		containsAll(t, "bounded summary", line, []string{"canary: FAIL: line one line two with [REDACTED]"})
		containsNone(t, "bounded summary", line, []string{token, strings.Repeat("B", 500)})
	})
}

func TestCanarySimulatedFailure(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	summaryPath := filepath.Join(t.TempDir(), "summary.txt")
	bare, baseSHA := createTargetBare(t, baseEnv)
	const token = "CANARY_FAKE_GITHUB_TOKEN_SIMULATED_FAILURE_123"
	mock := newGHMock(token, "/repos/canary/repo", 51, commentBody(false))
	server := httptest.NewServer(mock)
	defer server.Close()
	env := githubEnv(baseEnv, server.URL, bare, token)
	env = withEnv(env, map[string]string{
		"PROMPTPACKET_CANARY_SIMULATE_FAILURE": "true",
		"PROMPTPACKET_CANARY_SUMMARY_FILE":     summaryPath,
	})
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 1 {
		t.Fatalf("simulated failure exit = %d, want 1; output:\n%s", res.code, combined)
	}
	const want = "canary: FAIL: simulated canary failure (manual dispatch input)"
	containsAll(t, "simulated failure output", combined, []string{want})
	containsNone(t, "simulated failure output", combined, []string{token})
	line := readSummaryFile(t, summaryPath)
	if line != want {
		t.Errorf("simulated failure summary = %q, want %q", line, want)
	}
	assertSummarySecretSafe(t, "simulated failure summary", line, token)
	assertSummarySecretSafe(t, "simulated failure output", combined, token)
	preflight, create, close, poll, badAuth, _, _, _ := mock.snapshot()
	if badAuth || preflight != 0 || create != 0 || close != 0 || poll != 0 {
		t.Errorf("simulated failure mock counts preflight/create/close/poll = %d/%d/%d/%d badAuth=%v, want 0/0/0/0 false",
			preflight, create, close, poll, badAuth)
	}
	if branches := bareCanaryBranches(t, bare, baseEnv); len(branches) != 0 {
		t.Errorf("simulated failure created remote branches: %v", branches)
	}
	assertBareCleanedUp(t, bare, baseSHA, baseEnv)
	assertTempClean(t, runTemp)
}

type reporterMock struct {
	mu              sync.Mutex
	expectedToken   string
	repoPath        string
	issues          []map[string]any
	nextNumber      int
	badAuth         bool
	listQueries     []string
	createPayloads  []map[string]any
	createRawBodies []string
	updateNumbers   []int
	updatePayloads  []map[string]any
	updateRawBodies []string
	commentNumbers  []int
	commentBodies   []string
	commentRawBody  []string
}

func newReporterMock(token, repoPath string, issues []map[string]any) *reporterMock {
	return &reporterMock{
		expectedToken: token,
		repoPath:      repoPath,
		issues:        issues,
		nextNumber:    900,
	}
}

func (m *reporterMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+m.expectedToken {
		m.mu.Lock()
		m.badAuth = true
		m.mu.Unlock()
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && path == m.repoPath+"/issues":
		m.mu.Lock()
		m.listQueries = append(m.listQueries, r.URL.RawQuery)
		page := 1
		if rawPage := r.URL.Query().Get("page"); rawPage != "" {
			fmt.Sscanf(rawPage, "%d", &page)
		}
		start := (page - 1) * 100
		if start > len(m.issues) {
			start = len(m.issues)
		}
		end := start + 100
		if end > len(m.issues) {
			end = len(m.issues)
		}
		pageIssues := make([]map[string]any, 0, end-start)
		pageIssues = append(pageIssues, m.issues[start:end]...)
		m.mu.Unlock()
		writeJSON(w, http.StatusOK, pageIssues)
	case r.Method == http.MethodPost && path == m.repoPath+"/issues":
		var raw bytes.Buffer
		if _, err := raw.ReadFrom(r.Body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(raw.Bytes(), &payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		number := m.nextNumber
		m.nextNumber++
		m.createPayloads = append(m.createPayloads, payload)
		m.createRawBodies = append(m.createRawBodies, raw.String())
		m.issues = append(m.issues, map[string]any{
			"number": number,
			"title":  payload["title"],
			"body":   payload["body"],
			"state":  "open",
		})
		m.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"number": number})
	case r.Method == http.MethodPatch && strings.HasPrefix(path, m.repoPath+"/issues/"):
		rest := strings.TrimPrefix(path, m.repoPath+"/issues/")
		if strings.Contains(rest, "/") {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		var number int
		if _, err := fmt.Sscanf(rest, "%d", &number); err != nil {
			http.Error(w, "bad issue number", http.StatusBadRequest)
			return
		}
		var raw bytes.Buffer
		if _, err := raw.ReadFrom(r.Body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(raw.Bytes(), &payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.updateNumbers = append(m.updateNumbers, number)
		m.updatePayloads = append(m.updatePayloads, payload)
		m.updateRawBodies = append(m.updateRawBodies, raw.String())
		for _, issue := range m.issues {
			if int(issue["number"].(int)) != number {
				continue
			}
			if body, ok := payload["body"].(string); ok {
				issue["body"] = body
			}
			if state, ok := payload["state"].(string); ok {
				issue["state"] = state
			}
			if reason, ok := payload["state_reason"].(string); ok {
				issue["state_reason"] = reason
			}
		}
		m.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"number": number})
	case r.Method == http.MethodPost && strings.HasPrefix(path, m.repoPath+"/issues/") && strings.HasSuffix(path, "/comments"):
		rest := strings.TrimSuffix(strings.TrimPrefix(path, m.repoPath+"/issues/"), "/comments")
		var number int
		if _, err := fmt.Sscanf(rest, "%d", &number); err != nil {
			http.Error(w, "bad issue number", http.StatusBadRequest)
			return
		}
		var raw bytes.Buffer
		if _, err := raw.ReadFrom(r.Body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(raw.Bytes(), &payload); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.commentNumbers = append(m.commentNumbers, number)
		body, _ := payload["body"].(string)
		m.commentBodies = append(m.commentBodies, body)
		m.commentRawBody = append(m.commentRawBody, raw.String())
		m.mu.Unlock()
		writeJSON(w, http.StatusCreated, map[string]any{"id": 1})
	default:
		http.Error(w, "unexpected request "+r.Method+" "+path, http.StatusNotFound)
	}
}

func reporterEnv(baseEnv []string, serverURL, token string, results map[string]string) []string {
	return withEnv(baseEnv, map[string]string{
		"GITHUB_TOKEN":                token,
		"GITHUB_REPOSITORY":           "canary/repo",
		"GITHUB_API_URL":              serverURL,
		"GITHUB_RUN_ID":               "1234567890",
		"GITHUB_RUN_URL":              "https://example.invalid/canary/repo/actions/runs/1234567890",
		"GITHUB_CANARY_RESULT":        results["github"],
		"GITHUB_CANARY_SUMMARY":       results["githubSummary"],
		"AZURE_DEVOPS_CANARY_RESULT":  results["ado"],
		"AZURE_DEVOPS_CANARY_SUMMARY": results["adoSummary"],
		"PYTHONIOENCODING":            "utf-8",
	})
}

func runReporter(t *testing.T, python string, env []string) procResult {
	t.Helper()
	script := filepath.Join(repoRoot(t), "canary", "report_canary_failure.py")
	return runProcess(python, repoRoot(t), env, script)
}

func trackerIssue(number int, state string) map[string]any {
	return map[string]any{
		"number": number,
		"title":  "Live canary failing (automated tracker)",
		"body":   "<!-- promptpacket-canary-failure-tracker -->\nold tracker body\n",
		"state":  state,
	}
}

func TestCanaryFailureReporterCreatesTrackerIssue(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_CREATE_123"
	mock := newReporterMock(token, "/repos/canary/repo", nil)
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "failure",
		"githubSummary": "canary: FAIL: PR comment assertion failed: missing required content 'Log state: **present**'",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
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
	if len(mock.listQueries) == 0 || !strings.Contains(mock.listQueries[0], "state=all") {
		t.Errorf("reporter issue list query = %v, want state=all", mock.listQueries)
	}
	payload := mock.createPayloads[0]
	if payload["title"] != "Live canary failing (automated tracker)" {
		t.Errorf("tracker title = %v", payload["title"])
	}
	body, _ := payload["body"].(string)
	containsAll(t, "tracker body", body, []string{
		"<!-- promptpacket-canary-failure-tracker -->",
		"GitHub canary",
		"`github-canary`",
		"failure",
		"PR comment assertion failed",
		"https://example.invalid/canary/repo/actions/runs/1234567890",
		"docs/canary.md",
		"STALE CANARY TARGET",
		"PROMPTPACKET_CANARY_",
		"Inspect the failed run log",
		"comments on this issue and closes it",
	})
	containsNone(t, "tracker body", body, []string{token})
	for _, raw := range mock.createRawBodies {
		containsNone(t, "tracker create request body", raw, []string{token})
	}
}

func TestCanaryFailureReporterUpdatesOpenTracker(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_UPDATE_123"
	mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{trackerIssue(42, "open")})
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "failure",
		"githubSummary": "canary: FAIL: second failure summary",
		"ado":           "failure",
		"adoSummary":    "canary: FAIL: second azure failure summary",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 {
		t.Errorf("reporter created a duplicate issue: %v", mock.createPayloads)
	}
	if len(mock.updateNumbers) != 1 || len(mock.updatePayloads) != 1 || mock.updateNumbers[0] != 42 {
		t.Fatalf("reporter update numbers = %v payloads = %d, want [42] and 1", mock.updateNumbers, len(mock.updatePayloads))
	}
	payload := mock.updatePayloads[0]
	if _, hasState := payload["state"]; hasState {
		t.Errorf("open tracker update unexpectedly changed state: %v", payload)
	}
	body, _ := payload["body"].(string)
	containsAll(t, "updated tracker body", body, []string{
		"`github-canary`",
		"`azure-devops-canary`",
		"second failure summary",
		"second azure failure summary",
	})
	containsNone(t, "updated tracker body", body, []string{token})
}

func TestCanaryFailureReporterReopensClosedTracker(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_REOPEN_123"
	mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{trackerIssue(43, "closed")})
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "failure",
		"githubSummary": "canary: FAIL: failed again after recovery",
		"ado":           "skipped",
		"adoSummary":    "",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 {
		t.Errorf("reporter created a duplicate issue instead of reopening: %v", mock.createPayloads)
	}
	if len(mock.updateNumbers) != 1 || mock.updateNumbers[0] != 43 {
		t.Fatalf("reporter update numbers = %v, want [43]", mock.updateNumbers)
	}
	if mock.updatePayloads[0]["state"] != "open" {
		t.Errorf("reopen update state = %v, want open", mock.updatePayloads[0]["state"])
	}
	body, _ := mock.updatePayloads[0]["body"].(string)
	containsAll(t, "reopened tracker body", body, []string{"failed again after recovery"})
	for _, issue := range mock.issues {
		if issue["number"] == 43 && issue["state"] != "open" {
			t.Errorf("stored issue state = %v, want open", issue["state"])
		}
	}
}

func TestCanaryFailureReporterGreenResolvesOpenTracker(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_GREEN_123"
	mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{trackerIssue(44, "open")})
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "success",
		"githubSummary": "canary: PASS: github canary completed cleanly",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 {
		t.Errorf("green run created an issue: %v", mock.createPayloads)
	}
	if len(mock.commentNumbers) != 1 || mock.commentNumbers[0] != 44 {
		t.Fatalf("green run comment numbers = %v, want [44]", mock.commentNumbers)
	}
	containsAll(t, "green comment", mock.commentBodies[0], []string{
		"https://example.invalid/canary/repo/actions/runs/1234567890",
		"fully green",
	})
	if len(mock.updateNumbers) != 1 || mock.updateNumbers[0] != 44 {
		t.Fatalf("green run update numbers = %v, want [44]", mock.updateNumbers)
	}
	payload := mock.updatePayloads[0]
	if payload["state"] != "closed" || payload["state_reason"] != "completed" {
		t.Errorf("green close payload = %v, want state=closed state_reason=completed", payload)
	}
	for _, raw := range mock.commentRawBody {
		containsNone(t, "green comment request body", raw, []string{token})
	}
}

func TestCanaryFailureReporterGreenNoTrackerNoops(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_GREEN_NOOP_123"
	mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{
		{"number": 7, "title": "Unrelated issue", "body": "nothing to see", "state": "open"},
	})
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "success",
		"githubSummary": "canary: PASS: github canary completed cleanly",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 || len(mock.updatePayloads) != 0 || len(mock.commentBodies) != 0 {
		t.Errorf("green no-tracker run made mutations create/update/comment = %d/%d/%d",
			len(mock.createPayloads), len(mock.updatePayloads), len(mock.commentBodies))
	}
}

func TestCanaryFailureReporterGreenClosedTrackerNoops(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_GREEN_CLOSED_123"
	mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{trackerIssue(45, "closed")})
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "success",
		"githubSummary": "canary: PASS: github canary completed cleanly",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 || len(mock.updatePayloads) != 0 || len(mock.commentBodies) != 0 {
		t.Errorf("green closed-tracker run made mutations create/update/comment = %d/%d/%d",
			len(mock.createPayloads), len(mock.updatePayloads), len(mock.commentBodies))
	}
}

func TestCanaryFailureReporterSkippedNoops(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_SKIPPED_123"
	mock := newReporterMock(token, "/repos/canary/repo", nil)
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "skipped",
		"githubSummary": "",
		"ado":           "cancelled",
		"adoSummary":    "",
	}))
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.listQueries) != 0 || len(mock.createPayloads) != 0 || len(mock.updatePayloads) != 0 || len(mock.commentBodies) != 0 {
		t.Errorf("skipped/cancelled run was not a no-op: list=%d create=%d update=%d comment=%d",
			len(mock.listQueries), len(mock.createPayloads), len(mock.updatePayloads), len(mock.commentBodies))
	}
}

func TestCanaryFailureReporterPaginationAndPullRequestSkip(t *testing.T) {
	python := findPython(t)
	t.Run("paginates to find tracker on later page", func(t *testing.T) {
		_, baseEnv := newRunEnv(t)
		const token = "REPORTER_FAKE_GITHUB_TOKEN_PAGINATION_123"
		issues := make([]map[string]any, 0, 102)
		for i := 1; i <= 100; i++ {
			issues = append(issues, map[string]any{
				"number": i,
				"title":  fmt.Sprintf("Unrelated issue %d", i),
				"body":   "not a tracker",
				"state":  "open",
			})
		}
		issues = append(issues, trackerIssue(300, "open"))
		mock := newReporterMock(token, "/repos/canary/repo", issues)
		server := httptest.NewServer(mock)
		defer server.Close()
		res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
			"github":        "failure",
			"githubSummary": "canary: FAIL: paginated tracker failure",
			"ado":           "success",
			"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
		}))
		if res.code != 0 {
			t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.listQueries) != 2 {
			t.Errorf("reporter listed %d pages, want 2: %v", len(mock.listQueries), mock.listQueries)
		}
		if len(mock.createPayloads) != 0 {
			t.Errorf("reporter created duplicate tracker instead of finding page 2 tracker")
		}
		if len(mock.updateNumbers) != 1 || mock.updateNumbers[0] != 300 {
			t.Errorf("reporter update numbers = %v, want [300]", mock.updateNumbers)
		}
	})
	t.Run("skips pull request entries in issue listing", func(t *testing.T) {
		_, baseEnv := newRunEnv(t)
		const token = "REPORTER_FAKE_GITHUB_TOKEN_SKIP_PR_123"
		prEntry := trackerIssue(201, "open")
		prEntry["pull_request"] = map[string]any{"url": "https://example.invalid/pulls/201"}
		mock := newReporterMock(token, "/repos/canary/repo", []map[string]any{prEntry})
		server := httptest.NewServer(mock)
		defer server.Close()
		res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
			"github":        "failure",
			"githubSummary": "canary: FAIL: tracker must skip PR entries",
			"ado":           "success",
			"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
		}))
		if res.code != 0 {
			t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, res.stdout+res.stderr)
		}
		mock.mu.Lock()
		defer mock.mu.Unlock()
		if len(mock.createPayloads) != 1 {
			t.Errorf("reporter create count = %d, want 1 (PR entry must be skipped)", len(mock.createPayloads))
		}
		if len(mock.updatePayloads) != 0 {
			t.Errorf("reporter updated a pull request entry: %v", mock.updatePayloads)
		}
	})
}

func TestCanaryFailureReporterSummarySanitizedAndBounded(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_SUMMARY_SCRUB_123"
	longTail := strings.Repeat("A", 600)
	summary := "canary: FAIL: first line\nsecond line with " + token + "\r\n" + longTail + "\nthird line"
	mock := newReporterMock(token, "/repos/canary/repo", nil)
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "failure",
		"githubSummary": summary,
		"ado":           "failure",
		"adoSummary":    "",
	}))
	combined := res.stdout + res.stderr
	if res.code != 0 {
		t.Fatalf("reporter exit = %d, want 0; output:\n%s", res.code, combined)
	}
	containsNone(t, "reporter output", combined, []string{token, base64.StdEncoding.EncodeToString([]byte(":" + token))})
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 1 {
		t.Fatalf("reporter create count = %d, want 1", len(mock.createPayloads))
	}
	body, _ := mock.createPayloads[0]["body"].(string)
	containsAll(t, "sanitized tracker body", body, []string{
		"first line second line with [REDACTED]",
		"(no canary summary available",
	})
	containsNone(t, "sanitized tracker body", body, []string{
		token,
		base64.StdEncoding.EncodeToString([]byte(":" + token)),
		"first line\nsecond line",
		"second line with " + token,
		longTail,
	})
	foundBoundedSummary := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "- Summary: ") {
			continue
		}
		summaryLine := strings.TrimPrefix(trimmed, "- Summary: ")
		if strings.Contains(summaryLine, "first line") {
			foundBoundedSummary = true
			if len(summaryLine) > 400 {
				t.Errorf("reporter summary not bounded: %d chars", len(summaryLine))
			}
			if len(summaryLine) != 400 || !strings.HasSuffix(summaryLine, "...") {
				t.Errorf("reporter long summary should truncate to 400 chars with ...; got %d chars: %q", len(summaryLine), summaryLine)
			}
		}
	}
	if !foundBoundedSummary {
		t.Errorf("tracker body missing bounded failing-job summary line")
	}
	for _, raw := range mock.createRawBodies {
		containsNone(t, "sanitized create request body", raw, []string{token})
	}
}

func TestCanaryFailureReporterAuthFailureIsGenericAndNonZero(t *testing.T) {
	python := findPython(t)
	_, baseEnv := newRunEnv(t)
	const token = "REPORTER_FAKE_GITHUB_TOKEN_AUTHFAIL_123"
	mock := newReporterMock("expected-different-token", "/repos/canary/repo", nil)
	server := httptest.NewServer(mock)
	defer server.Close()
	res := runReporter(t, python, reporterEnv(baseEnv, server.URL, token, map[string]string{
		"github":        "failure",
		"githubSummary": "canary: FAIL: auth failure reporter test",
		"ado":           "success",
		"adoSummary":    "canary: PASS: azuredevops canary completed cleanly",
	}))
	combined := res.stdout + res.stderr
	if res.code == 0 {
		t.Fatalf("reporter exit = 0, want non-zero; output:\n%s", combined)
	}
	containsAll(t, "reporter auth failure output", combined, []string{
		"report-canary-failure:",
		"GitHub API",
		"HTTP 401",
	})
	containsNone(t, "reporter auth failure output", combined, []string{token, "unauthorized"})
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.createPayloads) != 0 || len(mock.updatePayloads) != 0 || len(mock.commentBodies) != 0 {
		t.Errorf("auth failure still made mutations create/update/comment = %d/%d/%d",
			len(mock.createPayloads), len(mock.updatePayloads), len(mock.commentBodies))
	}
}

func TestCanaryWorkflowStructure(t *testing.T) {
	yamlText := readRepoText(t, ".github/workflows/canary.yml")
	if strings.Contains(yamlText, "\t") {
		t.Errorf("canary workflow YAML contains tabs")
	}
	containsAll(t, "canary workflow", yamlText, []string{
		"name: Canary",
		"on:",
		"schedule:",
		"cron:",
		"workflow_dispatch:",
		"permissions:",
		"contents: read",
		"concurrency:",
		"cancel-in-progress: false",
		"if: github.repository == 'Spoonsk/promptpacket'",
		"timeout-minutes:",
		"actions/checkout@v7",
		"actions/setup-go@v7",
		"go build",
		"dist/promptpacket",
		"python3 canary/canary.py",
		"github-canary:",
		"azure-devops-canary:",
		"canary-failure-reporter:",
		"needs: [github-canary, azure-devops-canary]",
		"if: always() && github.repository == 'Spoonsk/promptpacket'",
		"issues: write",
		"outputs:",
		"summary: ${{ steps.run-canary.outputs.summary }}",
		"id: run-canary",
		"simulate_failure:",
		"default: false",
		"type: boolean",
		"PROMPTPACKET_CANARY_SIMULATE_FAILURE",
		"inputs.simulate_failure",
		"PROMPTPACKET_CANARY_SUMMARY_FILE",
		"$GITHUB_OUTPUT",
		"exit \"$canary_exit\"",
		"python3 canary/report_canary_failure.py",
		"GITHUB_TOKEN: ${{ github.token }}",
		"GITHUB_REPOSITORY: ${{ github.repository }}",
		"GITHUB_API_URL: ${{ github.api_url }}",
		"GITHUB_RUN_ID: ${{ github.run_id }}",
		"GITHUB_RUN_URL:",
		"GITHUB_CANARY_RESULT: ${{ needs.github-canary.result }}",
		"GITHUB_CANARY_SUMMARY: ${{ needs.github-canary.outputs.summary }}",
		"AZURE_DEVOPS_CANARY_RESULT: ${{ needs.azure-devops-canary.result }}",
		"AZURE_DEVOPS_CANARY_SUMMARY: ${{ needs.azure-devops-canary.outputs.summary }}",
		"PROMPTPACKET_BIN: dist/promptpacket",
		"PROMPTPACKET_CANARY_FORGE: github",
		"PROMPTPACKET_CANARY_FORGE: azuredevops",
		"PROMPTPACKET_CANARY_GITHUB_REPOSITORY: Spoonsk/promptpacket-canary",
		"PROMPTPACKET_CANARY_GITHUB_TOKEN: ${{ secrets.PROMPTPACKET_CANARY_GITHUB_TOKEN }}",
		"PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY: Spoonsk/promptpacket-canary-org-rules",
		"PROMPTPACKET_CANARY_ORG_RULES_TOKEN: ${{ secrets.PROMPTPACKET_CANARY_GITHUB_TOKEN }}",
		"PROMPTPACKET_CANARY_ORG_RULES_PATH: rules.json",
		"PROMPTPACKET_CANARY_ADO_ORGANIZATION: ${{ vars.PROMPTPACKET_CANARY_ADO_ORGANIZATION }}",
		"PROMPTPACKET_CANARY_ADO_PROJECT: ${{ vars.PROMPTPACKET_CANARY_ADO_PROJECT }}",
		"PROMPTPACKET_CANARY_ADO_REPOSITORY: ${{ vars.PROMPTPACKET_CANARY_ADO_REPOSITORY }}",
		"PROMPTPACKET_CANARY_ADO_PAT: ${{ secrets.PROMPTPACKET_CANARY_ADO_PAT }}",
	})
	containsNone(t, "canary workflow", yamlText, []string{
		"pull_request_target",
		"pull_request:",
		"pull_request ",
	})
	// Secrets/variables must never appear in `if:` expressions.
	for _, line := range strings.Split(yamlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "if:") {
			if strings.Contains(trimmed, "secrets.") || strings.Contains(trimmed, "vars.") {
				t.Errorf("canary workflow if expression references secrets/vars: %q", trimmed)
			}
		}
	}
	// Same-repo guard appears once per job (including the always() reporter).
	if count := strings.Count(yamlText, "github.repository == 'Spoonsk/promptpacket'"); count != 3 {
		t.Errorf("same-repo guard count = %d, want 3", count)
	}
	if count := strings.Count(yamlText, "if: github.repository == 'Spoonsk/promptpacket'"); count != 2 {
		t.Errorf("plain canary job guard count = %d, want 2", count)
	}
	// Job-scoped issues:write appears only on the reporter job.
	if count := strings.Count(yamlText, "issues: write"); count != 1 {
		t.Errorf("issues: write occurrence count = %d, want 1 (reporter job only)", count)
	}
}

func TestCanaryWorkflowParsesWithPyYAML(t *testing.T) {
	python := findPython(t)
	if res := runProcess(python, "", nil, "-c", "import yaml"); res.code != 0 {
		t.Skip("PyYAML not available; structural workflow checks still ran")
	}
	script := `import sys
import yaml

with open(sys.argv[1], "r", encoding="utf-8") as handle:
    data = yaml.safe_load(handle)
if not isinstance(data, dict):
    raise SystemExit("workflow YAML is not a mapping")
triggers = data.get("on") if "on" in data else data.get(True)
if not isinstance(triggers, dict):
    raise SystemExit("on is not a mapping")
keys = set(triggers.keys())
if keys != {"schedule", "workflow_dispatch"}:
    raise SystemExit("unexpected triggers: %r" % (sorted(keys),))
dispatch = triggers.get("workflow_dispatch")
if not isinstance(dispatch, dict):
    raise SystemExit("workflow_dispatch is not a mapping")
inputs = dispatch.get("inputs")
if not isinstance(inputs, dict) or "simulate_failure" not in inputs:
    raise SystemExit("workflow_dispatch missing simulate_failure input: %r" % (inputs,))
simulate = inputs["simulate_failure"]
if not isinstance(simulate, dict) or simulate.get("type") != "boolean" or simulate.get("default") is not False:
    raise SystemExit("simulate_failure input shape unexpected: %r" % (simulate,))
perms = data.get("permissions")
if perms != {"contents": "read"}:
    raise SystemExit("unexpected permissions: %r" % (perms,))
jobs = data.get("jobs")
expected_jobs = {"github-canary", "azure-devops-canary", "canary-failure-reporter"}
if set(jobs.keys()) != expected_jobs:
    raise SystemExit("unexpected jobs: %r" % (sorted(jobs.keys()),))
guard = "github.repository == 'Spoonsk/promptpacket'"
for name, job in jobs.items():
    if guard not in (job.get("if") or ""):
        raise SystemExit("job %s missing same-repo guard" % name)
reporter = jobs["canary-failure-reporter"]
if reporter.get("if") != "always() && " + guard:
    raise SystemExit("reporter if expression unexpected: %r" % (reporter.get("if"),))
if reporter.get("needs") != ["github-canary", "azure-devops-canary"]:
    raise SystemExit("reporter needs unexpected: %r" % (reporter.get("needs"),))
if reporter.get("permissions") != {"contents": "read", "issues": "write"}:
    raise SystemExit("reporter permissions unexpected: %r" % (reporter.get("permissions"),))
for name in ("github-canary", "azure-devops-canary"):
    job = jobs[name]
    if job.get("permissions") is not None:
        raise SystemExit("canary job %s must inherit top-level read-only permissions" % name)
    outputs = job.get("outputs") or {}
    if outputs.get("summary") != "${{ steps.run-canary.outputs.summary }}":
        raise SystemExit("canary job %s summary output unexpected: %r" % (name, outputs))
    steps = job.get("steps") or []
    run_steps = [step for step in steps if step.get("id") == "run-canary"]
    if len(run_steps) != 1:
        raise SystemExit("canary job %s run-canary step count: %d" % (name, len(run_steps)))
    step_env = run_steps[0].get("env") or {}
    if "PROMPTPACKET_CANARY_SUMMARY_FILE" not in step_env:
        raise SystemExit("canary job %s step missing summary file env" % name)
    job_env = job.get("env") or {}
    if "PROMPTPACKET_CANARY_SIMULATE_FAILURE" not in job_env:
        raise SystemExit("canary job %s missing simulate_failure env" % name)
reporter_steps = reporter.get("steps") or []
reporter_run_steps = [step for step in reporter_steps if step.get("env")]
if len(reporter_run_steps) != 1:
    raise SystemExit("reporter env step count unexpected: %d" % len(reporter_run_steps))
reporter_env = reporter_run_steps[0]["env"]
for wanted in (
    "GITHUB_TOKEN",
    "GITHUB_REPOSITORY",
    "GITHUB_API_URL",
    "GITHUB_RUN_ID",
    "GITHUB_RUN_URL",
    "GITHUB_CANARY_RESULT",
    "GITHUB_CANARY_SUMMARY",
    "AZURE_DEVOPS_CANARY_RESULT",
    "AZURE_DEVOPS_CANARY_SUMMARY",
):
    if wanted not in reporter_env:
        raise SystemExit("reporter env missing %s" % wanted)
reporter_run = reporter_run_steps[0].get("run") or ""
if "python3 canary/report_canary_failure.py" not in reporter_run:
    raise SystemExit("reporter step does not run the reporter script")
print("parsed canary workflow")
`
	scriptPath := writeFile(t, t.TempDir(), "parse_canary_yaml.py", script)
	workflow := filepath.Join(repoRoot(t), ".github", "workflows", "canary.yml")
	res := runProcess(python, "", nil, scriptPath, workflow)
	if res.code != 0 {
		t.Fatalf("canary workflow YAML parse failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stdout, "parsed canary workflow") {
		t.Errorf("YAML parse output unexpected: %q", res.stdout)
	}
}

func TestCanaryPythonParsesAndStdlibOnly(t *testing.T) {
	python := findPython(t)
	script := `import ast, os, sys
source = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(source, filename=sys.argv[1])
compile(source, sys.argv[1], "exec")
blocked = ("requests", "yaml", "github", "azure")
for node in ast.walk(tree):
    if isinstance(node, ast.Import):
        for alias in node.names:
            if alias.name.split(".")[0] in blocked:
                raise SystemExit("non-stdlib third-party import: %s" % alias.name)
    if isinstance(node, ast.ImportFrom):
        module = node.module or ""
        if module.split(".")[0] in blocked:
            raise SystemExit("non-stdlib third-party import: %s" % module)
print(os.path.basename(sys.argv[1]) + " parses")
`
	scriptFile := writeFile(t, t.TempDir(), "parse_canary.py", script)
	for _, name := range []string{"canary.py", "report_canary_failure.py"} {
		scriptPath := filepath.Join(repoRoot(t), "canary", name)
		res := runProcess(python, "", nil, scriptFile, scriptPath)
		if res.code != 0 {
			t.Fatalf("%s parse failed (exit %d):\nstdout: %s\nstderr: %s", name, res.code, res.stdout, res.stderr)
		}
		if !strings.Contains(res.stdout, name+" parses") {
			t.Errorf("%s parse output unexpected: %q", name, res.stdout)
		}
	}
}

func TestCanaryDocsCoverContract(t *testing.T) {
	integration := squashSpace(readRepoText(t, "docs/integration-testing.md"))
	canaryDoc := squashSpace(readRepoText(t, "docs/canary.md"))
	readme := squashSpace(readRepoText(t, "README.md"))

	containsAll(t, "docs/integration-testing.md", integration, []string{
		"Four layers",
		"Required on every PR",
		"Fixture prompts + golden outputs",
		"Ephemeral git repos",
		"Stubbed forge API",
		"One live canary",
		"TestGoldenCaptureFixtureToNote",
		"capture-fixture.json",
		"note-container.golden.json",
		"TestE2EAmendAndRebaseKeepNotes",
		"TestE2ELocalSquashConcatenatesNotes",
		"TestE2EFreshCloneFetchesNoteWithInitRefspec",
		"TestAzureDevOpsHelperUpsertIdempotencyAndMissingNotice",
		"TestGitHubHelperUpsertIdempotencyAndMissingNotice",
		"pull_request_target",
		"same-repo guard",
		"not a required PR check",
		"Capture mapping seam",
		"PROMPTPACKET_UPDATE_GOLDEN",
		"go test ./...",
		"canary.md",
		"STALE CANARY TARGET",
		"stale-target drift preflight",
		"automated tracker issue",
		"simulate_failure",
	})
	containsAll(t, "docs/canary.md", canaryDoc, []string{
		"PROMPTPACKET_BIN",
		"PROMPTPACKET_CANARY_FORGE",
		"PROMPTPACKET_CANARY_POLL_TIMEOUT",
		"PROMPTPACKET_CANARY_POLL_INTERVAL",
		"PROMPTPACKET_CANARY_GITHUB_REPOSITORY",
		"PROMPTPACKET_CANARY_GITHUB_TOKEN",
		"PROMPTPACKET_CANARY_GITHUB_API_URL",
		"PROMPTPACKET_CANARY_GITHUB_GIT_URL",
		"PROMPTPACKET_CANARY_GITHUB_BASE_BRANCH",
		"PROMPTPACKET_CANARY_ADO_ORGANIZATION",
		"PROMPTPACKET_CANARY_ADO_PROJECT",
		"PROMPTPACKET_CANARY_ADO_REPOSITORY",
		"PROMPTPACKET_CANARY_ADO_PAT",
		"PROMPTPACKET_CANARY_ADO_COLLECTION_URI",
		"PROMPTPACKET_CANARY_ADO_GIT_URL",
		"PROMPTPACKET_CANARY_ADO_BASE_BRANCH",
		"PROMPTPACKET_CANARY_ORG_RULES_REPOSITORY",
		"PROMPTPACKET_CANARY_ORG_RULES_TOKEN",
		"PROMPTPACKET_CANARY_ORG_RULES_PATH",
		"PROMPTPACKET_CANARY_ORG_RULES_SOURCE",
		"PROMPTPACKET_CANARY_ORG_RULES_COMMIT",
		"PROMPTPACKET_CANARY_ORG_RULES_SHA256",
		"Code read/write",
		"test project only",
		"not a tool regression",
		"python3 canary/canary.py",
		"Cleanup (always attempted)",
		"Spoonsk/promptpacket-canary-org-rules",
		"16c22e99063f7c95adfe3b08f84950c6a0c70f5f",
		"e4f47aae914183a22cf8bd84dd82f4c8b7afef573c7f70d0069a588038697e28",
		"ORGONLY_[A-Za-z0-9]{12,}",
		"[REDACTED:token]",
		"ORG REDACTION RULES ARE NOT IN FORCE",
		"Build validation branch policy",
		"Build Service",
		"main repository",
		"GITHUB_TOKEN",
		"Secret",
		"PROMPTPACKET_CANARY_GITHUB_TOKEN",
		"PROMPTPACKET_CANARY_ADO_PAT",
		"Live status",
		"skips cleanly",
		"PROMPTPACKET_CANARY_SUMMARY_FILE",
		"PROMPTPACKET_CANARY_SIMULATE_FAILURE",
		"Target copy drift preflight",
		"Refreshing the canary target copies",
		"STALE CANARY TARGET",
		"CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/promptpacket ./cmd/promptpacket",
		"CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o bin/promptpacket.exe ./cmd/promptpacket",
		"gastjosephj/Testing/basic-bio-page",
		"PROMPTPACKET_BIN=bin/promptpacket.exe",
		"PROMPTPACKET_VIEW` unset or `table",
		"canary-failure-reporter",
		"Live canary failing (automated tracker)",
		"<!-- promptpacket-canary-failure-tracker -->",
		"issues: write",
		"simulated canary failure (manual dispatch input)",
		"state_reason: completed",
		"simulate_failure=true",
	})
	containsAll(t, "README.md", readme, []string{
		"docs/integration-testing.md",
		"docs/canary.md",
	})
}
