package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CopilotCLIUserDataDirConfigKey is the local per-clone git config key
// (multivalue) naming Copilot CLI / VS Code agent-host session-store
// directories (the directory containing session-store.db). It is optional
// local config for Remote-SSH/dev-container mounts and tests; it is never
// committed. Values may optionally be prefixed with "copilotcli:".
const CopilotCLIUserDataDirConfigKey = "promptpacket.copilotcliUserDataDir"

const copilotCLIExplicitPrefix = "copilotcli:"

const copilotStoreFilename = "session-store.db"

// copilotStoreCursor is the provider-owned per-conversation cursor stored
// opaquely in ConversationState.Cursor. Store identifies the session-store
// format so a cursor from the legacy workspaceStorage provider is never
// confused with a session-store cursor.
type copilotStoreCursor struct {
	Store         string `json:"store,omitempty"`
	LastTurnIndex int    `json:"lastTurnIndex"`
}

type copilotStoreDiscovery struct {
	dbs                []string
	missingOverrides   []string
	overrideConfigured bool
	warnings           []string
	fixes              []string
}

func isCopilotStoreFile(path string) bool {
	if strings.TrimSpace(path) == "" || isNonLocalWindowsPath(path) {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// discoverCopilotStoreLocations resolves Copilot CLI session-store databases
// from explicit test locations (entries prefixed "copilotcli:"), the optional
// local git config key, or the OS-default ~/.copilot/session-store.db. When an
// explicit copilot location list is supplied without a copilotcli: entry, the
// home default is not searched; this keeps legacy workspaceStorage tests and
// controlled runs hermetic.
func discoverCopilotStoreLocations(ctx context.Context, pOpts ProviderOptions) copilotStoreDiscovery {
	var d copilotStoreDiscovery
	addDB := func(raw string, fromConfig bool) {
		v := strings.TrimSpace(raw)
		if strings.HasPrefix(strings.ToLower(v), copilotCLIExplicitPrefix) {
			v = strings.TrimSpace(v[len(copilotCLIExplicitPrefix):])
		}
		if v == "" {
			if fromConfig {
				d.warnings = append(d.warnings, CopilotCLIUserDataDirConfigKey+" has an empty value; ignored")
				d.fixes = append(d.fixes, "Set "+CopilotCLIUserDataDirConfigKey+" to the local directory containing session-store.db or remove the empty local git config value")
			}
			return
		}
		if isNonLocalWindowsPath(v) {
			d.warnings = append(d.warnings, "configured Copilot CLI session-store location is a non-local UNC/device path; rejected (local paths only)")
			d.fixes = append(d.fixes, "Set "+CopilotCLIUserDataDirConfigKey+" to a local mounted directory containing session-store.db; Windows UNC/device paths are rejected")
			return
		}
		v = filepath.Clean(filepath.FromSlash(v))
		db := v
		if !strings.EqualFold(filepath.Base(v), copilotStoreFilename) {
			db = filepath.Join(v, copilotStoreFilename)
		}
		for _, seen := range d.dbs {
			if pathsEqual(seen, db) {
				return
			}
		}
		if isCopilotStoreFile(db) {
			d.dbs = append(d.dbs, db)
		} else {
			d.missingOverrides = append(d.missingOverrides, db)
		}
	}

	explicit := pOpts.ExplicitLocations
	hasExplicitList := len(explicit) > 0
	for _, raw := range explicit {
		v := strings.TrimSpace(raw)
		if !strings.HasPrefix(strings.ToLower(v), copilotCLIExplicitPrefix) {
			continue
		}
		d.overrideConfigured = true
		addDB(v, false)
	}
	if strings.TrimSpace(pOpts.Repo.Root) != "" || strings.TrimSpace(pOpts.Repo.GitDir) != "" {
		values, err := pOpts.Repo.ConfigGetAllContext(ctx, CopilotCLIUserDataDirConfigKey)
		if err != nil {
			if ctx.Err() == nil {
				d.warnings = append(d.warnings, "could not read "+CopilotCLIUserDataDirConfigKey+" from local git config; Copilot CLI session-store override ignored (default discovery still runs)")
				d.fixes = append(d.fixes, "Check the repository's local git configuration and set "+CopilotCLIUserDataDirConfigKey+" to the local directory containing session-store.db if needed")
			}
		} else if values != nil {
			d.overrideConfigured = true
			for _, raw := range values {
				addDB(raw, true)
			}
		}
	}
	if !d.overrideConfigured && !hasExplicitList {
		if home, err := userHomeDir(); err == nil && strings.TrimSpace(home) != "" && !isNonLocalWindowsPath(home) {
			db := filepath.Join(home, ".copilot", copilotStoreFilename)
			if isCopilotStoreFile(db) {
				d.dbs = append(d.dbs, db)
			}
		}
	}
	for _, missing := range d.missingOverrides {
		d.warnings = append(d.warnings, "configured Copilot CLI session-store path ("+CopilotCLIUserDataDirConfigKey+") is missing or unreadable: "+missing+" (missing log for this source)")
		d.fixes = append(d.fixes, "Mount the host Copilot CLI state directory and set local config: git config --local --add "+CopilotCLIUserDataDirConfigKey+" <directory containing session-store.db>")
	}
	return d
}

func copilotStoreDSN(dbPath string) string {
	p := filepath.ToSlash(dbPath)
	p = strings.ReplaceAll(p, "%", "%25")
	p = strings.ReplaceAll(p, "?", "%3f")
	p = strings.ReplaceAll(p, "#", "%23")
	return "file:" + p + "?mode=ro&_pragma=busy_timeout(1000)"
}

func copilotStoreHasTable(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// captureCopilotStore reads VS Code 1.151+ agent-host / Copilot CLI sessions
// from the read-only Copilot CLI session-store SQLite database. It reads only
// prompt turns and their file/model/effort metadata (never assistant response
// text) and emits the same CapturedSession/PromptRecord contract as the
// legacy workspaceStorage provider.
func captureCopilotStore(ctx context.Context, pOpts ProviderOptions) (ProviderResult, error) {
	var res ProviderResult
	res.Info.Source = SourceCopilot
	if err := ctx.Err(); err != nil {
		return res, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	if repoRoot == "" || isNonLocalWindowsPath(repoRoot) {
		return res, nil
	}
	discovery := discoverCopilotStoreLocations(ctx, pOpts)
	res.Warnings = append(res.Warnings, discovery.warnings...)
	res.Info.Locations = append(res.Info.Locations, discovery.dbs...)
	res.Info.Present = len(discovery.dbs) > 0
	if len(discovery.dbs) == 0 {
		return res, nil
	}
	seenSessions := map[string]bool{}
	for _, dbPath := range discovery.dbs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		db, err := sql.Open("sqlite", copilotStoreDSN(dbPath))
		if err != nil {
			res.Warnings = append(res.Warnings, "copilot session store is unreadable or has an unsupported schema; no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		hasSessions, err := copilotStoreHasTable(ctx, db, "sessions")
		if err != nil {
			_ = db.Close()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.Warnings = append(res.Warnings, "copilot session store cannot be read (database error); no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		hasTurns, err := copilotStoreHasTable(ctx, db, "turns")
		if err != nil || !hasSessions || !hasTurns {
			_ = db.Close()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.Warnings = append(res.Warnings, "copilot session store has an unsupported schema (sessions/turns tables are required); no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		hasFiles, _ := copilotStoreHasTable(ctx, db, "session_files")
		hasUsage, _ := copilotStoreHasTable(ctx, db, "assistant_usage_events")

		rows, err := db.QueryContext(ctx,
			`SELECT id, IFNULL(cwd, ''), IFNULL(repository, ''), IFNULL(branch, ''), IFNULL(created_at, ''), IFNULL(updated_at, '')
			 FROM sessions ORDER BY updated_at, id`)
		if err != nil {
			_ = db.Close()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.Warnings = append(res.Warnings, "copilot session store sessions query failed; no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		type sessionRow struct {
			id, cwd, repository, branch, created, updated string
		}
		var sessions []sessionRow
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				rows.Close()
				_ = db.Close()
				return res, err
			}
			var s sessionRow
			if scanErr := rows.Scan(&s.id, &s.cwd, &s.repository, &s.branch, &s.created, &s.updated); scanErr == nil && strings.TrimSpace(s.id) != "" {
				sessions = append(sessions, s)
			}
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			_ = db.Close()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			res.Warnings = append(res.Warnings, "copilot session store sessions read failed; no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		rows.Close()

		for _, sess := range sessions {
			if err := ctx.Err(); err != nil {
				_ = db.Close()
				return res, err
			}
			if seenSessions[sess.id] {
				continue
			}
			// File evidence for the session (all turns; used for repo relevance
			// and direct-vs-multi-root detection).
			type fileRow struct {
				turn int
				path string
				tool string
			}
			var fileRows []fileRow
			if hasFiles {
				fq, ferr := db.QueryContext(ctx,
					`SELECT IFNULL(turn_index, 0), IFNULL(file_path, ''), IFNULL(tool_name, '')
					 FROM session_files WHERE session_id = ? ORDER BY turn_index, id`, sess.id)
				if ferr == nil {
					for fq.Next() {
						var f fileRow
						if scanErr := fq.Scan(&f.turn, &f.path, &f.tool); scanErr == nil {
							fileRows = append(fileRows, f)
						}
					}
					_ = fq.Err()
					fq.Close()
				}
			}
			cwd := ""
			if strings.TrimSpace(sess.cwd) != "" && !isNonLocalWindowsPath(sess.cwd) {
				cwd = normalizeAbs(sess.cwd)
			}
			cwdInside := cwd != "" && isWithin(repoRoot, cwd)
			evidenceInside := false
			evidenceOutside := false
			for _, f := range fileRows {
				p := resolveToolPath(cwd, f.path)
				if p == "" || isNonLocalWindowsPath(p) {
					continue
				}
				if isWithin(repoRoot, p) {
					evidenceInside = true
				} else {
					evidenceOutside = true
				}
			}
			if !cwdInside && !evidenceInside {
				continue
			}
			// A session whose primary cwd is another repository can submit
			// prompts to this repository only through in-repo file evidence. A
			// session rooted in this repository that also touched files outside
			// it is treated as multi-root/ancestor so prompts need evidence too.
			direct := cwdInside && !evidenceOutside
			res.Info.VisibleCount++
			seenSessions[sess.id] = true

			prevLast := -1
			if pOpts.Conversations != nil {
				if st, ok := pOpts.Conversations[sess.id]; ok && len(st.Cursor) > 0 {
					var c copilotStoreCursor
					if json.Unmarshal(st.Cursor, &c) == nil && c.Store == "copilotcli" {
						prevLast = c.LastTurnIndex
					}
				}
			}

			type turnRow struct {
				index int
				text  string
				ts    string
			}
			var turns []turnRow
			tq, terr := db.QueryContext(ctx,
				`SELECT turn_index, IFNULL(user_message, ''), IFNULL(timestamp, '')
				 FROM turns WHERE session_id = ? ORDER BY turn_index`, sess.id)
			if terr != nil {
				if ctx.Err() != nil {
					_ = db.Close()
					return res, ctx.Err()
				}
				continue
			}
			for tq.Next() {
				var t turnRow
				if scanErr := tq.Scan(&t.index, &t.text, &t.ts); scanErr == nil {
					turns = append(turns, t)
				}
			}
			_ = tq.Err()
			tq.Close()

			models := map[int]string{}
			efforts := map[int]string{}
			if hasUsage {
				uq, uerr := db.QueryContext(ctx,
					`SELECT turn_index, IFNULL(model, ''), IFNULL(reasoning_effort, '')
					 FROM assistant_usage_events WHERE session_id = ? ORDER BY id`, sess.id)
				if uerr == nil {
					for uq.Next() {
						var idx int
						var model, effort string
						if scanErr := uq.Scan(&idx, &model, &effort); scanErr == nil {
							if strings.TrimSpace(model) != "" {
								if _, exists := models[idx]; !exists {
									models[idx] = strings.TrimSpace(model)
								}
							}
							if strings.TrimSpace(effort) != "" {
								if _, exists := efforts[idx]; !exists {
									efforts[idx] = strings.TrimSpace(effort)
								}
							}
						}
					}
					_ = uq.Err()
					uq.Close()
				}
			}

			maxTurn := prevLast
			newTurn := false
			session := CapturedSession{
				Source:         SourceCopilot,
				ConversationID: sess.id,
				WorkspaceRoots: []string{},
				Direct:         direct,
			}
			if cwd != "" {
				session.WorkspaceRoots = []string{cwd}
			}
			for _, t := range turns {
				if t.index <= prevLast {
					continue
				}
				newTurn = true
				if t.index > maxTurn {
					maxTurn = t.index
				}
				ts, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(t.ts))
				if perr != nil {
					// Invalid timestamp: advance the cursor but do not emit.
					continue
				}
				var changed, hints []string
				for _, f := range fileRows {
					if f.turn != t.index {
						continue
					}
					p := resolveToolPath(cwd, f.path)
					if p == "" || isNonLocalWindowsPath(p) {
						continue
					}
					hints = appendUniqueLocal(hints, p)
					if f.tool == "" || isCopilotWriteToolName(f.tool) {
						changed = appendUniqueLocal(changed, p)
					}
				}
				model := models[t.index]
				if model == "" {
					model = "copilot/auto"
				}
				rec := PromptRecord{
					Source:          SourceCopilot,
					ConversationID:  sess.id,
					EntryID:         "turn-" + intToString(t.index),
					Sequence:        t.index + 1,
					Timestamp:       ts.UTC(),
					Prompt:          t.text,
					Model:           model,
					ReasoningEffort: efforts[t.index],
					FilesChanged:    changed,
					PathHints:       hints,
					PromptOrigin:    PromptOriginHuman,
				}
				session.Prompts = append(session.Prompts, rec)
			}
			if !newTurn {
				continue
			}
			res.Info.ScannedCount++
			cursorJSON, _ := json.Marshal(copilotStoreCursor{Store: "copilotcli", LastTurnIndex: maxTurn})
			session.Cursor = cursorJSON
			res.Sessions = append(res.Sessions, session)
		}
		_ = db.Close()
	}
	return res, nil
}

func appendUniqueLocal(list []string, p string) []string {
	for _, existing := range list {
		if pathsEqual(existing, p) {
			return list
		}
	}
	return append(list, p)
}

// inspectCopilotStore is the read-only doctor inspection for the Copilot CLI
// session-store source. It never reads prompt/assistant message content.
func inspectCopilotStore(ctx context.Context, pOpts ProviderOptions) (ProviderInspection, error) {
	out := ProviderInspection{Source: SourceCopilot}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	discovery := discoverCopilotStoreLocations(ctx, pOpts)
	out.Warnings = append(out.Warnings, discovery.warnings...)
	out.Fixes = append(out.Fixes, discovery.fixes...)
	if len(discovery.dbs) == 0 {
		if discovery.overrideConfigured {
			out.Details = append(out.Details, "Copilot CLI session store: no readable session-store.db at the configured location")
		}
		return out, nil
	}
	out.Present = true
	out.Locations = append(out.Locations, discovery.dbs...)
	now := pOpts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	for _, dbPath := range discovery.dbs {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		db, err := sql.Open("sqlite", copilotStoreDSN(dbPath))
		if err != nil {
			out.Warnings = append(out.Warnings, "Copilot CLI session store is unreadable: "+dbPath+" (missing log for Copilot CLI sessions)")
			out.Fixes = append(out.Fixes, "Check permissions on the Copilot CLI session-store database or set "+CopilotCLIUserDataDirConfigKey)
			continue
		}
		hasSessions, err1 := copilotStoreHasTable(ctx, db, "sessions")
		hasTurns, err2 := copilotStoreHasTable(ctx, db, "turns")
		if err1 != nil || err2 != nil || !hasSessions || !hasTurns {
			_ = db.Close()
			out.Warnings = append(out.Warnings, "Copilot CLI session store has an unsupported schema or is unreadable: "+dbPath)
			out.Fixes = append(out.Fixes, "Update PromptPacket or check the Copilot CLI session store; no prompt content was read")
			continue
		}
		rows, qerr := db.QueryContext(ctx, `SELECT id, IFNULL(cwd, ''), IFNULL(updated_at, '') FROM sessions ORDER BY updated_at DESC`)
		if qerr != nil {
			_ = db.Close()
			out.Warnings = append(out.Warnings, "Copilot CLI session store sessions query failed: "+dbPath)
			continue
		}
		type row struct {
			id, cwd, updated string
		}
		var sessions []row
		for rows.Next() {
			var r row
			if scanErr := rows.Scan(&r.id, &r.cwd, &r.updated); scanErr == nil {
				sessions = append(sessions, r)
			}
		}
		_ = rows.Err()
		rows.Close()
		hasFiles, _ := copilotStoreHasTable(ctx, db, "session_files")
		visible := 0
		recent := 0
		turnsTotal := 0
		sessionKnown := map[string]bool{}
		for _, s := range sessions {
			if err := ctx.Err(); err != nil {
				_ = db.Close()
				return out, err
			}
			sessionKnown[s.id] = true
			cwd := ""
			if strings.TrimSpace(s.cwd) != "" && !isNonLocalWindowsPath(s.cwd) {
				cwd = normalizeAbs(s.cwd)
			}
			cwdInside := cwd != "" && repoRoot != "" && isWithin(repoRoot, cwd)
			evidenceInside := false
			if hasFiles {
				fq, ferr := db.QueryContext(ctx, `SELECT IFNULL(file_path, '') FROM session_files WHERE session_id = ?`, s.id)
				if ferr == nil {
					for fq.Next() {
						var p string
						if scanErr := fq.Scan(&p); scanErr == nil {
							resolved := resolveToolPath(cwd, p)
							if resolved != "" && !isNonLocalWindowsPath(resolved) && repoRoot != "" && isWithin(repoRoot, resolved) {
								evidenceInside = true
							}
						}
					}
					_ = fq.Err()
					fq.Close()
				}
			}
			if !cwdInside && !evidenceInside {
				continue
			}
			visible++
			var n int
			if terr := db.QueryRowContext(ctx, `SELECT count(*) FROM turns WHERE session_id = ?`, s.id).Scan(&n); terr == nil {
				turnsTotal += n
			}
			if ts, terr := time.Parse(time.RFC3339Nano, s.updated); terr == nil && now.Sub(ts.UTC()) <= recentSessionWindow {
				recent++
			}
		}
		_ = db.Close()
		out.VisibleCount += visible
		out.RecentCount += recent
		out.Details = append(out.Details, fmt.Sprintf("Copilot CLI session store: %s (present; %d session(s) visible for this repository; %d turn(s); %d updated in the last 24h)", dbPath, visible, turnsTotal, recent))

		// Watermark cursor ahead-of-store check for this database's sessions.
		if pOpts.Conversations != nil {
			for _, st := range pOpts.Conversations {
				if st.Source != "" && st.Source != SourceCopilot || len(st.Cursor) == 0 {
					continue
				}
				var c copilotStoreCursor
				if json.Unmarshal(st.Cursor, &c) != nil || c.Store != "copilotcli" {
					continue
				}
				if !sessionKnown[st.ConversationID] {
					continue
				}
				var n int
				if err := sqlQueryCount(ctx, dbPath, `SELECT count(*) FROM turns WHERE session_id = ?`, st.ConversationID, &n); err != nil {
					continue
				}
				if c.LastTurnIndex+1 > n || c.LastTurnIndex < -1 {
					out.AheadReasons = append(out.AheadReasons, "capture watermark Copilot CLI session cursor is ahead of the session store")
					break
				}
			}
		}
	}
	return out, nil
}

func sqlQueryCount(ctx context.Context, dbPath, query string, arg string, out *int) error {
	db, err := sql.Open("sqlite", copilotStoreDSN(dbPath))
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.QueryRowContext(ctx, query, arg).Scan(out); err != nil {
		return err
	}
	return nil
}

func mergeCopilotResults(a, b ProviderResult) ProviderResult {
	out := a
	out.Sessions = append(out.Sessions, b.Sessions...)
	out.Warnings = append(out.Warnings, b.Warnings...)
	if out.Info.Source == "" {
		out.Info.Source = b.Info.Source
	}
	out.Info.Present = out.Info.Present || b.Info.Present
	out.Info.VisibleCount += b.Info.VisibleCount
	out.Info.ScannedCount += b.Info.ScannedCount
	out.Info.CachedSkip = out.Info.CachedSkip && b.Info.CachedSkip
	out.Info.Locations = append(out.Info.Locations, b.Info.Locations...)
	out.Info.Notes = append(out.Info.Notes, b.Info.Notes...)
	if len(out.State) == 0 {
		out.State = b.State
	}
	return out
}

func mergeCopilotInspection(a, b ProviderInspection) ProviderInspection {
	out := a
	if out.Name == "" {
		out.Name = b.Name
	}
	if out.Source == "" {
		out.Source = b.Source
	}
	out.Present = out.Present || b.Present
	out.VisibleCount += b.VisibleCount
	out.RecentCount += b.RecentCount
	out.Locations = append(out.Locations, b.Locations...)
	out.Details = append(out.Details, b.Details...)
	out.Warnings = append(out.Warnings, b.Warnings...)
	out.Fixes = append(out.Fixes, b.Fixes...)
	out.AheadReasons = append(out.AheadReasons, b.AheadReasons...)
	return out
}
