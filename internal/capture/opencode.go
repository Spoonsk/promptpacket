package capture

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // Pure-Go SQLite driver (same driver family as pinned upstream SpecStory provider)

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// This file adapts the SpecStory OpenCode provider's SQLite reader and message
// conversion logic (Apache-2.0, pinned upstream tag v2.17.0, commit
// 7f45c94839e725957adc67bb4bd6f02fa9ebac0c; see specstory/NOTICE.md). It keeps
// the borrowed read-only SQLite schema checks, session/message record shapes,
// record classification and assistant content-part decoding, while trimming
// analytics/CLI/watch/debug/raw/markdown code and our mapping to the
// promptpacket-log/0.2 schema. Live OpenCode 2.4.3 stores assistant content
// parts in the session_part table (not in session_message.data.content); this
// adaptation reads both shapes so the live field check is covered.

type opencodeModelRef struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant,omitempty"`
}

type opencodeRecordTime struct {
	Created   int64 `json:"created"`
	Completed int64 `json:"completed,omitempty"`
	Streamed  int64 `json:"streamed,omitempty"`
}

type opencodeStructuredError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type opencodeToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
	URI  string `json:"uri"`
	Mime string `json:"mime"`
	Name string `json:"name"`
}

type opencodeToolState struct {
	Status   string                   `json:"status"`
	Input    json.RawMessage          `json:"input"`
	Content  []opencodeToolContent    `json:"content"`
	Error    *opencodeStructuredError `json:"error"`
	Metadata map[string]any           `json:"metadata"`
}

type opencodeContentPart struct {
	Type  string              `json:"type"`
	Text  string              `json:"text"`
	ID    string              `json:"id"`
	Name  string              `json:"name"`
	State *opencodeToolState  `json:"state"`
	Time  *opencodeRecordTime `json:"time"`
}

type opencodeNativeMessage struct {
	Time    opencodeRecordTime       `json:"time"`
	Text    string                   `json:"text"`
	Agent   string                   `json:"agent"`
	Model   *opencodeModelRef        `json:"model"`
	Content []opencodeContentPart    `json:"content"`
	Finish  string                   `json:"finish"`
	Error   *opencodeStructuredError `json:"error"`
	Tokens  json.RawMessage          `json:"tokens"`
	Status  string                   `json:"status"`
	Command string                   `json:"command"`
	Reason  string                   `json:"reason"`
	Summary string                   `json:"summary"`
}

const (
	openCodeSessionTable = "session_v2"
	openCodeMessageTable = "session_message"
	openCodePartTable    = "session_part"
	// openCodeBusyTimeoutMs bounds how long a read-only connection waits for a
	// transient OpenCode write lock. The upstream watch provider uses 5000ms;
	// the commit path keeps it shorter so a locked database fails into the
	// value-free missing-log warning well inside the commit-path timeout rather
	// than stalling a commit. SQLite query calls also receive the hook context.
	openCodeBusyTimeoutMs = 1000
)

type openCodeProvider struct{}

func (openCodeProvider) Name() string { return SourceOpenCode }

func (openCodeProvider) Capture(ctx context.Context, opts ProviderOptions) (ProviderResult, error) {
	return captureOpenCode(ctx, opts)
}

func (openCodeProvider) Inspect(ctx context.Context, opts ProviderOptions) (ProviderInspection, error) {
	return inspectOpenCode(ctx, opts)
}

// openCodeCursor is the provider-owned per-conversation cursor/signature JSON
// stored opaquely in ConversationState.Cursor. The signature fields let an
// unchanged session be skipped without reading its message history; LastRowSeq
// is the highest session_message.seq already consumed.
type openCodeCursor struct {
	LastRowSeq        int64 `json:"lastRowSeq"`
	MessageCount      int64 `json:"messageCount"`
	LastMessageUpdate int64 `json:"lastMessageUpdate"`
	LastMessageSeq    int64 `json:"lastMessageSeq"`
	PartCount         int64 `json:"partCount,omitempty"`
	LastPartUpdate    int64 `json:"lastPartUpdate,omitempty"`
}

// openCodeFileIdentity is the provider-owned identity JSON stored opaquely in
// Watermark.Providers["opencode"]. It contains local database/WAL metadata
// only (no prompt/session content) and skips reopening unchanged SQLite files.
type openCodeFileIdentity struct {
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	WALSize            int64  `json:"walSize,omitempty"`
	WALModTimeUnixNano int64  `json:"walModTimeUnixNano,omitempty"`
}

