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

func openCodeEnv(key string) string {
	return getenvFunc(key)
}

func isReadableDir(path string) bool {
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

func defaultCopilotWorkspaceStorageRoot() string {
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
