package capture

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
)

// DoctorInspectOptions controls read-only capture diagnostics for `doctor`.
type DoctorInspectOptions struct {
	Repo                gitutil.Repo
	CommonGitDir        string
	Now                 time.Time
	StaleWindowDays     int
	OpenCodeDBPath      string
	CopilotUserDataDirs []string
}

// DoctorInspection is the value-free, read-only capture diagnostic snapshot.
// It never contains prompt, reasoning or tool text.
type DoctorInspection struct {
	OpenCodePath              string
	OpenCodeFound             bool
	OpenCodeVisibleSessions   int
	OpenCodeRecentSessions    int
	OpenCodeUnreadable        bool
	OpenCodeUnreadableReason  string
	OpenCodeMissingConfigured bool

	CopilotStorageRoots            []string
	CopilotOverridesConfigured     bool
	CopilotMissingOverridePaths    []string
	CopilotWorkspacesMatched       int
	CopilotSessionFiles            int
	CopilotRecentSessionFiles      int
	CopilotStorageVisibleElsewhere bool

	WatermarkPath          string
	WatermarkExists        bool
	WatermarkInvalid       bool
	WatermarkConversations int
	WatermarkUpdatedAt     string
	WatermarkAge           time.Duration
	WatermarkStale         bool
	WatermarkAhead         bool
	AheadReasons           []string

	Warnings []string
}

const recentSessionWindow = 24 * time.Hour

