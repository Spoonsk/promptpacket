package capture

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// These small helpers keep harness-native environment lookups (OpenCode's
// XDG_DATA_HOME / OPENCODE_DB and OS home resolution) isolated so tests can pass
// explicit paths/overrides without a broader environment configuration layer.
var (
	getenvFunc          = os.Getenv
	userHomeDir         = os.UserHomeDir
	workspaceStorageEnv = os.Getenv
)

var (
	errPathNonLocal = errors.New("non-local UNC/device path rejected on Windows")
	errFileTooLarge = errors.New("file exceeds bounded read limit")
)

func openCodeEnv(key string) string {
	return getenvFunc(key)
}

// isNonLocalWindowsPath reports whether p is a Windows UNC/device namespace
// path (leading \\ or //, including \\?\ and \\?\UNC\ forms). Such paths can
// point at network shares or devices and are rejected before any filesystem
// access on Windows. On other platforms it is always false.
func isNonLocalWindowsPath(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	p = strings.TrimSpace(p)
	return len(p) >= 2 && (p[0] == '\\' || p[0] == '/') && (p[1] == '\\' || p[1] == '/')
}

// readFileBounded reads a regular local file with a hard byte cap. It rejects
// Windows UNC/device paths before opening, rejects non-regular files, and reads
// at most maxBytes+1 bytes so an oversized or growing file never unbounds the
// commit path.
func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("empty path")
	}
	if isNonLocalWindowsPath(path) {
		return nil, errPathNonLocal
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, errFileTooLarge
	}
	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes+1)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, errFileTooLarge
	}
	return data, nil
}

func isReadableDir(path string) bool {
	if strings.TrimSpace(path) == "" || isNonLocalWindowsPath(path) {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_, rerr := f.Readdirnames(1)
	_ = f.Close()
	return rerr == nil || errors.Is(rerr, io.EOF)
}

// defaultCopilotWorkspaceStorageRootRaw returns the OS-default VS Code
// workspaceStorage path before local-path validation. Callers that need to
// distinguish a rejected UNC default from an absent install use this and then
// check isNonLocalWindowsPath.
func defaultCopilotWorkspaceStorageRootRaw() string {
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	switch runtime.GOOS {
	case "windows":
		appData := strings.TrimSpace(workspaceStorageEnv("APPDATA"))
		if appData == "" {
			return ""
		}
		return filepath.Join(appData, "Code", "User", "workspaceStorage")
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Code", "User", "workspaceStorage")
	default:
		if xdg := strings.TrimSpace(workspaceStorageEnv("XDG_CONFIG_HOME")); xdg != "" {
			return filepath.Join(filepath.FromSlash(xdg), "Code", "User", "workspaceStorage")
		}
		return filepath.Join(home, ".config", "Code", "User", "workspaceStorage")
	}
}

func defaultCopilotWorkspaceStorageRoot() string {
	p := defaultCopilotWorkspaceStorageRootRaw()
	if p == "" || isNonLocalWindowsPath(p) {
		return ""
	}
	return p
}

// appLooksRemoteContainer reports whether the hook environment is likely a dev
// container / Remote-SSH host where default host IDE storage discovery cannot
// succeed. Used only to make the missing-visibility warning loud in that
// topology; it never changes behavior or enables network access.
func appLooksRemoteContainer() bool {
	for _, k := range []string{"REMOTE_CONTAINERS", "DEVCONTAINER", "VSCODE_REMOTE_NAME"} {
		if strings.TrimSpace(workspaceStorageEnv(k)) != "" {
			return true
		}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	return false
}
