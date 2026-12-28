package capture

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// normalizeAbs returns a cleaned absolute path, resolving symlinks when the
// path exists (matching the IDE/OpenCode realpath association) and falling back
// to the absolute cleaned path when it does not.
func normalizeAbs(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.FromSlash(p)
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = filepath.Clean(p)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

// normalizeOpenCodeDir normalizes a directory stored in OpenCode's SQLite DB
// (forward-slash, potentially Windows drive letters or a different case) for
// comparison with a local repository root.
func normalizeOpenCodeDir(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	// OpenCode stores absolute paths with forward slashes; filepath.FromSlash
	// converts them for local filesystem checks and Abs handles lower-case drive
	// letters on Windows.
	p = filepath.FromSlash(p)
	if runtime.GOOS == "windows" {
		// Force a consistent drive-letter case before Abs/EvalSymlinks.
		if len(p) >= 2 && p[1] == ':' {
			p = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return normalizeAbs(p)
}

func pathKey(p string) string {
	p = filepath.Clean(strings.TrimSpace(p))
	p = strings.TrimSuffix(p, string(os.PathSeparator))
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func pathsEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return pathKey(normalizeAbs(a)) == pathKey(normalizeAbs(b))
}

// isWithin reports whether path is root or a descendant of root.
func isWithin(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rk := pathKey(normalizeAbs(root))
	pk := pathKey(normalizeAbs(path))
	if rk == pk {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(rk, sep) {
		rk += sep
	}
	return strings.HasPrefix(pk, rk)
}

// isProperAncestor reports whether ancestor is a parent directory of path
// (strictly above, not equal).
func isProperAncestor(ancestor, path string) bool {
	if ancestor == "" || path == "" {
		return false
	}
	ak := pathKey(normalizeAbs(ancestor))
	pk := pathKey(normalizeAbs(path))
	if ak == pk {
		return false
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(ak, sep) {
		ak += sep
	}
	return strings.HasPrefix(pk, ak)
}

// relativeInside returns a slash-separated relative path from root to path when
// path is strictly inside root (not root itself).
func relativeInside(root, path string) (string, error) {
	rel, err := filepath.Rel(normalizeAbs(root), normalizeAbs(path))
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("path is not inside root")
	}
	return rel, nil
}

// repoRelative resolves p against workspaceRoot when relative, then returns a
// slash-separated path relative to repoRoot when p is inside repoRoot.
func repoRelative(repoRoot, workspaceRoot, p string) (string, bool) {
	abs := resolveToolPath(workspaceRoot, p)
	if abs == "" {
		return "", false
	}
	if !isWithin(repoRoot, abs) {
		return "", false
	}
	rel, err := filepath.Rel(normalizeAbs(repoRoot), normalizeAbs(abs))
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == "" || strings.HasPrefix(rel, "../") || rel == ".." {
		return "", false
	}
	return rel, true
}

// resolveToolPath turns a tool-reported path (relative or absolute, slash or
// backslash) into an absolute normalized path against the session workspace.
func resolveToolPath(workspaceRoot, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(p), "file://") {
		if decoded, err := decodeURI(p); err == nil && decoded != "" {
			p = decoded
		}
	}
	p = strings.Trim(p, "\"'`")
	if p == "" {
		return ""
	}
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		if workspaceRoot == "" {
			return ""
		}
		p = filepath.Join(normalizeAbs(workspaceRoot), p)
	}
	return normalizeAbs(p)
}

// percentDecode decodes %XX escapes without importing net/url (the commit-path
// source audit forbids net/* outside the documented init-only validator).
func percentDecode(s string, plusAsSpace bool) (string, error) {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' {
			if i+2 >= len(s) {
				return "", fmt.Errorf("invalid percent escape")
			}
			hi, ok1 := fromHex(s[i+1])
			lo, ok2 := fromHex(s[i+2])
			if !ok1 || !ok2 {
				return "", fmt.Errorf("invalid percent escape")
			}
			b.WriteByte(hi<<4 | lo)
			i += 2
			continue
		}
		if plusAsSpace && c == '+' {
			b.WriteByte(' ')
			continue
		}
		b.WriteByte(c)
	}
	return b.String(), nil
}

