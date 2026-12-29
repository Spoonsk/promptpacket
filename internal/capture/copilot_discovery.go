package capture

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

// copilotCursor is the provider-owned per-conversation cursor/file identity JSON
// stored opaquely in ConversationState.Cursor. FilePath is local-only metadata
// (never prompt content).
type copilotCursor struct {
	FilePath            string `json:"filePath,omitempty"`
	FileSize            int64  `json:"fileSize,omitempty"`
	FileModTimeUnixNano int64  `json:"fileModTimeUnixNano,omitempty"`
	LastRequestID       string `json:"lastRequestId,omitempty"`
	LastSequence        int    `json:"lastSequence,omitempty"`
}

// resolveCopilotOverrides combines caller-supplied discovery locations with
// the local per-clone git config override and merges/deduplicates them. Values
// may optionally carry the SpecStory-style "copilotide:" prefix. Non-local
// Windows UNC/device paths and empty values are rejected with value-free
// warnings and matching fixes; errors are warn-only (never commit blockers).
func resolveCopilotOverrides(ctx context.Context, repo gitutil.Repo, explicit []string) (overrides []string, configured bool, warnings []string, fixes []string) {
	display := "VS Code user-data directory"
	add := func(raw string, fromConfig bool) {
		v := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(v), copilotCLIExplicitPrefix) {
			return // Copilot CLI session-store location, handled by the session-store source
		}
		prefix := false
		if strings.HasPrefix(strings.ToLower(v), "copilotide:") {
			prefix = true
			v = strings.TrimSpace(v[len("copilotide:"):])
			if v == "" {
				warnings = append(warnings, CopilotUserDataDirConfigKey+" has an empty value after the copilotide: prefix; ignored")
				fixes = append(fixes, "Set "+CopilotUserDataDirConfigKey+" to the local parent of VS Code's User directory (no empty copilotide: prefix) or remove the empty local git config value")
				return
			}
		}
		if v == "" {
			if fromConfig || prefix {
				warnings = append(warnings, CopilotUserDataDirConfigKey+" has an empty value; ignored")
				fixes = append(fixes, "Set "+CopilotUserDataDirConfigKey+" to the local parent of VS Code's User directory or remove the empty local git config value")
			}
			return
		}
		if isNonLocalWindowsPath(v) {
			warnings = append(warnings, "configured "+display+" override is a non-local UNC/device path; rejected (local paths only)")
			fixes = append(fixes, "Set "+CopilotUserDataDirConfigKey+" to a local mounted path (the parent of User); Windows UNC/device paths are rejected before any filesystem access")
			return
		}
		v = filepath.FromSlash(v)
		for _, seen := range overrides {
			if pathsEqual(seen, v) {
				return
			}
		}
		overrides = append(overrides, v)
	}
	for _, v := range explicit {
		configured = true
		add(v, false)
	}
	hasRepo := strings.TrimSpace(repo.Root) != "" || strings.TrimSpace(repo.GitDir) != ""
	if hasRepo {
		values, err := repo.ConfigGetAllContext(ctx, CopilotUserDataDirConfigKey)
		if err != nil {
			if ctx.Err() == nil {
				warnings = append(warnings, "could not read "+CopilotUserDataDirConfigKey+" from local git config; VS Code session override ignored (default discovery still runs)")
				fixes = append(fixes, "Check the repository's local git configuration and set "+CopilotUserDataDirConfigKey+" to the local parent of VS Code's User directory if needed")
			}
		} else {
			for _, v := range values {
				configured = true
				add(v, true)
			}
		}
	}
	return overrides, configured, warnings, fixes
}

// CopilotWorkspaceStorageRoots resolves the VS Code workspaceStorage roots to
// search from validated configured overrides: append User/workspaceStorage, or
// accept a path already ending in workspaceStorage. Default OS discovery is
// used only when no override was configured. Missing configured override roots
// are reported separately so callers can warn loudly as a missing log.
func CopilotWorkspaceStorageRoots(overrides []string) (roots []string, missingOverrides []string, defaultRoot string) {
	return copilotWorkspaceStorageRoots(overrides, len(overrides) > 0)
}

