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
	tmp, err := os.MkdirTemp("", "promptreceipts-canary-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "canary: temp dir: %v\n", err)
		os.Exit(1)
	}
	binName := "promptreceipts"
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
	build := exec.Command(goBin, "build", "-o", canaryBinary, "./cmd/promptreceipts")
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
			strings.HasPrefix(upper, "PROMPTRECEIPTS_") {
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

// createTargetBare creates a local bare "canary target" repository with a main
// branch commit and an unrelated base-commit note (to prove cleanup preserves
// notes it did not create).
func createTargetBare(t *testing.T, env []string) (string, string) {
	t.Helper()
	seed := newSeedRepo(t, env)
	baseSHA := commitFile(t, seed, env, "Base commit", "base.txt", "base synthetic fixture\n")
	notePath := writeFile(t, seed, "base-note.json", `{"entries":[]}`+"\n")
	gitOK(t, seed, env, "notes", "--ref", "refs/notes/promptreceipts", "add", "-F", notePath, baseSHA)

	bareParent := t.TempDir()
	bare := filepath.Join(bareParent, "target.git")
	gitOK(t, bareParent, env, "init", "-q", "--bare", "--initial-branch=main", bare)
	gitOK(t, seed, env, "push", "-q", bare, "main")
	gitOK(t, seed, env, "push", "-q", bare, "refs/notes/promptreceipts:refs/notes/promptreceipts")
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
	res := gitResult(t, "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptreceipts", "list")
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
	notes := runProcess("git", "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptreceipts", "list")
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
		note := runProcess("git", "", env, "--git-dir", bare, "notes", "--ref=refs/notes/promptreceipts", "show", obs.branchSHA)
		if note.code == 0 {
			obs.branchNote = note.stdout
		} else {
			obs.errs = append(obs.errs, "notes show: "+note.stderr)
		}
		if wantConfig {
			cfg := runProcess("git", "", env, "--git-dir", bare, "show", obs.branchSHA+":.promptreceipts.json")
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
	return "<!-- promptreceipts-pr-comment -->\n\n" +
		"# promptreceipts review table\n\n" +
		"Range: \"base..head\"\n" +
		"Log state: **present** — 1 entries across 1 conversation(s); notes found: 1.\n\n" +
		"## Prompt/model table\n\n" +
		"| Conversation (short) | Prompt (redacted, quoted data) | Model |\n" +
		"| --- | --- | --- |\n" +
		"| opencode/ses_canary1 | \"" + prompt + "\" | Synthetic Canary Model 0.1 |\n\n" +
		"## Acceptance criteria\n\n" +
		"Acceptance criteria: **missing** — no externally supplied criteria were provided. No verdict; prompt review never invents criteria from the prompt log or PR description.\n\n" +
		"## Verdict\n\n" +
		"No verdict — acceptance criteria missing. Prompt review never invents criteria.\n\n" +
		"Advisory only: prompt review never blocks a PR and never replaces code review.\n"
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
		"PROMPTRECEIPTS_CANARY_FORGE":              "github",
		"PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY":  "canary/repo",
		"PROMPTRECEIPTS_CANARY_GITHUB_TOKEN":       token,
		"PROMPTRECEIPTS_CANARY_GITHUB_API_URL":     apiURL,
		"PROMPTRECEIPTS_CANARY_GITHUB_GIT_URL":     gitURL,
		"PROMPTRECEIPTS_CANARY_GITHUB_BASE_BRANCH": "main",
		"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT":       "5",
		"PROMPTRECEIPTS_CANARY_POLL_INTERVAL":      "0.05",
	})
}

