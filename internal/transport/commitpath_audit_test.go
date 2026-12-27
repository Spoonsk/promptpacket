package transport

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCommitPathSourceAuditNoNetworkCalls is a static guard on the commit-path
// hook packages: commit-msg and post-commit must make no network call and must
// not invoke git fetch/ls-remote/remote helpers. Org rules are read from the
// per-clone cache under the common git dir (rulelayers.CheckOrgCache); refresh
// (rulelayers.FetchOrgRules) is an init-only action. The pre-push notes push is
// network by design and lives in HookPrePush, not on the commit path.
func TestCommitPathSourceAuditNoNetworkCalls(t *testing.T) {
	root := goldenRepoRoot(t)
	transportDir := filepath.Join(root, "internal", "transport")
	entries, err := os.ReadDir(transportDir)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		checked++
		path := filepath.Join(transportDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content := strings.ReplaceAll(string(data), "\r\n", "\n")
		for _, forbidden := range []struct {
			what    string
			pattern *regexp.Regexp
		}{
			{"net/http import", regexp.MustCompile(`(?m)^\s*"net(/|")`)},
			{"FetchOrgRules call", regexp.MustCompile(`\bFetchOrgRules\s*\(`)},
			{"org fetch helper", regexp.MustCompile(`rulelayers\.Fetch`)},
			{"git fetch invocation", regexp.MustCompile(`"fetch"`)},
			{"git ls-remote invocation", regexp.MustCompile(`"ls-remote"`)},
		} {
			if forbidden.pattern.MatchString(content) {
				t.Errorf("%s contains %s:\n%s", entry.Name(), forbidden.what, matchingLines(content, forbidden.pattern))
			}
		}
		// A git push invocation is only allowed inside HookPrePush (pre-push is
		// the network-by-design push helper, not the commit path).
		pushPattern := regexp.MustCompile(`"push"`)
		for _, match := range pushPattern.FindAllStringIndex(content, -1) {
			before := content[:match[0]]
			if !strings.Contains(before, "func HookPrePush(") {
				t.Errorf("%s has a git push invocation outside HookPrePush:\n%s", entry.Name(), matchingLines(content, pushPattern))
			}
		}
	}
	if checked == 0 {
		t.Fatal("audit found no transport source files")
	}

	// The rules loader used by the commit path must only read the cache and
	// never call the init-only network fetcher.
	loadPath := filepath.Join(root, "internal", "rulelayers", "load.go")
	loadData, err := os.ReadFile(loadPath)
	if err != nil {
		t.Fatal(err)
	}
	loadContent := strings.ReplaceAll(string(loadData), "\r\n", "\n")
	for _, forbidden := range []struct {
		what    string
		pattern *regexp.Regexp
	}{
		{"net import", regexp.MustCompile(`(?m)^\s*"net(/|")`)},
		{"FetchOrgRules call", regexp.MustCompile(`\bFetchOrgRules\s*\(`)},
		{"git fetch invocation", regexp.MustCompile(`"fetch"`)},
	} {
		if forbidden.pattern.MatchString(loadContent) {
			t.Errorf("rulelayers/load.go contains %s:\n%s", forbidden.what, matchingLines(loadContent, forbidden.pattern))
		}
	}
	if !strings.Contains(loadContent, "CheckOrgCache(") {
		t.Error("rulelayers/load.go no longer loads org rules from the per-clone cache")
	}
}

func matchingLines(content string, pattern *regexp.Regexp) string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		if pattern.MatchString(line) {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}