func openCodeFileIdentityFor(path string) *openCodeFileIdentity {
	path = filepath.Clean(path)
	if path == "" || isNonLocalWindowsPath(path) {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	id := &openCodeFileIdentity{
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

func (f *openCodeFileIdentity) matches(path string) bool {
	if f == nil {
		return false
	}
	if !pathsEqual(f.Path, path) {
		return false
	}
	cur := openCodeFileIdentityFor(path)
	if cur == nil {
		return false
	}
	return cur.Size == f.Size && cur.ModTimeUnixNano == f.ModTimeUnixNano &&
		cur.WALSize == f.WALSize && cur.WALModTimeUnixNano == f.WALModTimeUnixNano
}

// ResolveOpenCodeDBPath returns the OpenCode database path OpenCode itself
// uses: an explicit override, OPENCODE_DB (resolved relative to the data dir
// like OpenCode), else $XDG_DATA_HOME/opencode/opencode.db or
// ~/.local/share/opencode/opencode.db. It mirrors the pinned upstream provider
// path logic. The path is only a session location; reading is read-only and
// Windows UNC/device paths are rejected before any access.
func ResolveOpenCodeDBPath(explicit string) (path string, inMemory bool, err error) {
	cleanLocal := func(p string) (string, error) {
		p = filepath.Clean(filepath.FromSlash(strings.TrimSpace(p)))
		if strings.TrimSpace(p) == "" || isNonLocalWindowsPath(p) {
			return "", errors.New("OpenCode session database path is a non-local UNC/device path; local paths only")
		}
		return p, nil
	}
	if strings.TrimSpace(explicit) != "" {
		p, cerr := cleanLocal(explicit)
		return p, false, cerr
	}
	dataDir := ""
	if xdg := strings.TrimSpace(openCodeEnv("XDG_DATA_HOME")); xdg != "" {
		dataDir = filepath.Join(filepath.FromSlash(xdg), "opencode")
	} else {
		home, herr := userHomeDir()
		if herr != nil {
			return "", false, fmt.Errorf("could not resolve home directory for OpenCode session location")
		}
		dataDir = filepath.Join(home, ".local", "share", "opencode")
	}
	if isNonLocalWindowsPath(dataDir) {
		return "", false, errors.New("OpenCode data directory is a non-local UNC/device path; local paths only")
	}
	override := strings.TrimSpace(openCodeEnv("OPENCODE_DB"))
	switch {
	case override == "":
		p, cerr := cleanLocal(filepath.Join(dataDir, "opencode.db"))
		return p, false, cerr
	case override == ":memory:":
		return "", true, nil
	case filepath.IsAbs(filepath.FromSlash(override)):
		p, cerr := cleanLocal(override)
		return p, false, cerr
	default:
		p, cerr := cleanLocal(filepath.Join(dataDir, filepath.FromSlash(override)))
		return p, false, cerr
	}
}

func openCodeExplicitLocation(opts ProviderOptions) (explicit string, configured bool) {
	for _, loc := range opts.ExplicitLocations {
		if v := strings.TrimSpace(loc); v != "" {
			explicit = v
			break
		}
	}
	configured = explicit != "" || strings.TrimSpace(openCodeEnv("OPENCODE_DB")) != ""
	return explicit, configured
}

type opencodeSessionRow struct {
	ID          string
	ParentID    string
	Directory   string
	Title       string
	Version     string
	ModelJSON   string
	TimeCreated int64
	TimeUpdated int64
}

type opencodeMessageRow struct {
	ID          string
	Type        string
	Seq         int64
	TimeCreated int64
	TimeUpdated int64
	Data        string
}

type opencodePartRow struct {
	MessageID   string
	Ordinal     int64
	Type        string
	CallID      string
	TimeCreated int64
	TimeUpdated int64
	Data        string
}

type opencodeSignature struct {
	MessageCount      int64
	LastMessageUpdate int64
	LastMessageSeq    int64
	PartCount         int64
	LastPartUpdate    int64
}

type opencodePendingPrompt struct {
	userRowID    string
	userSeq      int64
	startSeq     int64
	lastSeq      int64
	timestampMs  int64
	text         string
	agent        string
	started      bool
	closed       bool
	hasAssistant bool
	models       []string
	reasoning    strings.Builder
	reasoningSet map[string]bool
	changed      []string
	hints        []string
	changedSeen  map[string]bool
	hintsSeen    map[string]bool
	usage        opencodeUsageAccumulator
}

type opencodeUsageAccumulator struct {
	input, output, cacheRead, cacheWrite, reasoning                int64
	hasInput, hasOutput, hasCacheRead, hasCacheWrite, hasReasoning bool
}

func (u *opencodeUsageAccumulator) add(raw json.RawMessage) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return
	}
	readNum := func(raw json.RawMessage) (int64, bool) {
		if len(raw) == 0 || string(raw) == "null" {
			return 0, false
		}
		var n json.Number
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&n); err == nil {
			if i, err := n.Int64(); err == nil {
				return i, true
			}
			if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return int64(f), true
			}
		}
		return 0, false
	}
	if raw, ok := obj["input"]; ok {
		if n, ok := readNum(raw); ok {
			u.input += n
			u.hasInput = true
		}
	}
	if raw, ok := obj["output"]; ok {
		if n, ok := readNum(raw); ok {
			u.output += n
			u.hasOutput = true
		}
	}
	if raw, ok := obj["reasoning"]; ok {
		if n, ok := readNum(raw); ok {
			u.reasoning += n
			u.hasReasoning = true
		}
	}
	if rawCache, ok := obj["cache"]; ok {
		var cache map[string]json.RawMessage
		if json.Unmarshal(rawCache, &cache) == nil {
			if raw, ok := cache["read"]; ok {
				if n, ok := readNum(raw); ok {
					u.cacheRead += n
					u.hasCacheRead = true
				}
			}
			if raw, ok := cache["write"]; ok {
				if n, ok := readNum(raw); ok {
					u.cacheWrite += n
					u.hasCacheWrite = true
				}
			}
		}
	}
}