func adoEnv(env []string, collectionURL, gitURL, pat string) []string {
	return withEnv(env, map[string]string{
		"PROMPTRECEIPTS_CANARY_FORGE":              "azuredevops",
		"PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION":   "org",
		"PROMPTRECEIPTS_CANARY_ADO_PROJECT":        "proj",
		"PROMPTRECEIPTS_CANARY_ADO_REPOSITORY":     "repo",
		"PROMPTRECEIPTS_CANARY_ADO_PAT":            pat,
		"PROMPTRECEIPTS_CANARY_ADO_COLLECTION_URI": collectionURL,
		"PROMPTRECEIPTS_CANARY_ADO_GIT_URL":        gitURL,
		"PROMPTRECEIPTS_CANARY_ADO_BASE_BRANCH":    "main",
		"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT":       "5",
		"PROMPTRECEIPTS_CANARY_POLL_INTERVAL":      "0.05",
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
		{"forge absent", baseEnv, "PROMPTRECEIPTS_CANARY_FORGE is not set"},
		{"github missing config", withEnv(baseEnv, map[string]string{"PROMPTRECEIPTS_CANARY_FORGE": "github"}), "PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY"},
		{"github missing token", withEnv(baseEnv, map[string]string{
			"PROMPTRECEIPTS_CANARY_FORGE":             "github",
			"PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY": "canary/repo",
		}), "PROMPTRECEIPTS_CANARY_GITHUB_TOKEN"},
		{"ado missing config", withEnv(baseEnv, map[string]string{"PROMPTRECEIPTS_CANARY_FORGE": "azuredevops"}), "PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION"},
		{"ado missing pat", withEnv(baseEnv, map[string]string{
			"PROMPTRECEIPTS_CANARY_FORGE":            "azuredevops",
			"PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION": "org",
			"PROMPTRECEIPTS_CANARY_ADO_PROJECT":      "proj",
			"PROMPTRECEIPTS_CANARY_ADO_REPOSITORY":   "repo",
		}), "PROMPTRECEIPTS_CANARY_ADO_PAT"},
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
		env := withEnv(baseEnv, map[string]string{"PROMPTRECEIPTS_CANARY_FORGE": "bitbucket"})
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
			"PROMPTRECEIPTS_CANARY_FORGE":             "github",
			"PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY": "not-a-slug",
			"PROMPTRECEIPTS_CANARY_GITHUB_TOKEN":      "fake-token-not-a-secret",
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
			"PROMPTRECEIPTS_CANARY_FORGE":        "github",
			"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT": "not-a-number",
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
			"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT":  "0.4",
			"PROMPTRECEIPTS_CANARY_POLL_INTERVAL": "0.05",
		})
		res := runCanary(t, python, env)
		combined := res.stdout + res.stderr
		if res.code != 1 {
			t.Fatalf("timeout canary exit = %d, want 1; output:\n%s", res.code, combined)
		}
		containsAll(t, "timeout output", combined, []string{"FAIL", "timed out waiting for the promptreceipts PR comment marker"})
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
	const rules = "{\n  \"schemaVersion\": \"promptreceipts-rules/0.1\",\n  \"rules\": [\n    {\n      \"id\": \"canary-org-only-token\",\n      \"pattern\": \"ORGONLY_[A-Za-z0-9]{12,}\",\n      \"type\": \"token\"\n    }\n  ]\n}\n"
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
		"PROMPTRECEIPTS_BIN":                     canaryBinary,
		"PROMPTRECEIPTS_CANARY_ORG_RULES_SOURCE": orgBare,
		"PROMPTRECEIPTS_CANARY_ORG_RULES_COMMIT": orgCommit,
		"PROMPTRECEIPTS_CANARY_ORG_RULES_SHA256": orgDigest,
		"PROMPTRECEIPTS_CANARY_ORG_RULES_PATH":   "rules.json",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_TOKEN":  token,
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
	containsAll(t, "org-rules branch .promptreceipts.json", obs.branchConfig, []string{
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
		"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT":  "0.4",
		"PROMPTRECEIPTS_CANARY_POLL_INTERVAL": "0.05",
	})
	res := runCanary(t, python, env)
	combined := res.stdout + res.stderr
	if res.code != 1 {
		t.Fatalf("ADO timeout exit = %d, want 1; output:\n%s", res.code, combined)
	}
	containsAll(t, "ADO timeout output", combined, []string{"FAIL", "timed out waiting for the promptreceipts PR comment marker"})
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
		"PROMPTRECEIPTS_CANARY_GIT_AUTH_JSON": fmt.Sprintf(`{"entries":[{"host":"github.com","username":"x-access-token","token":"%s"}]}`, token),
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
		"if: github.repository == 'Spoonsk/promptreceipts'",
		"timeout-minutes:",
		"actions/checkout@v7",
		"actions/setup-go@v7",
		"go build",
		"dist/promptreceipts",
		"python3 canary/canary.py",
		"github-canary:",
		"azure-devops-canary:",
		"PROMPTRECEIPTS_BIN: dist/promptreceipts",
		"PROMPTRECEIPTS_CANARY_FORGE: github",
		"PROMPTRECEIPTS_CANARY_FORGE: azuredevops",
		"PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY: Spoonsk/promptreceipts-canary",
		"PROMPTRECEIPTS_CANARY_GITHUB_TOKEN: ${{ secrets.PROMPTRECEIPTS_CANARY_GITHUB_TOKEN }}",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_REPOSITORY: Spoonsk/promptreceipts-canary-org-rules",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_TOKEN: ${{ secrets.PROMPTRECEIPTS_CANARY_GITHUB_TOKEN }}",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_PATH: rules.json",
		"PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION: ${{ vars.PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION }}",
		"PROMPTRECEIPTS_CANARY_ADO_PROJECT: ${{ vars.PROMPTRECEIPTS_CANARY_ADO_PROJECT }}",
		"PROMPTRECEIPTS_CANARY_ADO_REPOSITORY: ${{ vars.PROMPTRECEIPTS_CANARY_ADO_REPOSITORY }}",
		"PROMPTRECEIPTS_CANARY_ADO_PAT: ${{ secrets.PROMPTRECEIPTS_CANARY_ADO_PAT }}",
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
	// Same-repo guard appears once per job.
	if count := strings.Count(yamlText, "if: github.repository == 'Spoonsk/promptreceipts'"); count != 2 {
		t.Errorf("same-repo guard count = %d, want 2", count)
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
perms = data.get("permissions")
if perms != {"contents": "read"}:
    raise SystemExit("unexpected permissions: %r" % (perms,))
jobs = data.get("jobs")
if set(jobs.keys()) != {"github-canary", "azure-devops-canary"}:
    raise SystemExit("unexpected jobs: %r" % (sorted(jobs.keys()),))
for job in jobs.values():
    if job.get("if") != "github.repository == 'Spoonsk/promptreceipts'":
        raise SystemExit("job missing same-repo guard")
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
	scriptPath := filepath.Join(repoRoot(t), "canary", "canary.py")
	script := `import ast, sys
source = open(sys.argv[1], encoding="utf-8").read()
tree = ast.parse(source, filename=sys.argv[1])
compile(source, sys.argv[1], "exec")
for node in ast.walk(tree):
    if isinstance(node, ast.Import):
        for alias in node.names:
            if alias.name in ("requests", "yaml", "github", "azure"):
                raise SystemExit("non-stdlib third-party import: %s" % alias.name)
    if isinstance(node, ast.ImportFrom) and node.module in ("requests", "yaml", "github", "azure"):
        raise SystemExit("non-stdlib third-party import: %s" % node.module)
print("canary.py parses")
`
	scriptFile := writeFile(t, t.TempDir(), "parse_canary.py", script)
	res := runProcess(python, "", nil, scriptFile, scriptPath)
	if res.code != 0 {
		t.Fatalf("canary.py parse failed (exit %d):\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	if !strings.Contains(res.stdout, "canary.py parses") {
		t.Errorf("canary.py parse output unexpected: %q", res.stdout)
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
		"PROMPTRECEIPTS_UPDATE_GOLDEN",
		"go test ./...",
		"canary.md",
	})
	containsAll(t, "docs/canary.md", canaryDoc, []string{
		"PROMPTRECEIPTS_BIN",
		"PROMPTRECEIPTS_CANARY_FORGE",
		"PROMPTRECEIPTS_CANARY_POLL_TIMEOUT",
		"PROMPTRECEIPTS_CANARY_POLL_INTERVAL",
		"PROMPTRECEIPTS_CANARY_GITHUB_REPOSITORY",
		"PROMPTRECEIPTS_CANARY_GITHUB_TOKEN",
		"PROMPTRECEIPTS_CANARY_GITHUB_API_URL",
		"PROMPTRECEIPTS_CANARY_GITHUB_GIT_URL",
		"PROMPTRECEIPTS_CANARY_GITHUB_BASE_BRANCH",
		"PROMPTRECEIPTS_CANARY_ADO_ORGANIZATION",
		"PROMPTRECEIPTS_CANARY_ADO_PROJECT",
		"PROMPTRECEIPTS_CANARY_ADO_REPOSITORY",
		"PROMPTRECEIPTS_CANARY_ADO_PAT",
		"PROMPTRECEIPTS_CANARY_ADO_COLLECTION_URI",
		"PROMPTRECEIPTS_CANARY_ADO_GIT_URL",
		"PROMPTRECEIPTS_CANARY_ADO_BASE_BRANCH",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_REPOSITORY",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_TOKEN",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_PATH",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_SOURCE",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_COMMIT",
		"PROMPTRECEIPTS_CANARY_ORG_RULES_SHA256",
		"Code read/write",
		"test project only",
		"not a tool regression",
		"python3 canary/canary.py",
		"Cleanup (always attempted)",
		"Spoonsk/promptreceipts-canary-org-rules",
		"81d2311cf14a91633007a177d078d7c0e7437387",
		"218ce39e3c51d52e9eaf46d946a9a4886cb306b35f4ac04fe95e6bdcf89eb351",
		"ORGONLY_[A-Za-z0-9]{12,}",
		"[REDACTED:token]",
		"ORG REDACTION RULES ARE NOT IN FORCE",
		"Build validation branch policy",
		"Build Service",
		"main repository",
		"GITHUB_TOKEN",
		"Secret",
		"PROMPTRECEIPTS_CANARY_GITHUB_TOKEN",
		"PROMPTRECEIPTS_CANARY_ADO_PAT",
		"Pending live legs",
		"skips cleanly",
	})
	containsAll(t, "README.md", readme, []string{
		"docs/integration-testing.md",
		"docs/canary.md",
	})
}