func fromHex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

func isRemoteVSCodeURI(uri string) bool {
	l := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(l, "vscode-remote://ssh-remote") ||
		strings.HasPrefix(l, "vscode-remote://tunnel") ||
		strings.HasPrefix(l, "vscode-remote://dev-container")
}

// decodeURI converts a VS Code workspace.json URI (file://, vscode-remote://)
// to a filesystem path. Remote SSH/tunnel/dev-container URIs yield the path on
// the remote host/container; callers decide whether that path matches locally
// or falls back to basename matching. Adapted from SpecStory's
// spi.FileURIToPath/ParseVSCodeRemoteURI (Apache-2.0; see specstory/NOTICE.md),
// with net/url removed to keep the commit-path package network-free.
func decodeURI(raw string) (string, error) {
	uri := strings.TrimSpace(raw)
	lower := strings.ToLower(uri)
	switch {
	case strings.HasPrefix(lower, "file://"):
		rest := uri[len("file://"):]
		// Strip authority (empty for file:///..., host for UNC file://host/...).
		host := ""
		pathPart := rest
		if i := strings.Index(rest, "/"); i >= 0 {
			host = rest[:i]
			pathPart = rest[i:]
		} else {
			host = rest
			pathPart = ""
		}
		decoded, err := percentDecode(pathPart, false)
		if err != nil {
			return "", fmt.Errorf("invalid file URI encoding")
		}
		if runtime.GOOS == "windows" && host != "" {
			return `\\` + host + strings.ReplaceAll(decoded, "/", `\`), nil
		}
		if strings.HasPrefix(strings.ToLower(host), "wsl.localhost") || strings.HasPrefix(strings.ToLower(host), "wsl$") {
			if len(decoded) > 1 {
				if idx := strings.Index(decoded[1:], "/"); idx >= 0 {
					return decoded[idx+1:], nil
				}
			}
		}
		return fileURIWindowsPath(decoded), nil
	case strings.HasPrefix(lower, "vscode-remote://"):
		remainder := uri[len("vscode-remote://"):]
		slash := strings.Index(remainder, "/")
		if slash < 0 {
			return "", fmt.Errorf("malformed vscode-remote URI")
		}
		hostRaw := remainder[:slash]
		pathRaw := remainder[slash:]
		host, err := percentDecode(hostRaw, false)
		if err != nil {
			host = hostRaw
		}
		hostLower := strings.ToLower(host)
		supported := false
		for _, h := range []string{"wsl", "ssh-remote", "tunnel", "dev-container"} {
			if hostLower == h || strings.HasPrefix(hostLower, h+"+") {
				supported = true
				break
			}
		}
		if !supported {
			return "", fmt.Errorf("unsupported vscode-remote host")
		}
		decoded, err := percentDecode(pathRaw, false)
		if err != nil {
			return "", fmt.Errorf("invalid vscode-remote URI encoding")
		}
		if runtime.GOOS == "windows" && len(decoded) >= 3 && decoded[0] == '/' && decoded[2] == ':' {
			decoded = decoded[1:]
		}
		return decoded, nil
	case strings.HasPrefix(lower, "vscode-file://"):
		// Electron's vscode-file scheme wraps the same file path after "vscode-".
		return decodeURI(uri[len("vscode-"):])
	default:
		return uri, nil
	}
}

func fileURIWindowsPath(decoded string) string {
	if runtime.GOOS == "windows" && len(decoded) >= 3 && decoded[0] == '/' && decoded[2] == ':' &&
		(('a' <= decoded[1]|0x20) && (decoded[1]|0x20 <= 'z')) {
		return strings.ReplaceAll(decoded[1:], "/", `\`)
	}
	return decoded
}

// basenameOfPath returns the final path component without relying on the host
// OS separator shape (works for Windows and Unix paths cross-platform).
func basenameOfPath(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	if runtime.GOOS == "windows" && len(p) >= 2 && p[1] == ':' {
		p = p[2:]
	}
	return p
}