// InspectForDoctor performs read-only capture diagnostics for doctor: harness
// session locations, recent sessions visible, watermark sanity (valid, not
// stale/stuck, not ahead of session data), and configured override visibility.
// It writes nothing and never opens org caches/network.
func InspectForDoctor(ctx context.Context, opts DoctorInspectOptions) DoctorInspection {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	now := opts.Now.UTC()
	common := strings.TrimSpace(opts.CommonGitDir)
	if common == "" {
		common = opts.Repo.CommonGitDirContext(ctx)
	}
	out := DoctorInspection{
		WatermarkPath: WatermarkPath(common),
	}
	repoRoot := normalizeAbs(opts.Repo.Root)

	// Watermark first (also needed for ahead/stale checks).
	wm, exists, wmErr := LoadWatermark(common)
	out.WatermarkExists = exists
	if wmErr != nil {
		out.WatermarkInvalid = true
		out.Warnings = append(out.Warnings, "capture watermark is invalid or unreadable ("+wmErr.Error()+"); capture will reprocess sessions safely on the next commit (at-least-once)")
	} else if wm != nil {
		out.WatermarkConversations = len(wm.Conversations)
	}
	if exists && wm != nil {
		updated := wm.UpdatedAt
		if strings.TrimSpace(updated) == "" {
			updated = wm.LastSyncAt
		}
		out.WatermarkUpdatedAt = updated
		if strings.TrimSpace(updated) != "" {
			if ts, err := time.Parse(time.RFC3339Nano, updated); err == nil {
				age := now.Sub(ts.UTC())
				out.WatermarkAge = age
				if age < -5*time.Minute {
					out.WatermarkAhead = true
					out.AheadReasons = append(out.AheadReasons, "capture watermark timestamp is in the future")
				}
				if opts.StaleWindowDays > 0 {
					staleAfter := time.Duration(opts.StaleWindowDays) * 24 * time.Hour
					if age > staleAfter {
						out.WatermarkStale = true
						out.Warnings = append(out.Warnings, "capture watermark is stale (last updated "+updated+"; older than the stale window)")
					}
				}
			}
		} else if exists {
			out.Warnings = append(out.Warnings, "capture watermark has no updated timestamp (cannot tell whether capture is stuck)")
		}
	}

	// OpenCode location + visible/recent sessions + watermark ahead checks.
	dbPath, inMemory, perr := ResolveOpenCodeDBPath(opts.OpenCodeDBPath)
	out.OpenCodePath = dbPath
	if perr != nil {
		out.OpenCodeUnreadable = true
		out.OpenCodeUnreadableReason = "OpenCode session database path could not be resolved"
		out.Warnings = append(out.Warnings, "OpenCode session location could not be resolved: "+out.OpenCodeUnreadableReason)
	} else if inMemory {
		out.OpenCodeUnreadableReason = "in-memory only (OPENCODE_DB=:memory:)"
		out.Warnings = append(out.Warnings, "OpenCode session database is configured in-memory only; no OpenCode session data is readable")
	} else {
		if _, statErr := os.Stat(dbPath); statErr != nil {
			if strings.TrimSpace(os.Getenv("OPENCODE_DB")) != "" || strings.TrimSpace(opts.OpenCodeDBPath) != "" {
				out.OpenCodeMissingConfigured = true
				out.Warnings = append(out.Warnings, "configured OpenCode session database path is missing or inaccessible (missing log for OpenCode)")
			}
		} else {
			out.OpenCodeFound = true
			info, ocErr := inspectOpenCodeForDoctor(ctx, dbPath, repoRoot, now, opts.StaleWindowDays, wm)
			if ocErr != nil {
				out.OpenCodeUnreadable = true
				out.OpenCodeUnreadableReason = ocErr.Error()
				out.Warnings = append(out.Warnings, "OpenCode session database is unreadable or unsupported: "+ocErr.Error())
			} else {
				out.OpenCodeVisibleSessions = info.visible
				out.OpenCodeRecentSessions = info.recent
				for _, r := range info.ahead {
					out.WatermarkAhead = true
					out.AheadReasons = append(out.AheadReasons, r)
				}
			}
		}
	}

	// Copilot discovery + recent session files + watermark file cursor checks.
	overrides, overrideWarnings := resolveCopilotOverrides(ctx, Options{Repo: opts.Repo, CopilotUserDataDirs: opts.CopilotUserDataDirs})
	out.Warnings = append(out.Warnings, overrideWarnings...)
	out.CopilotOverridesConfigured = len(overrides) > 0
	roots, missingOverrides, _ := CopilotWorkspaceStorageRoots(overrides)
	out.CopilotStorageRoots = roots
	out.CopilotMissingOverridePaths = missingOverrides
	if len(missingOverrides) > 0 {
		for _, p := range missingOverrides {
			out.Warnings = append(out.Warnings, "configured VS Code user-data override path is missing or unreadable: "+p+" (missing log for Copilot; mount host User-data dir and set "+CopilotUserDataDirConfigKey+")")
		}
	}
	searchRoots := make([]string, 0, len(roots))
	for _, r := range roots {
		skip := false
		for _, m := range missingOverrides {
			if pathsEqual(m, r) {
				skip = true
				break
			}
		}
		if !skip {
			searchRoots = append(searchRoots, r)
		}
	}
	if len(searchRoots) > 0 && repoRoot != "" {
		matches, wsWarnings, err := findCopilotWorkspaces(ctx, searchRoots, repoRoot)
		if err == nil {
			out.CopilotWorkspacesMatched = len(matches)
			out.Warnings = append(out.Warnings, wsWarnings...)
			for _, m := range matches {
				files, lerr := listCopilotSessionFiles(m.Dir)
				if lerr != nil {
					continue
				}
				out.CopilotSessionFiles += len(files)
				for _, f := range files {
					if now.Sub(time.Unix(0, f.ModTimeNano).UTC()) <= recentSessionWindow {
						out.CopilotRecentSessionFiles++
					}
				}
			}
		}
	}
	if out.CopilotWorkspacesMatched == 0 && !out.CopilotOverridesConfigured && len(roots) > 0 && appLooksRemoteContainer() {
		out.Warnings = append(out.Warnings, "VS Code workspaceStorage is not visible for this repository in this Remote-SSH/dev-container environment (set "+CopilotUserDataDirConfigKey+"; missing log for Copilot)")
	}
	if out.CopilotOverridesConfigured && out.CopilotWorkspacesMatched == 0 && len(missingOverrides) == 0 {
		out.Warnings = append(out.Warnings, "configured VS Code user-data override did not match a workspace for this repository (missing log for Copilot)")
	}

	if wm != nil && exists {
		for _, st := range wm.Conversations {
			if st.Source != SourceCopilot || st.Copilot == nil {
				continue
			}
			file := st.Copilot.FilePath
			if file == "" {
				continue
			}
			fi, err := os.Stat(file)
			if err != nil {
				out.WatermarkAhead = true
				out.AheadReasons = append(out.AheadReasons, "capture watermark references a Copilot session file that no longer exists (or is unreadable)")
				continue
			}
			if st.Copilot.FileSize > 0 && fi.Size() < st.Copilot.FileSize {
				out.WatermarkAhead = true
				out.AheadReasons = append(out.AheadReasons, "capture watermark is ahead of a Copilot session file whose size shrank")
			}
			if st.Copilot.LastSequence > 0 && ctx.Err() == nil {
				if composer, cerr := LoadCopilotSessionFile(file); cerr == nil && composer != nil {
					if st.Copilot.LastSequence > len(composer.Requests) {
						out.WatermarkAhead = true
						out.AheadReasons = append(out.AheadReasons, "capture watermark request cursor is ahead of the Copilot session file")
					}
				}
			}
		}
	}
	if out.WatermarkAhead {
		out.Warnings = append(out.Warnings, "capture watermark is ahead of reality: "+strings.Join(out.AheadReasons, "; "))
	}
	if out.WatermarkInvalid {
		// Already warned above.
	}
	return out
}