func (u *opencodeUsageAccumulator) logschemaUsage() *logschema.Usage {
	if !u.hasInput && !u.hasOutput && !u.hasCacheRead && !u.hasCacheWrite && !u.hasReasoning {
		return nil
	}
	usage := &logschema.Usage{}
	ptr := func(v int64) *int {
		i := int(v)
		return &i
	}
	if u.hasInput {
		usage.InputTokens = ptr(u.input)
	}
	if u.hasOutput {
		usage.OutputTokens = ptr(u.output)
	}
	if u.hasCacheRead {
		usage.CacheReadTokens = ptr(u.cacheRead)
	}
	if u.hasCacheWrite {
		usage.CacheWriteTokens = ptr(u.cacheWrite)
	}
	if u.hasReasoning {
		usage.ReasoningTokens = ptr(u.reasoning)
	}
	return usage
}

func openCodeSchemaError() error {
	return errors.New("OpenCode database is unreadable or has an unsupported schema (OpenCode 2.0.14+ session_v2/session_message tables are required); no OpenCode prompts were captured")
}

func openCodeDSN(dbPath string) string {
	p := filepath.ToSlash(dbPath)
	// Escape characters that would change URI parsing of the absolute path.
	p = strings.ReplaceAll(p, "%", "%25")
	p = strings.ReplaceAll(p, "?", "%3f")
	p = strings.ReplaceAll(p, "#", "%23")
	return "file:" + p + "?mode=ro&_pragma=busy_timeout(" + strconv.Itoa(openCodeBusyTimeoutMs) + ")"
}

