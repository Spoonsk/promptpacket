package capture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// copilotWorkspaceMatch is one VS Code workspaceStorage entry that belongs to
// the repository being captured.
type copilotWorkspaceMatch struct {
	ID             string
	Dir            string
	WorkspaceRoots []string
	Direct         bool
}

type copilotWorkspaceJSON struct {
	Workspace string `json:"workspace,omitempty"`
	Folder    string `json:"folder,omitempty"`
}

type copilotSessionFile struct {
	Path        string
	Size        int64
	ModTimeNano int64
}

// findCopilotWorkspaces searches VS Code workspaceStorage roots for workspace
// entries whose folder (or multi-root workspace file folders) belongs to
// repoRoot. It supports local file:// URIs, vscode-remote:// SSH/tunnel/
// dev-container URIs (direct path when the container/host path matches, or
// basename fallback for remote paths), and local multi-root .code-workspace
// files. Adapted from SpecStory's vscode/workspace.go matching rules
// (Apache-2.0, tag v2.17.0; see specstory/NOTICE.md), without net/url and
// without any app-launch/mint/state-database writes.
func findCopilotWorkspaces(ctx context.Context, storageRoots []string, repoRoot string) ([]copilotWorkspaceMatch, []string, error) {
	var matches []copilotWorkspaceMatch
	var warnings []string
	for _, root := range storageRoots {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if isNonLocalWindowsPath(root) {
			warnings = append(warnings, "copilotide: skipped a workspace storage root that is a non-local UNC/device path")
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			warnings = append(warnings, "copilotide: workspace storage path is not readable: "+root)
			continue
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if !entry.IsDir() {
				continue
			}
			wsDir := filepath.Join(root, entry.Name())
			wsJSONPath := filepath.Join(wsDir, "workspace.json")
			data, rerr := readFileBounded(wsJSONPath, maxWorkspaceMetadataBytes)
			if rerr != nil {
				continue
			}
			var ws copilotWorkspaceJSON
			if json.Unmarshal(data, &ws) != nil {
				continue
			}
			uri := strings.TrimSpace(ws.Workspace)
			if uri == "" {
				uri = strings.TrimSpace(ws.Folder)
			}
			if uri == "" {
				continue
			}
			if decoded, derr := decodeURI(uri); derr == nil && isNonLocalWindowsPath(decoded) {
				warnings = append(warnings, "copilotide: skipped a workspace entry whose path is a non-local UNC/device path")
				continue
			}
			matched, direct, roots := matchCopilotWorkspaceURI(uri, repoRoot)
			if !matched {
				continue
			}
			// A matched workspace only yields session reads when chatSessions
			// exists; a workspace without chats is normal.
			chatDir := filepath.Join(wsDir, "chatSessions")
			if !isReadableDir(chatDir) {
				continue
			}
			matches = append(matches, copilotWorkspaceMatch{
				ID:             entry.Name(),
				Dir:            wsDir,
				WorkspaceRoots: roots,
				Direct:         direct,
			})
		}
	}
	return matches, warnings, nil
}

