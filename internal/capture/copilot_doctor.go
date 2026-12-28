package capture

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// inspectCopilot is the VS Code/Copilot provider's read-only doctor
// inspection. It returns generic value-free details/warnings/fixes and ahead
// reasons; shared doctor never interprets Copilot cursor JSON.
func inspectCopilot(ctx context.Context, pOpts ProviderOptions) (ProviderInspection, error) {
	out := ProviderInspection{Source: SourceCopilot, Name: "VS Code Copilot"}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	if repoRoot == "" || isNonLocalWindowsPath(repoRoot) {
		out.Details = append(out.Details, "VS Code Copilot workspaceStorage: repository root is unavailable or non-local; capture cannot match workspaces")
		out.Warnings = append(out.Warnings, "copilotide: repository root is unavailable or a non-local UNC/device path; VS Code workspace matching skipped (missing log for Copilot)")
		out.Fixes = append(out.Fixes, "Run doctor from a local repository checkout; Windows UNC/device paths are rejected")
		return out, nil
	}
	discovery := discoverCopilotLocations(ctx, pOpts)
	out.Locations = discovery.roots
	out.Present = len(discovery.roots) > 0
	out.Warnings = append(out.Warnings, discovery.warnings...)
	out.Fixes = append(out.Fixes, discovery.fixes...)

	if len(discovery.roots) == 0 {
		out.Details = append(out.Details, "VS Code Copilot workspaceStorage: no location found (VS Code not installed or storage not visible)")
	} else {
		out.Details = append(out.Details, fmt.Sprintf("VS Code Copilot workspaceStorage: %s (override(s) configured: %s)", strings.Join(discovery.roots, ", "), providerBoolLabel(discovery.overrideConfigured)))
	}
	for _, p := range discovery.missingOverrides {
		if strings.HasPrefix(p, "(") {
			continue
		}
		out.Details = append(out.Details, "configured VS Code user-data override missing/unreadable: "+p)
	}
	searchRoots := discovery.searchRoots()
	if len(searchRoots) > 0 {
		matches, wsWarnings, err := findCopilotWorkspaces(ctx, searchRoots, repoRoot)
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			out.Warnings = append(out.Warnings, "copilotide: workspace discovery failed; missing log for Copilot")
			out.Fixes = append(out.Fixes, copilotMissingLogFix())
			return out, nil
		}
		if len(wsWarnings) > 0 {
			out.Warnings = append(out.Warnings, wsWarnings...)
			out.Fixes = append(out.Fixes, "Check permissions on the VS Code workspaceStorage path named above or set "+CopilotUserDataDirConfigKey+" to a readable local mount")
		}
		now := pOpts.Now
		if now.IsZero() {
			now = time.Now().UTC()
		}
		for _, m := range matches {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			files, lerr := listCopilotSessionFiles(m.Dir)
			if lerr != nil {
				continue
			}
			out.VisibleCount += len(files)
			for _, f := range files {
				if now.Sub(time.Unix(0, f.ModTimeNano).UTC()) <= recentSessionWindow {
					out.RecentCount++
				}
			}
		}
		out.Details = append(out.Details, fmt.Sprintf("copilotide workspaces matching this repository: %d; session files visible: %d (%d updated in the last 24h)", len(matches), out.VisibleCount, out.RecentCount))
		if len(matches) == 0 && discovery.overrideConfigured && len(discovery.missingOverrides) == 0 {
			out.Warnings = append(out.Warnings, "configured VS Code user-data override did not match a workspace for this repository (missing log for Copilot)")
			out.Fixes = append(out.Fixes, copilotMissingLogFix())
		}
		if len(matches) == 0 && !discovery.overrideConfigured && !discovery.defaultRootRejected && appLooksRemoteContainer() {
			out.Warnings = append(out.Warnings, "VS Code workspaceStorage is not visible for this repository in this Remote-SSH/dev-container environment (set "+CopilotUserDataDirConfigKey+"; missing log for Copilot)")
			out.Fixes = append(out.Fixes, copilotMissingLogFix())
		}
	} else {
		out.Details = append(out.Details, "copilotide workspaces matching this repository: 0; session files visible: 0 (0 updated in the last 24h)")
		if !discovery.overrideConfigured && !discovery.defaultRootRejected && appLooksRemoteContainer() {
			out.Warnings = append(out.Warnings, "VS Code workspaceStorage is not visible for this repository in this Remote-SSH/dev-container environment (set "+CopilotUserDataDirConfigKey+"; missing log for Copilot)")
			out.Fixes = append(out.Fixes, copilotMissingLogFix())
		}
	}

	// Watermark file/cursor checks for Copilot conversations.
	for _, st := range pOpts.Conversations {
		if st.Source != "" && st.Source != SourceCopilot {
			continue
		}
		if len(st.Cursor) == 0 {
			continue
		}
		var cursor copilotCursor
		if json.Unmarshal(st.Cursor, &cursor) != nil {
			continue
		}
		file := cursor.FilePath
		if file == "" || isNonLocalWindowsPath(file) {
			continue
		}
		fi, err := os.Stat(file)
		if err != nil {
			out.AheadReasons = append(out.AheadReasons, "capture watermark references a Copilot session file that no longer exists (or is unreadable)")
			continue
		}
		if cursor.FileSize > 0 && fi.Size() < cursor.FileSize {
			out.AheadReasons = append(out.AheadReasons, "capture watermark is ahead of a Copilot session file whose size shrank")
		}
		if cursor.LastSequence > 0 && ctx.Err() == nil {
			if composer, cerr := LoadCopilotSessionFile(file); cerr == nil && composer != nil {
				if cursor.LastSequence > len(composer.Requests) {
					out.AheadReasons = append(out.AheadReasons, "capture watermark request cursor is ahead of the Copilot session file")
				}
			}
		}
	}
	return out, nil
}

func providerBoolLabel(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