func captureOpenCode(ctx context.Context, pOpts ProviderOptions) (ProviderResult, error) {
	var res ProviderResult
	res.Info.Source = SourceOpenCode
	if err := ctx.Err(); err != nil {
		return res, err
	}
	explicit, configured := openCodeExplicitLocation(pOpts)
	dbPath, inMemory, err := ResolveOpenCodeDBPath(explicit)
	if err != nil {
		return res, err
	}
	if inMemory {
		res.Warnings = append(res.Warnings, "OpenCode session database is configured as in-memory only (OPENCODE_DB=:memory:); no OpenCode sessions can be read")
		return res, nil
	}
	if strings.TrimSpace(dbPath) == "" {
		return res, nil
	}
	res.Info.Locations = []string{dbPath}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if _, statErr := os.Stat(dbPath); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			if configured {
				res.Warnings = append(res.Warnings, "OpenCode session database path is configured but missing or inaccessible (missing log for OpenCode)")
			}
			return res, nil
		}
		return res, errors.New("OpenCode session database path is not accessible; no OpenCode prompts were captured")
	}
	res.Info.Present = true
	currentIdentity := openCodeFileIdentityFor(dbPath)
	if currentIdentity == nil {
		return res, errors.New("OpenCode session database path is not a readable regular file; no OpenCode prompts were captured")
	}
	if len(pOpts.ProviderState) > 0 && !pOpts.OrchestratorMatcher.Active() {
		var prevIdentity openCodeFileIdentity
		if json.Unmarshal(pOpts.ProviderState, &prevIdentity) == nil && prevIdentity.matches(dbPath) {
			// Unchanged database/WAL and orchestrator opt-in inactive: no OpenCode
			// write happened since the last capture, so skip opening SQLite and
			// scanning session metadata entirely. When orchestrator capture is
			// active the session metadata is always re-read so a changed matcher
			// rule can select existing direct-child sessions; per-session
			// signatures still skip unchanged message histories and unmatched
			// children are skipped without reading messages.
			res.Info.CachedSkip = true
			res.State = cloneRawJSON(pOpts.ProviderState)
			return res, nil
		}
	}
	db, err := sql.Open("sqlite", openCodeDSN(dbPath))
	if err != nil {
		return res, openCodeSchemaError()
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	defer db.Close()

	var tableCount int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN (?, ?)`,
		openCodeSessionTable, openCodeMessageTable).Scan(&tableCount); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, openCodeSchemaError()
	}
	if tableCount != 2 {
		return res, openCodeSchemaError()
	}
	hasParts := false
	var partTableCount int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, openCodePartTable).Scan(&partTableCount); err == nil {
		hasParts = partTableCount > 0
	} else if ctx.Err() != nil {
		return res, ctx.Err()
	}

	// Top-level sessions are always read (human-first default). Direct child
	// sessions (parent_id set whose parent is a top-level session) are read only
	// when the opt-in orchestrator matcher is active, and grandchildren are
	// never selected (ADR 0016: direct children only, no deeper hierarchy).
	sessions, err := readOpencodeSessionRows(ctx, db,
		`SELECT id, IFNULL(parent_id, ''), IFNULL(directory, ''), IFNULL(title, ''), IFNULL(version, ''), IFNULL(model, ''), time_created, time_updated
		 FROM session_v2 WHERE parent_id IS NULL ORDER BY time_created, id`)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, openCodeSchemaError()
	}
	if pOpts.OrchestratorMatcher.Active() {
		children, childErr := readOpencodeSessionRows(ctx, db,
			`SELECT id, IFNULL(parent_id, ''), IFNULL(directory, ''), IFNULL(title, ''), IFNULL(version, ''), IFNULL(model, ''), time_created, time_updated
			 FROM session_v2 WHERE parent_id IS NOT NULL
			   AND parent_id IN (SELECT id FROM session_v2 WHERE parent_id IS NULL)
			 ORDER BY time_created, id`)
		if childErr != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, openCodeSchemaError()
		}
		sessions = append(sessions, children...)
	}

	repoRoot := normalizeAbs(pOpts.RepoRoot)
	for _, s := range sessions {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if s.ID == "" {
			continue
		}
		if s.ParentID != "" {
			// Direct child session: structural orchestrator classification. Only
			// read when the opt-in matcher could select it from known metadata;
			// obviously unmatched child history is skipped without reading
			// messages, and no watermark is stored for unmatched children.
			if !pOpts.OrchestratorMatcher.Active() {
				continue
			}
			if !pOpts.OrchestratorMatcher.MayMatchSession(SourceOpenCode, s.ID, s.Title) {
				continue
			}
		}
		sessionDirRaw := strings.TrimSpace(s.Directory)
		if sessionDirRaw == "" || repoRoot == "" {
			continue
		}
		sessionDir, relevant, direct := openCodeSessionDirectory(sessionDirRaw, pOpts.RawRepoRoot, repoRoot)
		if !relevant {
			continue
		}
		res.Info.VisibleCount++
		var prevState ConversationState
		hasPrevState := false
		if pOpts.Conversations != nil {
			if st, ok := pOpts.Conversations[s.ID]; ok {
				prevState = st
				hasPrevState = true
			}
		}
		var prevCursor *openCodeCursor
		if hasPrevState && len(prevState.Cursor) > 0 {
			var c openCodeCursor
			if json.Unmarshal(prevState.Cursor, &c) == nil {
				prevCursor = &c
			}
		}
		sig, sigErr := readOpenCodeSignature(ctx, db, s.ID, hasParts)
		if sigErr != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, openCodeSchemaError()
		}
		if prevCursor != nil && openCodeSignatureMatches(prevCursor, sig) {
			continue // no new session data: no message history read
		}
		res.Info.ScannedCount++
		cursor := openCodeCursor{}
		if prevCursor != nil {
			cursor = *prevCursor
		}
		msgRows, msgErr := readOpenCodeMessages(ctx, db, s.ID, cursor.LastRowSeq)
		if msgErr != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, openCodeSchemaError()
		}
		partsByMessage := map[string][]opencodeContentPart{}
		if hasParts && len(msgRows) > 0 {
			var assistantIDs []string
			for _, m := range msgRows {
				if m.Type == "assistant" && m.ID != "" {
					assistantIDs = append(assistantIDs, m.ID)
				}
			}
			if len(assistantIDs) > 0 {
				partsByMessage, msgErr = readOpenCodeParts(ctx, db, s.ID, assistantIDs)
				if msgErr != nil {
					if ctx.Err() != nil {
						return res, ctx.Err()
					}
					return res, openCodeSchemaError()
				}
			}
		}
		startSequence := 0
		if hasPrevState {
			startSequence = prevState.LastSequence
		}
		parsed := processOpenCodeExchange(s, cursor, startSequence, msgRows, partsByMessage, sessionDir, direct, pOpts.Now)
		res.Warnings = append(res.Warnings, parsed.warnings...)
		// Store the signature only when the whole session state read was
		// consumed; when an unfinished turn forced the cursor to stay before its
		// prompt, zero the signature so the next commit rescans from the cursor.
		if parsed.incompleteAtEnd {
			parsed.nextCursor.MessageCount = 0
			parsed.nextCursor.LastMessageUpdate = 0
			parsed.nextCursor.LastMessageSeq = 0
			parsed.nextCursor.PartCount = 0
			parsed.nextCursor.LastPartUpdate = 0
		} else {
			parsed.nextCursor.MessageCount = sig.MessageCount
			parsed.nextCursor.LastMessageUpdate = sig.LastMessageUpdate
			parsed.nextCursor.LastMessageSeq = sig.LastMessageSeq
			parsed.nextCursor.PartCount = sig.PartCount
			parsed.nextCursor.LastPartUpdate = sig.LastPartUpdate
		}
		if len(parsed.prompts) == 0 && parsed.nextCursor.LastRowSeq == cursor.LastRowSeq && parsed.incompleteAtEnd {
			// Nothing consumed; avoid emitting a no-op cursor update.
			continue
		}
		cursorJSON, _ := json.Marshal(parsed.nextCursor)
		res.Sessions = append(res.Sessions, CapturedSession{
			Source:          SourceOpenCode,
			ConversationID:  s.ID,
			ParentID:        s.ParentID,
			Title:           s.Title,
			WorkspaceRoots:  []string{sessionDir},
			Direct:          direct,
			Prompts:         parsed.prompts,
			ExcludedPrompts: parsed.excluded,
			ExcludedReasons: parsed.reasons,
			Cursor:          cursorJSON,
		})
	}
	if finalIdentity := openCodeFileIdentityFor(dbPath); finalIdentity != nil {
		res.State, _ = json.Marshal(finalIdentity)
	}
	return res, nil
}

func readOpencodeSessionRows(ctx context.Context, db *sql.DB, query string) ([]opencodeSessionRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []opencodeSessionRow
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var s opencodeSessionRow
		if scanErr := rows.Scan(&s.ID, &s.ParentID, &s.Directory, &s.Title, &s.Version, &s.ModelJSON, &s.TimeCreated, &s.TimeUpdated); scanErr != nil {
			continue
		}
		sessions = append(sessions, s)
	}
	if rerr := rows.Err(); rerr != nil {
		return nil, rerr
	}
	return sessions, nil
}

func openCodeSignatureMatches(c *openCodeCursor, sig opencodeSignature) bool {
	return c.MessageCount == sig.MessageCount &&
		c.LastMessageUpdate == sig.LastMessageUpdate &&
		c.LastMessageSeq == sig.LastMessageSeq &&
		c.PartCount == sig.PartCount &&
		c.LastPartUpdate == sig.LastPartUpdate
}

func readOpenCodeSignature(ctx context.Context, db *sql.DB, sessionID string, hasParts bool) (opencodeSignature, error) {
	var sig opencodeSignature
	if err := ctx.Err(); err != nil {
		return sig, err
	}
	if err := db.QueryRowContext(ctx,
		`SELECT count(*), IFNULL(max(time_updated), 0), IFNULL(max(seq), 0) FROM session_message WHERE session_id = ?`, sessionID).
		Scan(&sig.MessageCount, &sig.LastMessageUpdate, &sig.LastMessageSeq); err != nil {
		return sig, err
	}
	if hasParts {
		if err := ctx.Err(); err != nil {
			return sig, err
		}
		if err := db.QueryRowContext(ctx,
			`SELECT count(*), IFNULL(max(time_updated), 0) FROM session_part WHERE session_id = ?`, sessionID).
			Scan(&sig.PartCount, &sig.LastPartUpdate); err != nil {
			return sig, err
		}
	}
	return sig, nil
}

func readOpenCodeMessages(ctx context.Context, db *sql.DB, sessionID string, afterSeq int64) ([]opencodeMessageRow, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	query := `SELECT id, type, seq, time_created, time_updated, IFNULL(data, '') FROM session_message WHERE session_id = ?`
	args := []any{sessionID}
	if afterSeq > 0 {
		query += ` AND seq > ?`
		args = append(args, afterSeq)
	}
	query += ` ORDER BY seq`
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []opencodeMessageRow
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var m opencodeMessageRow
		if err := rows.Scan(&m.ID, &m.Type, &m.Seq, &m.TimeCreated, &m.TimeUpdated, &m.Data); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func readOpenCodeParts(ctx context.Context, db *sql.DB, sessionID string, messageIDs []string) (map[string][]opencodeContentPart, error) {
	out := map[string][]opencodeContentPart{}
	const chunk = 400
	for start := 0; start < len(messageIDs); start += chunk {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := start + chunk
		if end > len(messageIDs) {
			end = len(messageIDs)
		}
		ids := messageIDs[start:end]
		var placeholders []string
		args := make([]any, 0, len(ids)+1)
		args = append(args, sessionID)
		for range ids {
			placeholders = append(placeholders, "?")
		}
		for _, id := range ids {
			args = append(args, id)
		}
		q := `SELECT message_id, ordinal, type, IFNULL(call_id, ''), IFNULL(time_created, 0), IFNULL(time_updated, 0), IFNULL(data, '')
		      FROM session_part WHERE session_id = ? AND message_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY message_id, ordinal`
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if err := ctx.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			var p opencodePartRow
			if err := rows.Scan(&p.MessageID, &p.Ordinal, &p.Type, &p.CallID, &p.TimeCreated, &p.TimeUpdated, &p.Data); err != nil {
				continue
			}
			var part opencodeContentPart
			if err := json.Unmarshal([]byte(p.Data), &part); err != nil {
				continue
			}
			if part.Type == "" {
				part.Type = p.Type
			}
			out[p.MessageID] = append(out[p.MessageID], part)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}

type opencodeExchangeResult struct {
	prompts         []PromptRecord
	excluded        int
	reasons         []string
	warnings        []string
	nextCursor      openCodeCursor
	incompleteAtEnd bool
}

func processOpenCodeExchange(session opencodeSessionRow, cursor openCodeCursor, startSequence int, rows []opencodeMessageRow, partsByMessage map[string][]opencodeContentPart, workspaceRoot string, direct bool, now time.Time) opencodeExchangeResult {
	res := opencodeExchangeResult{}
	res.nextCursor = openCodeCursor{LastRowSeq: cursor.LastRowSeq}
	sessionModel := ""
	if trimmed := strings.TrimSpace(session.ModelJSON); trimmed != "" && trimmed != "null" {
		var ref opencodeModelRef
		if json.Unmarshal([]byte(trimmed), &ref) == nil {
			sessionModel = strings.TrimSpace(ref.ID)
		}
	}
	nextSequence := startSequence + 1
	if nextSequence < 1 {
		nextSequence = 1
	}
	safeSeq := cursor.LastRowSeq
	var pending *opencodePendingPrompt

	finalize := func(p *opencodePendingPrompt) {
		if p == nil {
			return
		}
		if !isPromptTextUsable(p.text) {
			res.excluded++
			res.reasons = append(res.reasons, "empty or attachment-only user prompt (images/attachments are not captured)")
			safeSeq = p.lastSeq
			return
		}
		prompt := PromptRecord{
			Source:         SourceOpenCode,
			ConversationID: session.ID,
			Timestamp:      opencodeTimestamp(p.timestampMs, session.TimeCreated),
			Prompt:         p.text,
			Model:          firstNonEmpty(p.models, sessionModel),
			PromptOrigin:   PromptOriginHuman,
			Agent:          strings.TrimSpace(p.agent),
		}
		if session.ParentID != "" {
			// Structural direct-child identification (ADR 0016): a prompt from a
			// child session is orchestrator-classified; shared Sync decides opt-in
			// matching and ParentConversationID links to the top-level parent.
			prompt.PromptOrigin = PromptOriginOrchestrator
			prompt.ParentConversationID = session.ParentID
		}
		if p.timestampMs <= 0 {
			prompt.TimestampBasis = "exchange"
		}
		if len(p.models) > 0 {
			prompt.MessageModels = append([]string(nil), p.models...)
		}
		if p.reasoning.Len() > 0 {
			prompt.Reasoning = strings.TrimSpace(p.reasoning.String())
		}
		if len(p.changed) > 0 {
			prompt.FilesChanged = append([]string(nil), p.changed...)
		}
		if len(p.hints) > 0 {
			prompt.PathHints = append([]string(nil), p.hints...)
		}
		if usage := p.usage.logschemaUsage(); usage != nil {
			prompt.Usage = usage
		}
		prompt.Sequence = nextSequence
		nextSequence++
		prompt.EntryID = strings.TrimSpace(p.userRowID)
		if prompt.EntryID == "" {
			prompt.EntryID = fmt.Sprintf("%s#%d", session.ID, prompt.Sequence)
		}
		res.prompts = append(res.prompts, prompt)
		safeSeq = p.lastSeq
	}

	for _, row := range rows {
		var msg opencodeNativeMessage
		parseErr := json.Unmarshal([]byte(row.Data), &msg)
		switch row.Type {
		case "user":
			if pending != nil {
				finalize(pending)
				pending = nil
			}
			if parseErr != nil {
				res.excluded++
				res.reasons = append(res.reasons, "malformed OpenCode user record")
				safeSeq = row.Seq
				continue
			}
			tsMs := msg.Time.Created
			if tsMs == 0 {
				tsMs = row.TimeCreated
			}
			pending = &opencodePendingPrompt{
				userRowID:    row.ID,
				userSeq:      row.Seq,
				startSeq:     row.Seq,
				lastSeq:      row.Seq,
				timestampMs:  tsMs,
				text:         msg.Text,
				started:      true,
				reasoningSet: map[string]bool{},
				changedSeen:  map[string]bool{},
				hintsSeen:    map[string]bool{},
			}
		case "assistant":
			if parseErr != nil {
				res.warnings = append(res.warnings, "opencode: skipped a malformed assistant message record")
				if pending != nil {
					pending.lastSeq = row.Seq
				} else {
					safeSeq = row.Seq
				}
				continue
			}
			if pending == nil {
				// Orphan assistant row after an already-consumed prompt.
				safeSeq = row.Seq
				continue
			}
			pending.hasAssistant = true
			if agent := strings.TrimSpace(msg.Agent); agent != "" && pending.agent == "" {
				pending.agent = agent
			}
			if msg.Model != nil && strings.TrimSpace(msg.Model.ID) != "" {
				pending.models = append(pending.models, strings.TrimSpace(msg.Model.ID))
			}
			pending.usage.add(msg.Tokens)
			if msg.Finish == "stop" || msg.Finish == "error" || (msg.Time.Completed != 0 && msg.Finish == "") {
				pending.closed = true
			}
			parts := partsByMessage[row.ID]
			if len(parts) == 0 {
				parts = msg.Content
			}
			for i := range parts {
				processOpenCodePart(&parts[i], workspaceRoot, pending)
			}
			pending.lastSeq = row.Seq
		case "idle":
			if pending != nil {
				pending.closed = true
				pending.lastSeq = row.Seq
			} else {
				safeSeq = row.Seq
			}
		case "system", "synthetic", "skill", "compaction", "shell", "agent-switched", "model-switched", "location-switched":
			// Scaffolding / user shell commands / compaction / lifecycle records are
			// not human model prompts (D11). If they follow a user prompt, they are
			// still consumed as part of that turn for cursor purposes.
			if pending != nil {
				pending.lastSeq = row.Seq
			} else {
				safeSeq = row.Seq
			}
		default:
			// Unknown record types are skipped and consumed defensively.
			if pending != nil {
				pending.lastSeq = row.Seq
			} else {
				safeSeq = row.Seq
			}
		}
	}
	if pending != nil {
		if pending.closed || !pending.hasAssistant {
			if !pending.hasAssistant && !pending.closed {
				// A trailing user row with no assistant response yet: wait for the
				// next commit (mid-turn). Leave the cursor before its prompt.
				res.incompleteAtEnd = true
			} else {
				finalize(pending)
			}
		} else {
			// Assistant step(s) exist but the turn has not finished (streaming or
			// waiting for the next tool-call step). Wait for the next commit.
			res.incompleteAtEnd = true
		}
	}
	if !res.incompleteAtEnd {
		// Safe sequence includes trailing rows consumed in this read.
		if len(rows) > 0 && pending == nil {
			last := rows[len(rows)-1].Seq
			if last > safeSeq {
				safeSeq = last
			}
		}
	}
	res.nextCursor.LastRowSeq = safeSeq
	return res
}

func opencodeTimestamp(ms int64, fallbackMs int64) time.Time {
	if ms <= 0 {
		ms = fallbackMs
	}
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func firstNonEmpty(values []string, fallback string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return strings.TrimSpace(fallback)
}

func processOpenCodePart(part *opencodeContentPart, workspaceRoot string, pending *opencodePendingPrompt) {
	switch part.Type {
	case "reasoning":
		text := strings.TrimSpace(part.Text)
		if text == "" {
			return // encrypted-only reasoning has no decoded text; omit
		}
		key := text
		if !pending.reasoningSet[key] {
			pending.reasoningSet[key] = true
			if pending.reasoning.Len() > 0 {
				pending.reasoning.WriteString("\n\n")
			}
			pending.reasoning.WriteString(text)
		}
	case "tool":
		addPaths := func(paths []string, changed bool) {
			for _, p := range paths {
				abs := resolveToolPath(workspaceRoot, p)
				if abs == "" {
					continue
				}
				if !pending.hintsSeen[abs] {
					pending.hintsSeen[abs] = true
					pending.hints = append(pending.hints, abs)
				}
				if changed && !pending.changedSeen[abs] {
					pending.changedSeen[abs] = true
					pending.changed = append(pending.changed, abs)
				}
			}
		}
		toolName := strings.ToLower(strings.TrimSpace(part.Name))
		inputPaths, workdir, command := extractOpenCodeToolInput(part)
		if isWriteToolName(toolName) {
			addPaths(inputPaths, true)
		} else {
			addPaths(inputPaths, false)
		}
		if workdir != "" {
			addPaths([]string{workdir}, false)
		}
		if toolName == "shell" || toolName == "bash" || toolName == "execute" || command != "" {
			for _, hint := range extractShellPathHints(command, workspaceRoot) {
				addPaths([]string{hint}, false)
			}
		}
	case "text":
		// Agent output text is not stored (no full transcript); only prompt text,
		// reasoning tail and file evidence are mapped.
	default:
		// Unknown/streaming content parts are ignored.
	}
}

func extractOpenCodeToolInput(part *opencodeContentPart) (paths []string, workdir, command string) {
	if part.State == nil || len(part.State.Input) == 0 {
		return nil, "", ""
	}
	var obj map[string]any
	if err := json.Unmarshal(part.State.Input, &obj); err != nil {
		var partial string
		if json.Unmarshal(part.State.Input, &partial) == nil {
			if strings.HasPrefix(strings.TrimSpace(partial), "{") {
				if err2 := json.Unmarshal([]byte(partial), &obj); err2 != nil {
					return nil, "", ""
				}
			} else {
				return nil, "", ""
			}
		} else {
			return nil, "", ""
		}
	}
	collect := func(key string) []string {
		var out []string
		for k, v := range obj {
			if !strings.EqualFold(k, key) {
				continue
			}
			switch val := v.(type) {
			case string:
				if strings.TrimSpace(val) != "" {
					out = append(out, val)
				}
			case []any:
				for _, item := range val {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						out = append(out, s)
					}
				}
			}
		}
		return out
	}
	// Real OpenCode edit/write/read tools use "path"; some variants use filePath.
	paths = append(paths, collect("path")...)
	paths = append(paths, collect("filePath")...)
	paths = append(paths, collect("file_path")...)
	paths = append(paths, collect("file")...)
	if wd := collect("workdir"); len(wd) > 0 {
		workdir = wd[0]
	} else if wd := collect("cwd"); len(wd) > 0 {
		workdir = wd[0]
	}
	if cmd := collect("command"); len(cmd) > 0 {
		command = cmd[0]
	}
	return dedupeStrings(paths), workdir, command
}

func isWriteToolName(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "write", "edit", "patch", "apply_patch", "applypatch", "create_file", "createfile",
		"delete_file", "deletefile", "insert_edit_into_file", "replace_string_in_file",
		"multi_replace_string_in_file", "edit_file", "editfile", "write_file", "writefile":
		return true
	}
	return strings.Contains(name, "edit") || strings.Contains(name, "patch") || strings.Contains(name, "write")
}

// extractShellPathHints extracts conservative file/path-looking tokens from a
// shell command for multi-repo attribution. It never treats bare words or
// flags as paths and ignores URLs and shell variables.
func extractShellPathHints(command, workspaceRoot string) []string {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range command {
		switch r {
		case ' ', '\t', '\n', '\r', ';', '|', '&', '<', '>', '(', ')':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	var out []string
	for _, raw := range tokens {
		tok := strings.Trim(raw, "\"'`,:[]{}")
		if i := strings.Index(tok, "="); i > 0 && i < len(tok)-1 {
			tok = strings.Trim(tok[i+1:], "\"'`,")
		}
		if tok == "" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "$") || strings.Contains(tok, "://") {
			continue
		}
		looksPath := strings.ContainsAny(tok, `/\`) || strings.HasPrefix(tok, ".") ||
			strings.Contains(filepath.Base(tok), ".")
		if !looksPath {
			continue
		}
		// Reject known non-path dotted words.
		lower := strings.ToLower(tok)
		if lower == "." || lower == ".." || strings.HasPrefix(lower, "http") || strings.HasSuffix(lower, ".") {
			continue
		}
		out = append(out, resolveToolPath(workspaceRoot, tok))
	}
	return dedupeStrings(out)
}

func dedupeStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