func matchCopilotWorkspaceURI(uri, repoRoot string) (matched, direct bool, roots []string) {
	remote := isRemoteVSCodeURI(uri)
	decoded, err := decodeURI(uri)
	if err != nil || strings.TrimSpace(decoded) == "" {
		return false, false, nil
	}
	if isNonLocalWindowsPath(decoded) || isNonLocalWindowsPath(repoRoot) {
		return false, false, nil
	}
	if remote {
		remotePath := cleanSlashPath(decoded)
		repoSlash := cleanSlashPath(repoRoot)
		rootPath := decoded
		if strings.HasSuffix(strings.ToLower(rootPath), ".code-workspace") {
			rootPath = filepath.Dir(rootPath)
		}
		if slashPathEqual(remotePath, repoSlash) {
			return true, true, []string{filepath.Clean(decoded)}
		}
		if slashPathContains(remotePath, repoSlash) || slashPathContains(repoSlash, remotePath) {
			// A remote workspace URI inside/around the repository path: resolve
			// affected-file evidence rather than treating a multi-root workspace
			// file or nested folder as an unconditional single-repo match.
			return true, false, []string{filepath.Clean(rootPath)}
		}
		// SSH / tunnel / dev-container workspace paths can differ from the
		// local/container checkout path; the folder basename is the only safe
		// signal for a remote URI (never used for local file:// URIs).
		if basenameOfPath(decoded) != "" && strings.EqualFold(basenameOfPath(decoded), basenameOfPath(repoRoot)) {
			return true, false, []string{filepath.Clean(decoded)}
		}
		return false, false, nil
	}

	// Remote workspace.json "workspace" field may still be local (file:// or a
	// plain path); read a saved .code-workspace file when present.
	workspaceRoots, ok := copilotWorkspaceFileFolders(decoded)
	if ok {
		var localRoots []string
		for _, root := range workspaceRoots {
			if root != "" && !isNonLocalWindowsPath(root) {
				localRoots = append(localRoots, root)
			}
		}
		workspaceRoots = localRoots
		allInside := len(workspaceRoots) > 0
		for _, root := range workspaceRoots {
			if root == "" || !isWithin(repoRoot, root) {
				allInside = false
			}
		}
		found := false
		for _, root := range workspaceRoots {
			if root == "" {
				continue
			}
			if pathsEqual(root, repoRoot) || isWithin(repoRoot, root) {
				found = true
				break
			}
			if isProperAncestor(root, repoRoot) {
				found = true
			}
		}
		if found {
			if allInside && len(workspaceRoots) > 0 {
				return true, true, workspaceRoots
			}
			return true, false, workspaceRoots
		}
		// Not a multi-root workspace file listing this repo; fall through to the
		// literal URI path comparison (e.g., a single folder URI that happens to
		// end in .code-workspace).
	}

	folder := normalizeAbs(decoded)
	if pathsEqual(folder, repoRoot) || isWithin(repoRoot, folder) {
		return true, true, []string{folder}
	}
	if isProperAncestor(folder, repoRoot) {
		return true, false, []string{folder}
	}
	return false, false, nil
}

func copilotWorkspaceFileFolders(path string) ([]string, bool) {
	if isNonLocalWindowsPath(path) {
		return nil, false
	}
	p := normalizeAbs(path)
	if !strings.HasSuffix(strings.ToLower(p), ".code-workspace") {
		return nil, false
	}
	data, err := readFileBounded(p, maxWorkspaceFileBytes)
	if err != nil {
		return nil, false
	}
	var ws struct {
		Folders []struct {
			Path string `json:"path"`
			URI  string `json:"uri"`
		} `json:"folders"`
	}
	if err := json.Unmarshal(data, &ws); err != nil {
		return nil, false
	}
	base := filepath.Dir(p)
	out := make([]string, 0, len(ws.Folders))
	for _, f := range ws.Folders {
		resolved := ""
		switch {
		case strings.TrimSpace(f.Path) != "":
			resolved = f.Path
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(base, resolved)
			}
			resolved = normalizeAbs(resolved)
		case strings.TrimSpace(f.URI) != "":
			if isRemoteVSCodeURI(f.URI) {
				// Remote folder URIs name another machine/container path; leave
				// unresolved unless the decoded path matches locally below.
				if decoded, derr := decodeURI(f.URI); derr == nil {
					resolved = filepath.Clean(decoded)
				}
			} else if decoded, derr := decodeURI(f.URI); derr == nil && strings.TrimSpace(decoded) != "" {
				resolved = normalizeAbs(decoded)
			}
		}
		out = append(out, resolved)
	}
	return out, true
}

func cleanSlashPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	p = strings.TrimSuffix(p, "/")
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func slashPathEqual(a, b string) bool {
	a, b = cleanSlashPath(a), cleanSlashPath(b)
	return a != "" && a == b
}

func slashPathContains(root, child string) bool {
	r, c := cleanSlashPath(root), cleanSlashPath(child)
	if r == "" || c == "" || r == c {
		return false
	}
	if !strings.HasSuffix(r, "/") {
		r += "/"
	}
	return strings.HasPrefix(c, r)
}

func listCopilotSessionFiles(workspaceDir string) ([]copilotSessionFile, error) {
	if isNonLocalWindowsPath(workspaceDir) {
		return nil, errCopilotNoSessionsDir
	}
	chatDir := filepath.Join(workspaceDir, "chatSessions")
	entries, err := os.ReadDir(chatDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errCopilotNoSessionsDir
		}
		return nil, err
	}
	var files []copilotSessionFile
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.ToLower(entry.Name())
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		info, ierr := entry.Info()
		if ierr != nil {
			continue
		}
		files = append(files, copilotSessionFile{
			Path:        filepath.Join(chatDir, entry.Name()),
			Size:        info.Size(),
			ModTimeNano: info.ModTime().UnixNano(),
		})
	}
	return files, nil
}
