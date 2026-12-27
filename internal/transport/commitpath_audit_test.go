package transport

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var commitPathInternalImportPrefix = "github.com/Spoonsk/promptreceipts/"

// TestCommitPathSourceAuditNoNetworkCalls is a static AST guard on the
// commit-path hook packages and their transitive internal import closure:
// commit-msg and post-commit must make no network call and must not invoke git
// fetch/ls-remote/remote helpers. Org rules are read from the per-clone cache
// under the common git dir (rulelayers.CheckOrgCache); the pinned org-rules
// fetch (rulelayers.FetchOrgRules) is an init-only function that is defined in
// rulelayers/org.go but never called from this closure, and its git fetch
// literal must stay inside that function. The pre-push notes push is network
// by design and its "push" literal must stay inside HookPrePush.
//
// Scope/limits are documented in docs/transport.md: this is a source-level
// import/call/literal audit of Go code reachable from internal/transport (plus
// the CLI runHook hook entry), not a full compiler call-graph proof; the
// runtime GIT_TRACE e2e test covers the actual hook git invocations.
func TestCommitPathSourceAuditNoNetworkCalls(t *testing.T) {
	root := goldenRepoRoot(t)
	queue := []string{"internal/transport"}
	visited := map[string]bool{}
	parsedFiles := 0
	sawFetchOrgRulesDef := false
	sawCheckOrgCache := false

	for len(queue) > 0 {
		relDir := queue[0]
		queue = queue[1:]
		if visited[relDir] {
			continue
		}
		visited[relDir] = true
		dir := filepath.Join(root, filepath.FromSlash(relDir))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read package dir %s: %v", relDir, err)
		}
		fset := token.NewFileSet()
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			parsedFiles++

			// 1. Import audit over the transitive internal dependency closure.
			for _, spec := range file.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatalf("%s:%v: invalid import literal %s", entry.Name(), fset.Position(spec.Pos()), spec.Path.Value)
				}
				if importPath == "net" || (strings.HasPrefix(importPath, "net/") && importPath != "net/url") {
					t.Errorf("%s imports network package %q", path, importPath)
				}
				// net/url is allowed only in the init-only org rules pointer
				// validator (URL syntax validation, no network I/O).
				if importPath == "net/url" && (relDir != "internal/rulelayers" || entry.Name() != "org.go") {
					t.Errorf("%s imports %q outside the documented init-only org pointer validator", path, importPath)
				}
				if strings.HasPrefix(importPath, commitPathInternalImportPrefix+"internal/") {
					sub := strings.TrimPrefix(importPath, commitPathInternalImportPrefix+"internal/")
					queue = append(queue, "internal/"+sub)
				}
			}

			// 2. String literals: git fetch/ls-remote/push invocation guards.
			// Collect literals inside each function so the two documented
			// exceptions stay scoped to their function, and literals outside
			// functions are inspected as package/global declarations.
			checkLiteral := func(lit, funcName string) {
				switch lit {
				case "fetch":
					if !(relDir == "internal/rulelayers" && entry.Name() == "org.go" && funcName == "FetchOrgRules") {
						t.Errorf("%s (%s) contains git fetch literal outside FetchOrgRules", path, funcName)
					}
				case "ls-remote":
					t.Errorf("%s (%s) contains git ls-remote literal", path, funcName)
				case "push":
					if !(relDir == "internal/transport" && entry.Name() == "hooks.go" && funcName == "HookPrePush") {
						t.Errorf("%s (%s) contains git push literal outside HookPrePush", path, funcName)
					}
				}
			}
			checkLiterals := func(node ast.Node, funcName string) {
				ast.Inspect(node, func(n ast.Node) bool {
					lit, ok := n.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						return true
					}
					value, err := strconv.Unquote(lit.Value)
					if err == nil {
						checkLiteral(value, funcName)
					}
					return true
				})
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if ok {
					if relDir == "internal/rulelayers" && entry.Name() == "org.go" && fn.Name.Name == "FetchOrgRules" && fn.Recv == nil {
						sawFetchOrgRulesDef = true
					}
					checkLiterals(fn.Body, fn.Name.Name)
					continue
				}
				checkLiterals(decl, "")
			}

			// 3. No call to the init-only org-rules fetcher anywhere in the
			// commit-path closure; the loader must still read the cache.
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					if fun.Name == "FetchOrgRules" {
						t.Errorf("%s calls FetchOrgRules on the commit-path closure", path)
					}
					if fun.Name == "CheckOrgCache" {
						sawCheckOrgCache = true
					}
				case *ast.SelectorExpr:
					if fun.Sel.Name == "FetchOrgRules" {
						t.Errorf("%s calls FetchOrgRules on the commit-path closure", path)
					}
					if fun.Sel.Name == "CheckOrgCache" {
						sawCheckOrgCache = true
					}
				}
				return true
			})
		}
	}
	if parsedFiles == 0 {
		t.Fatal("audit scanned no source files")
	}
	if !sawFetchOrgRulesDef {
		t.Fatal("init-only FetchOrgRules definition not found in rulelayers/org.go; audit needs updating")
	}
	if !sawCheckOrgCache {
		t.Fatal("commit-path closure no longer reads the org rules cache via CheckOrgCache")
	}

	// 4. CLI hook entry path: runHook must only dispatch to the transport hook
	// functions and must not call setup/init work or FetchOrgRules.
	cliPath := filepath.Join(root, "internal", "cli", "cli.go")
	fset := token.NewFileSet()
	cliFile, err := parser.ParseFile(fset, cliPath, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", cliPath, err)
	}
	var runHook *ast.FuncDecl
	for _, decl := range cliFile.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "runHook" {
			runHook = fn
			break
		}
	}
	if runHook == nil {
		t.Fatal("internal/cli/cli.go runHook function not found")
	}
	dispatched := map[string]bool{}
	ast.Inspect(runHook.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			switch x.Sel.Name {
			case "HookCommitMsg", "HookPostCommit", "HookPrePush":
				dispatched[x.Sel.Name] = true
			case "FetchOrgRules":
				t.Errorf("runHook references FetchOrgRules")
			}
			if ident, ok := x.X.(*ast.Ident); ok && ident.Name == "setup" {
				t.Errorf("runHook references setup init package on the commit hook path")
			}
		case *ast.Ident:
			if x.Name == "FetchOrgRules" {
				t.Errorf("runHook references FetchOrgRules")
			}
		}
		return true
	})
	for _, name := range []string{"HookCommitMsg", "HookPostCommit", "HookPrePush"} {
		if !dispatched[name] {
			t.Errorf("runHook no longer dispatches to transport.%s", name)
		}
	}
}