type opencodeDoctorInfo struct {
	visible int
	recent  int
	ahead   []string
}

func inspectOpenCodeForDoctor(ctx context.Context, dbPath, repoRoot string, now time.Time, staleWindowDays int, wm *Watermark) (opencodeDoctorInfo, error) {
	var info opencodeDoctorInfo
	db, err := sql.Open("sqlite", openCodeDSN(dbPath))
	if err != nil {
		return info, errors.New("OpenCode session database could not be opened")
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()
	var tableCount int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN (?, ?)`,
		openCodeSessionTable, openCodeMessageTable).Scan(&tableCount); err != nil {
		if ctx.Err() != nil {
			return info, errors.New("OpenCode database inspection timed out")
		}
		return info, errors.New("OpenCode session database is unreadable or has an unsupported schema (OpenCode 2.0.14+ session_v2/session_message required)")
	}
	if tableCount != 2 {
		return info, errors.New("OpenCode session database is unreadable or has an unsupported schema (OpenCode 2.0.14+ session_v2/session_message required)")
	}
	rows, qerr := db.QueryContext(ctx,
		`SELECT id, IFNULL(directory, ''), time_updated FROM session_v2 WHERE parent_id IS NULL`)
	if qerr != nil {
		if ctx.Err() != nil {
			return info, errors.New("OpenCode database inspection timed out")
		}
		return info, errors.New("OpenCode session database could not be queried")
	}
	relevant := map[string]bool{}
	updated := map[string]int64{}
	for rows.Next() {
		var id, directory string
		var timeUpdated int64
		if rows.Scan(&id, &directory, &timeUpdated) != nil {
			continue
		}
		dir := normalizeOpenCodeDir(directory)
		if dir == "" || repoRoot == "" {
			continue
		}
		if pathsEqual(dir, repoRoot) || isWithin(repoRoot, dir) || isProperAncestor(dir, repoRoot) {
			relevant[id] = true
			updated[id] = timeUpdated
			info.visible++
			ts := time.UnixMilli(timeUpdated).UTC()
			if timeUpdated > 0 && now.Sub(ts) <= recentSessionWindow {
				info.recent++
			}
		}
	}
	rows.Close()

	if wm != nil {
		for _, st := range wm.Conversations {
			if st.Source != SourceOpenCode || st.OpenCode == nil {
				continue
			}
			sessionID := st.ConversationID
			var maxSeq, msgCount int64
			if err := db.QueryRowContext(ctx,
				`SELECT IFNULL(max(seq), 0), count(*) FROM session_message WHERE session_id = ?`, sessionID).
				Scan(&maxSeq, &msgCount); err != nil {
				continue
			}
			if !relevant[sessionID] && maxSeq == 0 && msgCount == 0 {
				info.ahead = append(info.ahead, "capture watermark references an OpenCode conversation not present in the session database (database reset or session removed)")
				continue
			}
			if st.OpenCode.LastRowSeq > maxSeq {
				info.ahead = append(info.ahead, "capture watermark message cursor is ahead of the OpenCode session data")
			}
			if st.OpenCode.MessageCount > msgCount {
				info.ahead = append(info.ahead, "capture watermark message count is ahead of the OpenCode session data")
			}
			if st.OpenCode.LastMessageSeq > maxSeq {
				info.ahead = append(info.ahead, "capture watermark last message sequence is ahead of the OpenCode session data")
			}
			_ = updated
		}
	}
	return info, nil
}

// DoctorInspectionHasConfiguredOverride reports whether any configured
// Copilot override was present for diagnostics (used by tests/doctor fix text).
func (d DoctorInspection) DoctorInspectionHasConfiguredOverride() bool {
	return d.CopilotOverridesConfigured
}