func copilotWorkspaceStorageRoots(overrides []string, overrideConfigured bool) (roots []string, missingOverrides []string, defaultRoot string) {
	addRoot := func(p string) {
		if p == "" {
			return
		}
		for _, seen := range roots {
			if pathsEqual(seen, p) {
				return
			}
		}
		roots = append(roots, p)
	}
	for _, raw := range overrides {
		v := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(v), "copilotide:") {
			v = strings.TrimSpace(v[len("copilotide:"):])
		}
		if v == "" {
			continue
		}
		if isNonLocalWindowsPath(v) {
			missingOverrides = append(missingOverrides, "(non-local UNC/device path rejected)")
			continue
		}
		v = filepath.FromSlash(v)
		var candidate string
		if strings.EqualFold(filepath.Base(v), "workspaceStorage") {
			candidate = filepath.Clean(v)
		} else {
			candidate = filepath.Join(filepath.Clean(v), "User", "workspaceStorage")
		}
		if isReadableDir(candidate) {
			addRoot(candidate)
		} else {
			missingOverrides = append(missingOverrides, candidate)
		}
	}
	defaultRoot = defaultCopilotWorkspaceStorageRoot()
	if !overrideConfigured && defaultRoot != "" && isReadableDir(defaultRoot) {
		addRoot(defaultRoot)
	}
	return roots, missingOverrides, defaultRoot
}

type copilotDiscovery struct {
	overrides           []string
	overrideConfigured  bool
	roots               []string
	missingOverrides    []string
	defaultRoot         string
	defaultRootRejected bool
	warnings            []string
	fixes               []string
}

func discoverCopilotLocations(ctx context.Context, pOpts ProviderOptions) copilotDiscovery {
	var d copilotDiscovery
	d.overrides, d.overrideConfigured, d.warnings, d.fixes = resolveCopilotOverrides(ctx, pOpts.Repo, pOpts.ExplicitLocations)
	d.roots, d.missingOverrides, d.defaultRoot = copilotWorkspaceStorageRoots(d.overrides, d.overrideConfigured)
	rawDefault := defaultCopilotWorkspaceStorageRootRaw()
	if !d.overrideConfigured && rawDefault != "" && isNonLocalWindowsPath(rawDefault) {
		d.defaultRootRejected = true
		d.warnings = append(d.warnings, "VS Code default workspaceStorage path is a non-local UNC/device path; rejected (missing log for Copilot)")
		d.fixes = append(d.fixes, "Set the local per-clone git config "+CopilotUserDataDirConfigKey+" to a local mounted VS Code user-data directory (the parent of User); Windows UNC/device paths are rejected")
	}
	for _, p := range d.missingOverrides {
		if strings.HasPrefix(p, "(") {
			continue // already explained by a non-local rejection warning
		}
		d.warnings = append(d.warnings, "copilotide: configured VS Code user-data override path is missing or unreadable: "+p+" (missing log for this source; mount the host User-data directory and set "+CopilotUserDataDirConfigKey+")")
		d.fixes = append(d.fixes, "Mount the host VS Code user-data directory (the parent of User) and set local config: git config --local --add "+CopilotUserDataDirConfigKey+" <mount>/Code; in a dev container or Remote-SSH checkout the hooks read that mount for workspaceStorage")
	}
	return d
}

func (d copilotDiscovery) searchRoots() []string {
	out := make([]string, 0, len(d.roots))
	for _, r := range d.roots {
		skip := false
		for _, m := range d.missingOverrides {
			if pathsEqual(m, r) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, r)
		}
	}
	return out
}

func copilotMissingLogFix() string {
	return "Mount the host VS Code user-data directory (the parent of User) and set local config: git config --local --add " + CopilotUserDataDirConfigKey + " <mount>/Code; in a dev container or Remote-SSH checkout the hooks read that mount for workspaceStorage"
}
