package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"
)

// inspectOpenCode is the OpenCode provider's read-only doctor inspection. It
// returns generic, value-free ProviderInspection details/warnings/fixes and
// ahead reasons; shared doctor code never interprets OpenCode cursor JSON.
func inspectOpenCode(ctx context.Context, pOpts ProviderOptions) (ProviderInspection, error) {
	out := ProviderInspection{Source: SourceOpenCode, Name: "OpenCode"}
	explicit, configured := openCodeExplicitLocation(pOpts)
	dbPath, inMemory, err := ResolveOpenCodeDBPath(explicit)
	if err != nil {
		out.Details = append(out.Details, "opencode session database: (unresolved) (unreadable: OpenCode session location could not be resolved)")
		out.Warnings = append(out.Warnings, "OpenCode session location could not be resolved: OpenCode session database path could not be resolved or is a non-local UNC/device path")
		out.Fixes = append(out.Fixes, "Check OPENCODE_DB/XDG_DATA_HOME and home directory permissions; on Windows use a local drive path, not a UNC/device path")
		return out, nil
	}
	if inMemory {
		out.Details = append(out.Details, "opencode session database: (in-memory only: OPENCODE_DB=:memory:; no OpenCode session data is readable)")
		out.Warnings = append(out.Warnings, "OpenCode session database is configured in-memory only; no OpenCode session data is readable")
		out.Fixes = append(out.Fixes, "Unset OPENCODE_DB or point it at a persistent local opencode.db path (not :memory:)")
		return out, nil
	}
	if dbPath != "" {
		out.Locations = []string{dbPath}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if _, statErr := os.Stat(dbPath); statErr != nil {
		if configured {
			out.Details = append(out.Details, fmt.Sprintf("opencode session database: %s (configured path missing or inaccessible)", dbPath))
			out.Warnings = append(out.Warnings, "configured OpenCode session database path is missing or inaccessible (missing log for OpenCode)")
			out.Fixes = append(out.Fixes, "Point OPENCODE_DB (or the installed OpenCode data directory) at an existing readable opencode.db")
		} else {
			out.Details = append(out.Details, fmt.Sprintf("opencode session database: %s (not found; OpenCode not installed or not used on this machine)", dbPath))
		}
		return out, nil
	}
	out.Present = true
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	info, ocErr := inspectOpenCodeForDoctor(ctx, dbPath, pOpts.RawRepoRoot, repoRoot, pOpts.Now, pOpts.Conversations)
	if ocErr != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Details = append(out.Details, fmt.Sprintf("opencode session database: %s (unreadable: %s)", dbPath, ocErr.Error()))
		out.Warnings = append(out.Warnings, "OpenCode session database is unreadable or unsupported: "+ocErr.Error())
		out.Fixes = append(out.Fixes, "Make the OpenCode session database readable (OpenCode 2.0.14+ session_v2/session_message schema) or fix OPENCODE_DB/the path; capture captures no raw prompt and attaches nothing when the database is unreadable")
		return out, nil
	}
	out.VisibleCount = info.visible
	out.RecentCount = info.recent
	out.AheadReasons = append(out.AheadReasons, info.ahead...)
	out.Details = append(out.Details, fmt.Sprintf("opencode session database: %s (present; %d top-level session(s) visible for this repository, %d updated in the last 24h)", dbPath, info.visible, info.recent))
	return out, nil
}

type opencodeDoctorInfo struct {
	visible int
	recent  int
	ahead   []string
}

func inspectOpenCodeForDoctor(ctx context.Context, dbPath, rawRepoRoot, repoRoot string, now time.Time, conversations map[string]ConversationState) (opencodeDoctorInfo, error) {
	var info opencodeDoctorInfo
	if err := ctx.Err(); err != nil {
		return info, err
	}
	if isNonLocalWindowsPath(dbPath) {
		return info, errors.New("OpenCode session database path is a non-local UNC/device path")
	}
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
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			rows.Close()
			return info, errors.New("OpenCode database inspection timed out")
		}
		var id, directory string
		var timeUpdated int64
		if rows.Scan(&id, &directory, &timeUpdated) != nil {
			continue
		}
		if directory == "" || repoRoot == "" {
			continue
		}
		if _, matched, _ := openCodeSessionDirectory(directory, rawRepoRoot, repoRoot); matched {
			relevant[id] = true
			info.visible++
			ts := time.UnixMilli(timeUpdated).UTC()
			if timeUpdated > 0 && now.Sub(ts) <= recentSessionWindow {
				info.recent++
			}
		}
	}
	if rerr := rows.Err(); rerr != nil {
		rows.Close()
		if ctx.Err() != nil {
			return info, errors.New("OpenCode database inspection timed out")
		}
		return info, errors.New("OpenCode session database could not be queried")
	}
	rows.Close()

	for _, st := range conversations {
		if st.Source != "" && st.Source != SourceOpenCode {
			continue
		}
		if len(st.Cursor) == 0 {
			continue
		}
		var cursor openCodeCursor
		if json.Unmarshal(st.Cursor, &cursor) != nil {
			continue
		}
		sessionID := st.ConversationID
		if sessionID == "" {
			continue
		}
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
		if cursor.LastRowSeq > maxSeq {
			info.ahead = append(info.ahead, "capture watermark message cursor is ahead of the OpenCode session data")
		}
		if cursor.MessageCount > msgCount {
			info.ahead = append(info.ahead, "capture watermark message count is ahead of the OpenCode session data")
		}
		if cursor.LastMessageSeq > maxSeq {
			info.ahead = append(info.ahead, "capture watermark last message sequence is ahead of the OpenCode session data")
		}
	}
	return info, nil
}
