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

// copilotStoreFileIdentity is local database/WAL metadata only (no prompt or
// session content) stored in the capture watermark so an unchanged session
// store skips SQLite entirely on the next hook run.
type copilotStoreFileIdentity struct {
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	WALSize            int64  `json:"walSize,omitempty"`
	WALModTimeUnixNano int64  `json:"walModTimeUnixNano,omitempty"`
}

type copilotStoreState struct {
	DBs []copilotStoreFileIdentity `json:"dbs,omitempty"`
}

func copilotStoreIdentityFor(path string) *copilotStoreFileIdentity {
	path = filepath.Clean(path)
	if path == "" || isNonLocalWindowsPath(path) {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	id := &copilotStoreFileIdentity{
		Path:            path,
		Size:            info.Size(),
		ModTimeUnixNano: info.ModTime().UnixNano(),
	}
	if walInfo, werr := os.Stat(path + "-wal"); werr == nil && walInfo.Mode().IsRegular() {
		id.WALSize = walInfo.Size()
		id.WALModTimeUnixNano = walInfo.ModTime().UnixNano()
	}
	return id
}

func (f copilotStoreFileIdentity) matches(path string) bool {
	if !pathsEqual(f.Path, path) {
		return false
	}
	cur := copilotStoreIdentityFor(path)
	if cur == nil {
		return false
	}
	return cur.Size == f.Size && cur.ModTimeUnixNano == f.ModTimeUnixNano &&
		cur.WALSize == f.WALSize && cur.WALModTimeUnixNano == f.WALModTimeUnixNano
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
	if len(d.dbs) == 0 && !d.overrideConfigured && !hasExplicitList && appLooksRemoteContainer() {
		d.warnings = append(d.warnings, "copilotcli: Copilot CLI session store is not visible in this Remote-SSH/dev-container environment; mount the host Copilot CLI state directory (containing session-store.db) and set "+CopilotCLIUserDataDirConfigKey+" to capture Copilot CLI sessions (missing log for this source)")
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
// from the read-only Copilot CLI session-store SQLite database. It reads prompt
// turns and their file/model/effort metadata (never assistant response text),
// plus decoded assistant reasoningText from the sibling session-state
// events.jsonl when available, and emits the same CapturedSession/PromptRecord
// contract as the legacy workspaceStorage provider.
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
	currentIdentities := make([]copilotStoreFileIdentity, 0, len(discovery.dbs))
	for _, dbPath := range discovery.dbs {
		if id := copilotStoreIdentityFor(dbPath); id != nil {
			currentIdentities = append(currentIdentities, *id)
		}
	}
	if len(pOpts.ProviderState) > 0 && len(currentIdentities) == len(discovery.dbs) {
		var prev copilotStoreState
		if json.Unmarshal(pOpts.ProviderState, &prev) == nil && len(prev.DBs) == len(currentIdentities) {
			allMatch := true
			for i, id := range prev.DBs {
				if !id.matches(currentIdentities[i].Path) {
					allMatch = false
					break
				}
			}
			if allMatch {
				res.Info.CachedSkip = true
				res.State = cloneRawJSON(pOpts.ProviderState)
				return res, nil
			}
		}
	}
	stateComplete := true
	seenSessions := map[string]bool{}
	for _, dbPath := range discovery.dbs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		db, err := sql.Open("sqlite", copilotStoreDSN(dbPath))
		if err != nil {
			stateComplete = false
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
			stateComplete = false
			res.Warnings = append(res.Warnings, "copilot session store cannot be read (database error); no Copilot CLI prompts were captured from "+dbPath)
			continue
		}
		hasTurns, err := copilotStoreHasTable(ctx, db, "turns")
		if err != nil || !hasSessions || !hasTurns {
			_ = db.Close()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			stateComplete = false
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
			stateComplete = false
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
			stateComplete = false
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
			prevLast := -1
			if pOpts.Conversations != nil {
				if st, ok := pOpts.Conversations[sess.id]; ok && len(st.Cursor) > 0 {
					var c copilotStoreCursor
					if json.Unmarshal(st.Cursor, &c) == nil && c.Store == "copilotcli" {
						prevLast = c.LastTurnIndex
					}
				}
			}
			// Cheap metadata query before reading any prompt text: skip
			// unchanged conversations and detect a shrunk/replaced store. The
			// cursor is a last-seen turn_index, not a row count, so compare it
			// only against the maximum stored index (sparse/non-zero-based
			// indices are valid source-order positions).
			var maxTurnInDB int
			if merr := db.QueryRowContext(ctx,
				`SELECT IFNULL(max(turn_index), -1) FROM turns WHERE session_id = ?`, sess.id).
				Scan(&maxTurnInDB); merr != nil {
				if ctx.Err() != nil {
					_ = db.Close()
					return res, ctx.Err()
				}
				stateComplete = false
				res.Warnings = append(res.Warnings, "copilot session store turn metadata query failed for a session; Copilot CLI prompts for that session were not captured")
				continue
			}
			if maxTurnInDB < 0 {
				continue
			}
			resetCursor := false
			if prevLast >= 0 && prevLast > maxTurnInDB {
				resetCursor = true
				prevLast = -1
				res.Warnings = append(res.Warnings, "copilot-cli: Copilot CLI session store has fewer turns than the watermark cursor (store truncated or replaced); reprocessing conversation safely (at-least-once; transport deduplicates)")
			}
			if !resetCursor && prevLast >= maxTurnInDB {
				continue // unchanged: no new turns, no prompt text read
			}
			// File evidence for the session (loaded only when new turns exist;
			// spans all turns for repo relevance and direct detection).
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
				if ferr != nil {
					if ctx.Err() != nil {
						_ = db.Close()
						return res, ctx.Err()
					}
					stateComplete = false
					res.Warnings = append(res.Warnings, "copilot session store file evidence query failed for a session; prompts for that session were not captured")
					continue
				}
				for fq.Next() {
					var f fileRow
					if scanErr := fq.Scan(&f.turn, &f.path, &f.tool); scanErr == nil {
						fileRows = append(fileRows, f)
					}
				}
				if rerr := fq.Err(); rerr != nil {
					fq.Close()
					stateComplete = false
					res.Warnings = append(res.Warnings, "copilot session store file evidence read failed for a session; prompts for that session were not captured")
					continue
				}
				fq.Close()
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

			type turnRow struct {
				index int
				text  string
				ts    string
			}
			var turns []turnRow
			tq, terr := db.QueryContext(ctx,
				`SELECT turn_index, IFNULL(user_message, ''), IFNULL(timestamp, '')
				 FROM turns WHERE session_id = ? AND turn_index > ? ORDER BY turn_index`, sess.id, prevLast)
			if terr != nil {
				if ctx.Err() != nil {
					_ = db.Close()
					return res, ctx.Err()
				}
				stateComplete = false
				res.Warnings = append(res.Warnings, "copilot session store turns query failed for a session; prompts for that session were not captured")
				continue
			}
			for tq.Next() {
				var t turnRow
				if scanErr := tq.Scan(&t.index, &t.text, &t.ts); scanErr == nil {
					turns = append(turns, t)
				}
			}
			if rerr := tq.Err(); rerr != nil {
				tq.Close()
				stateComplete = false
				res.Warnings = append(res.Warnings, "copilot session store turns read failed for a session; prompts for that session were not captured")
				continue
			}
			tq.Close()
			if len(turns) == 0 {
				continue
			}

			var turnReasoning map[int]string
			if eventsPath, ok := copilotSessionEventsPath(dbPath, sess.id); ok {
				// Map session-state user-message positions to the store's actual
				// ordered turn_index values (which may be sparse or non-zero-based)
				// so reasoning is never attached to the wrong turn.
				var storeTurnIndices []int
				iq, ierr := db.QueryContext(ctx,
					`SELECT turn_index FROM turns WHERE session_id = ? ORDER BY turn_index`, sess.id)
				if ierr != nil {
					if ctx.Err() != nil {
						_ = db.Close()
						return res, ctx.Err()
					}
					res.Warnings = append(res.Warnings, "copilot session store turn order query failed for a session; reasoning tails omitted for that session")
				} else {
					for iq.Next() {
						var idx int
						if scanErr := iq.Scan(&idx); scanErr == nil {
							storeTurnIndices = append(storeTurnIndices, idx)
						}
					}
					if ierr := iq.Err(); ierr != nil {
						res.Warnings = append(res.Warnings, "copilot session store turn order read failed for a session; reasoning tails omitted for that session")
						storeTurnIndices = nil
					}
					iq.Close()
				}
				if len(storeTurnIndices) > 0 {
					reasoning, rwarn, rerr := loadCopilotTurnReasoning(ctx, eventsPath, storeTurnIndices)
					if rerr != nil {
						_ = db.Close()
						return res, rerr
					}
					if rwarn != "" {
						res.Warnings = append(res.Warnings, rwarn)
					}
					turnReasoning = reasoning
				}
			}

			models := map[int]string{}
			efforts := map[int]string{}
			if hasUsage {
				uq, uerr := db.QueryContext(ctx,
					`SELECT turn_index, IFNULL(model, ''), IFNULL(reasoning_effort, '')
					 FROM assistant_usage_events WHERE session_id = ? AND turn_index > ? ORDER BY id`, sess.id, prevLast)
				if uerr != nil {
					if ctx.Err() != nil {
						_ = db.Close()
						return res, ctx.Err()
					}
					res.Warnings = append(res.Warnings, "copilot session store usage metadata query failed for a session; model metadata may be missing")
				} else {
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
					if rerr := uq.Err(); rerr != nil {
						res.Warnings = append(res.Warnings, "copilot session store usage metadata read failed for a session; model metadata may be missing")
					}
					uq.Close()
				}
			}

			maxTurn := maxTurnInDB
			session := CapturedSession{
				Source:         SourceCopilot,
				ConversationID: sess.id,
				WorkspaceRoots: []string{},
				Direct:         direct,
			}
			if cwd != "" {
				session.WorkspaceRoots = []string{cwd}
			}
			malformedTurns := 0
			for _, t := range turns {
				if t.index <= prevLast {
					continue
				}
				ts, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(t.ts))
				if perr != nil {
					// Malformed timestamp: do not emit the prompt, but warn
					// value-free with a count instead of silently losing it.
					malformedTurns++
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
					Reasoning:       turnReasoning[t.index],
					ReasoningEffort: efforts[t.index],
					FilesChanged:    changed,
					PathHints:       hints,
					PromptOrigin:    PromptOriginHuman,
				}
				session.Prompts = append(session.Prompts, rec)
			}
			if malformedTurns > 0 {
				res.Warnings = append(res.Warnings, fmt.Sprintf("copilot-cli: Copilot CLI session store had %d turn(s) with a malformed timestamp that were skipped (no prompt captured for those turns)", malformedTurns))
			}
			res.Info.ScannedCount++
			cursorJSON, _ := json.Marshal(copilotStoreCursor{Store: "copilotcli", LastTurnIndex: maxTurn})
			session.Cursor = cursorJSON
			res.Sessions = append(res.Sessions, session)
		}
		_ = db.Close()
	}
	if stateComplete && len(currentIdentities) > 0 {
		if stateJSON, merr := json.Marshal(copilotStoreState{DBs: currentIdentities}); merr == nil {
			res.State = stateJSON
		}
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
				var maxTurn int
				if err := db.QueryRowContext(ctx,
					`SELECT IFNULL(max(turn_index), -1) FROM turns WHERE session_id = ?`, st.ConversationID).Scan(&maxTurn); err != nil {
					continue
				}
				if c.LastTurnIndex > maxTurn || c.LastTurnIndex < -1 {
					out.AheadReasons = append(out.AheadReasons, "capture watermark Copilot CLI session cursor is ahead of the session store")
					break
				}
			}
		}
		_ = db.Close()
	}
	return out, nil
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
	out.Info.CachedSkip = out.Info.CachedSkip || b.Info.CachedSkip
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
