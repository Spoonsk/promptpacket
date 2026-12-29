package capture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// Claude Code capture provider (source id "claudecode"). Claude Code writes
// local session transcripts as JSONL under its config directory's projects
// subdirectory (~/.claude/projects/<encoded-project>/<session>.jsonl). The
// provider reads those files read-only at hook time with bounded reads, strict
// fail-loud diagnostics for malformed transcript structure, byte-identical
// incremental file-identity cursors, and our own capture-time redaction.
//
// Format assumptions (checked against the public Claude Code JSONL format
// descriptions and SpecStory's open claudecode provider; no live real-world
// Claude Code transcript was validated in this change):
//   - Session files are direct *.jsonl children of a project directory under
//     the projects root. Nested session/<id>/subagents/ transcripts and
//     tool-results/ files are not session prompts and are not read; orphaned
//     backup transcripts (*.orphaned-*) are skipped to avoid duplicates.
//   - Records are JSON objects with `type` ("user", "assistant", "system",
//     "summary", ...), `uuid`, `parentUuid`, `sessionId`, `timestamp` (ISO
//     8601), `cwd`, `isSidechain`, `isMeta`, `isCompactSummary`,
//     `isApiErrorMessage`, optional `origin.kind` and `message`.
//   - Human prompts are `type:"user"` records with string content or text
//     content blocks, excluding tool results, sidechain/subagent records,
//     meta/injected records, compaction summaries, warmup/synthetic records,
//     slash-command scaffolding tags, task notifications and `!` shell
//     commands (stored as <bash-input>/<bash-stdout>/<bash-stderr> or a
//     leading `!`).
//   - Decoded `type:"thinking"` blocks on assistant records are the optional
//     reasoning source; empty/signed-only/redacted_thinking blocks are opaque
//     and omitted. Assistant `message.model` is the per-message model and
//     `message.usage`'s four token fields map to normalized usage.
//   - Assistant `tool_use` inputs provide path hints and write/edit changed
//     paths; `cwd` on each record resolves relative paths.
//   - Unknown record types and unknown content block types are ignored
//     forward-compatibly. Malformed JSONL lines or malformed required
//     structure on a `user`/`assistant` record warn loudly value-free and
//     skip that session's prompts rather than silently dropping them.
const (
	// ClaudeUserDataDirConfigKey is the local per-clone git config key
	// (multivalue) naming Claude Code config directories (the directory whose
	// child is `projects`, normally ~/.claude) or projects directories. It is
	// optional local config for Remote-SSH/dev-container mounts and tests; it
	// is never committed. Values may optionally be prefixed with "claudecode:".
	ClaudeUserDataDirConfigKey = "promptpacket.claudecodeUserDataDir"

	claudeCodeExplicitPrefix = "claudecode:"
	claudeProjectsDirName    = "projects"

	// maxClaudeSessionFileBytes bounds one Claude Code JSONL session read on
	// the commit path; oversized files are skipped with a value-free warning.
	maxClaudeSessionFileBytes int64 = 64 << 20
	// maxClaudeSessionFiles bounds the number of session files discovered per
	// capture/doctor pass so a large projects tree cannot unbounded the commit
	// path.
	maxClaudeSessionFiles = 2000
	// maxClaudeHeaderBytes bounds the metadata-only header scan used by
	// doctor inspection (session id and cwd only, never prompt content).
	maxClaudeHeaderBytes int64 = 256 << 10
)

type claudeCodeProvider struct{}

func (claudeCodeProvider) Name() string { return SourceClaudeCode }

func (claudeCodeProvider) Capture(ctx context.Context, opts ProviderOptions) (ProviderResult, error) {
	return captureClaudeCode(ctx, opts)
}

func (claudeCodeProvider) Inspect(ctx context.Context, opts ProviderOptions) (ProviderInspection, error) {
	return inspectClaudeCode(ctx, opts)
}

// claudecodeFileStamp is local file-identity metadata only (no prompt or
// session content), stored in cursors and provider state.
type claudecodeFileStamp struct {
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
}

type claudecodeFileIdentity struct {
	Path            string `json:"path"`
	Size            int64  `json:"size"`
	ModTimeUnixNano int64  `json:"modTimeUnixNano"`
	SessionID       string `json:"sessionId,omitempty"`
	Relevant        bool   `json:"relevant,omitempty"`
}

type claudecodeState struct {
	Files []claudecodeFileIdentity `json:"files,omitempty"`
}

// claudecodeCursor is the provider-owned per-conversation cursor stored
// opaquely in ConversationState.Cursor. Files are the session transcript file
// metadata consumed for the conversation; CapturedEntryIDs records the stable
// native prompt uuids already emitted so a resume/reparse never re-emits an
// already captured prompt (transport triple dedupe is the final backstop).
type claudecodeCursor struct {
	Store            string                `json:"store,omitempty"`
	Files            []claudecodeFileStamp `json:"files,omitempty"`
	CapturedEntryIDs []string              `json:"capturedEntryIds,omitempty"`
}

type claudecodeFileInfo struct {
	Path            string
	Size            int64
	ModTimeUnixNano int64
	ProjectDirName  string
	SessionHint     string
}

type claudeCodeDiscovery struct {
	projectsRoots       []string
	overrideConfigured  bool
	hasExplicitList     bool
	missingOverrides    []string
	defaultRootRejected bool
	warnings            []string
	fixes               []string
}

func defaultClaudeProjectsRootRaw() (path string, fromEnv bool) {
	if cfg := strings.TrimSpace(getenvFunc("CLAUDE_CONFIG_DIR")); cfg != "" {
		return filepath.Join(filepath.FromSlash(cfg), claudeProjectsDirName), true
	}
	home, err := userHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", false
	}
	return filepath.Join(home, ".claude", claudeProjectsDirName), false
}

// claudeProjectsCandidate resolves a configured value to a projects root.
// Both the Claude config directory (containing projects/) and the projects
// directory itself are accepted (like the Copilot workspaceStorage override
// accepting the User-data directory or workspaceStorage directly).
func claudeProjectsCandidate(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" || isNonLocalWindowsPath(v) {
		return ""
	}
	v = filepath.Clean(filepath.FromSlash(v))
	if strings.EqualFold(filepath.Base(v), claudeProjectsDirName) {
		return v
	}
	return filepath.Join(v, claudeProjectsDirName)
}

func resolveClaudeOverridesForProvider(ctx context.Context, pOpts ProviderOptions) (overrides []string, configured, hasExplicitList bool, warnings, fixes []string) {
	add := func(raw string, fromConfig bool) {
		v := strings.TrimSpace(raw)
		prefix := false
		if strings.HasPrefix(strings.ToLower(v), claudeCodeExplicitPrefix) {
			prefix = true
			v = strings.TrimSpace(v[len(claudeCodeExplicitPrefix):])
		}
		if v == "" {
			if fromConfig || prefix {
				warnings = append(warnings, ClaudeUserDataDirConfigKey+" has an empty value; ignored")
				fixes = append(fixes, "Set "+ClaudeUserDataDirConfigKey+" to the local Claude Code config directory (containing projects/) or remove the empty local git config value")
			}
			return
		}
		if isNonLocalWindowsPath(v) {
			warnings = append(warnings, "configured Claude Code projects override is a non-local UNC/device path; rejected (local paths only)")
			fixes = append(fixes, "Set "+ClaudeUserDataDirConfigKey+" to a local mounted Claude Code config directory (or projects directory); Windows UNC/device paths are rejected before any filesystem access")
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
	hasExplicitList = len(pOpts.ExplicitLocations) > 0
	for _, raw := range pOpts.ExplicitLocations {
		configured = true
		add(raw, false)
	}
	if strings.TrimSpace(pOpts.Repo.Root) != "" || strings.TrimSpace(pOpts.Repo.GitDir) != "" {
		values, err := pOpts.Repo.ConfigGetAllContext(ctx, ClaudeUserDataDirConfigKey)
		if err != nil {
			if ctx.Err() == nil {
				warnings = append(warnings, "could not read "+ClaudeUserDataDirConfigKey+" from local git config; Claude Code projects override ignored (default discovery still runs)")
				fixes = append(fixes, "Check the repository's local git configuration and set "+ClaudeUserDataDirConfigKey+" to the local Claude Code config directory (containing projects/) if needed")
			}
		} else if values != nil {
			configured = true
			for _, raw := range values {
				add(raw, true)
			}
		}
	}
	return overrides, configured, hasExplicitList, warnings, fixes
}

func discoverClaudeCodeLocations(ctx context.Context, pOpts ProviderOptions) claudeCodeDiscovery {
	var d claudeCodeDiscovery
	var overrides []string
	overrides, d.overrideConfigured, d.hasExplicitList, d.warnings, d.fixes = resolveClaudeOverridesForProvider(ctx, pOpts)
	addRoot := func(p string) {
		if p == "" {
			return
		}
		for _, seen := range d.projectsRoots {
			if pathsEqual(seen, p) {
				return
			}
		}
		d.projectsRoots = append(d.projectsRoots, p)
	}
	for _, raw := range overrides {
		candidate := claudeProjectsCandidate(raw)
		if candidate == "" {
			continue
		}
		if isReadableDir(candidate) {
			addRoot(normalizeAbs(candidate))
		} else {
			d.missingOverrides = append(d.missingOverrides, candidate)
		}
	}
	defaultRaw, fromEnv := defaultClaudeProjectsRootRaw()
	if !d.overrideConfigured && !d.hasExplicitList {
		if defaultRaw != "" && isNonLocalWindowsPath(defaultRaw) {
			d.defaultRootRejected = true
			d.warnings = append(d.warnings, "Claude Code default projects path is a non-local UNC/device path; rejected (missing log for this source)")
			d.fixes = append(d.fixes, "Set "+ClaudeUserDataDirConfigKey+" to a local mounted Claude Code config directory (containing projects/); Windows UNC/device paths are rejected")
		} else if defaultRaw != "" && isReadableDir(defaultRaw) {
			addRoot(normalizeAbs(defaultRaw))
		} else if defaultRaw != "" && fromEnv {
			d.warnings = append(d.warnings, "claudecode: CLAUDE_CONFIG_DIR projects path is missing or unreadable: "+defaultRaw+" (missing log for this source)")
			d.fixes = append(d.fixes, "Set CLAUDE_CONFIG_DIR to the Claude Code config directory containing projects/, or set "+ClaudeUserDataDirConfigKey+" to a readable local mount")
		}
	}
	for _, missing := range d.missingOverrides {
		d.warnings = append(d.warnings, "claudecode: configured Claude Code projects override ("+ClaudeUserDataDirConfigKey+") path is missing or unreadable: "+missing+" (missing log for this source)")
		d.fixes = append(d.fixes, "Mount the host ~/.claude directory (or its projects directory) and set local config: git config --local --add "+ClaudeUserDataDirConfigKey+" <directory containing projects/>")
	}
	if len(d.projectsRoots) == 0 && !d.overrideConfigured && !d.hasExplicitList && !d.defaultRootRejected && appLooksRemoteContainer() {
		d.warnings = append(d.warnings, "claudecode: Claude Code projects directory is not visible in this Remote-SSH/dev-container environment; mount the host ~/.claude directory and set "+ClaudeUserDataDirConfigKey+" to capture Claude Code sessions (missing log for this source)")
		d.fixes = append(d.fixes, "Mount the host ~/.claude directory and set local config: git config --local --add "+ClaudeUserDataDirConfigKey+" <mount>/.claude")
	}
	return d
}

// encodeClaudeProjectDirName mirrors Claude Code's project folder naming:
// every character outside [A-Za-z0-9-] becomes '-'. On Unix "/Users/me/app"
// -> "-Users-me-app"; on Windows "C:\\Users\\Me\\app" -> "C--Users-Me-app".
func encodeClaudeProjectDirName(p string) string {
	var b strings.Builder
	b.Grow(len(p))
	for _, r := range p {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func isSafeClaudeSessionID(id string) bool {
	if id == "" || id == "." || id == ".." || !utf8.ValidString(id) {
		return false
	}
	if isNonLocalWindowsPath(id) || strings.ContainsAny(id, `/\:`) || strings.ContainsRune(id, 0) {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return filepath.Base(id) == id
}

func claudeSafeSessionLabel(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || !utf8.ValidString(id) {
		return "(unnamed session)"
	}
	runes := []rune(id)
	if len(runes) > 128 {
		runes = runes[:128]
	}
	id = string(runes)
	if !isSafeClaudeSessionID(id) {
		return "(unnamed session)"
	}
	return id
}

func claudeFileStem(path string) string {
	base := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(base), ".jsonl") {
		base = base[:len(base)-len(".jsonl")]
	}
	return strings.TrimSpace(base)
}

// listClaudeSessionFiles enumerates direct *.jsonl session transcripts under
// the project directories of each projects root. Symlinks are not followed
// (top-level symlinked project directories and session files are skipped), and
// nested session/<id>/subagents or tool-results files are intentionally not
// traversed. The scan is bounded by maxClaudeSessionFiles and ctx.
func listClaudeSessionFiles(ctx context.Context, roots []string) (files []claudecodeFileInfo, warnings []string, capped bool, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	symlinksSkipped := 0
	unreadableDirs := 0
	for _, root := range roots {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		if strings.TrimSpace(root) == "" || isNonLocalWindowsPath(root) {
			continue
		}
		entries, rerr := os.ReadDir(root)
		if rerr != nil {
			unreadableDirs++
			continue
		}
		for _, projectEntry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, nil, false, err
			}
			if projectEntry.Type()&os.ModeSymlink != 0 {
				symlinksSkipped++
				continue
			}
			if !projectEntry.IsDir() {
				continue
			}
			projectDirName := projectEntry.Name()
			projectDir := filepath.Join(root, projectDirName)
			if isNonLocalWindowsPath(projectDir) || !isWithin(root, projectDir) {
				continue
			}
			sessionEntries, serr := os.ReadDir(projectDir)
			if serr != nil {
				unreadableDirs++
				continue
			}
			for _, entry := range sessionEntries {
				if err := ctx.Err(); err != nil {
					return nil, nil, false, err
				}
				if entry.Type()&os.ModeSymlink != 0 {
					symlinksSkipped++
					continue
				}
				if entry.IsDir() {
					continue
				}
				name := entry.Name()
				lower := strings.ToLower(name)
				if !strings.HasSuffix(lower, ".jsonl") || strings.Contains(lower, ".orphaned-") {
					continue
				}
				if len(files) >= maxClaudeSessionFiles {
					capped = true
					break
				}
				path := filepath.Join(projectDir, name)
				if isNonLocalWindowsPath(path) || !isWithin(projectDir, path) {
					continue
				}
				info, ierr := os.Stat(path)
				if ierr != nil || !info.Mode().IsRegular() {
					unreadableDirs++
					continue
				}
				files = append(files, claudecodeFileInfo{
					Path:            path,
					Size:            info.Size(),
					ModTimeUnixNano: info.ModTime().UnixNano(),
					ProjectDirName:  projectDirName,
					SessionHint:     claudeFileStem(path),
				})
			}
			if capped {
				break
			}
		}
		if capped {
			break
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if symlinksSkipped > 0 {
		warnings = append(warnings, "claudecode: skipped symlinked Claude Code session entry (symlinks are not followed)")
	}
	if unreadableDirs > 0 {
		warnings = append(warnings, fmt.Sprintf("claudecode: skipped %d unreadable or non-regular Claude Code session entr(ies)", unreadableDirs))
	}
	if capped {
		warnings = append(warnings, fmt.Sprintf("claudecode: stopped scanning after %d session files (bounded scan limit); remaining Claude Code session files were not inspected", maxClaudeSessionFiles))
	}
	return files, warnings, capped, nil
}

// --- transcript parsing -----------------------------------------------------

type claudeOrigin struct {
	Kind string `json:"kind"`
}

type claudeRecordDetail struct {
	Type              string          `json:"type"`
	UUID              string          `json:"uuid"`
	SessionID         string          `json:"sessionId"`
	Timestamp         string          `json:"timestamp"`
	Cwd               string          `json:"cwd"`
	IsSidechain       bool            `json:"isSidechain"`
	IsMeta            bool            `json:"isMeta"`
	IsCompactSummary  bool            `json:"isCompactSummary"`
	IsApiErrorMessage bool            `json:"isApiErrorMessage"`
	TurnOrigin        string          `json:"turnOrigin"`
	Origin            *claudeOrigin   `json:"origin"`
	Message           json.RawMessage `json:"message"`
}

type claudeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
	Model   string          `json:"model"`
	ID      string          `json:"id"`
	Usage   json.RawMessage `json:"usage"`
}

type claudeUsageRaw struct {
	InputTokens              *int64 `json:"input_tokens"`
	OutputTokens             *int64 `json:"output_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
}

type claudeRecord struct {
	Type              string
	UUID              string
	SessionID         string
	Timestamp         string
	TimestampTime     time.Time
	TimestampOK       bool
	Cwd               string
	IsSidechain       bool
	IsMeta            bool
	IsCompactSummary  bool
	IsApiErrorMessage bool
	OriginKind        string
	TurnOrigin        string
	Role              string
	Content           json.RawMessage
	Model             string
	MessageID         string
	Usage             *claudeUsageRaw
	File              string
	Line              int
}

func parseClaudeTimestamp(raw string) (time.Time, bool) {
	ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, false
	}
	return ts.UTC(), true
}

type claudeParsedFile struct {
	Records          []claudeRecord
	SessionID        string
	SessionCwd       string
	MalformedLines   int
	MalformedRecords int
}

func rawJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}

// parseClaudeTranscriptFile reads and strictly-parses one Claude Code JSONL
// session file. Unrelated record types are ignored tolerantly; malformed JSONL
// lines and malformed required structure on user/assistant records are counted
// so the caller can fail loud value-free.
func parseClaudeTranscriptFile(ctx context.Context, info claudecodeFileInfo) (claudeParsedFile, error) {
	var parsed claudeParsedFile
	parsed.SessionID = strings.TrimSpace(info.SessionHint)
	sessionIDSet := false
	if strings.TrimSpace(info.Path) == "" || isNonLocalWindowsPath(info.Path) {
		return parsed, errors.New("non-local path")
	}
	if linfo, lerr := os.Lstat(info.Path); lerr != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		if lerr != nil {
			return parsed, lerr
		}
		return parsed, errors.New("not a regular local file")
	}
	data, err := readFileBounded(info.Path, maxClaudeSessionFileBytes)
	if err != nil {
		return parsed, err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for idx, rawLine := range lines {
		if err := ctx.Err(); err != nil {
			return claudeParsedFile{}, err
		}
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lineNo := idx + 1
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &top); err != nil || top == nil {
			parsed.MalformedLines++
			continue
		}
		typ := rawJSONString(top["type"])
		if typ == "" {
			parsed.MalformedLines++
			continue
		}
		if sid := rawJSONString(top["sessionId"]); sid != "" && !sessionIDSet {
			parsed.SessionID = sid
			sessionIDSet = true
		}
		if cwdRaw, ok := top["cwd"]; ok {
			if cwd := rawJSONString(cwdRaw); cwd != "" && parsed.SessionCwd == "" {
				parsed.SessionCwd = cwd
			}
		}
		if typ != "user" && typ != "assistant" {
			// system/summary/attachment/file-history bookkeeping and future
			// record types are not prompts; ignore forward-compatibly.
			continue
		}
		var detail claudeRecordDetail
		if err := json.Unmarshal([]byte(line), &detail); err != nil {
			parsed.MalformedRecords++
			continue
		}
		if !sessionIDSet && strings.TrimSpace(detail.SessionID) != "" {
			parsed.SessionID = strings.TrimSpace(detail.SessionID)
			sessionIDSet = true
		}
		if strings.TrimSpace(detail.Cwd) != "" && parsed.SessionCwd == "" {
			parsed.SessionCwd = strings.TrimSpace(detail.Cwd)
		}
		tsRaw := strings.TrimSpace(detail.Timestamp)
		tsTime, tsOK := parseClaudeTimestamp(tsRaw)
		originKind := ""
		if detail.Origin != nil {
			originKind = strings.TrimSpace(detail.Origin.Kind)
		}
		turnOrigin := strings.TrimSpace(detail.TurnOrigin)
		// Exclusion-flagged user/assistant records are never prompt-bearing or
		// attributed to a prompt, so malformed content on them must not fail the
		// whole session; only the flags/timing needed for turn boundaries are
		// retained. Prompt-bearing/attributable records are still validated
		// strictly below.
		excludedUser := typ == "user" && (detail.IsSidechain || detail.IsApiErrorMessage || detail.IsMeta || detail.IsCompactSummary ||
			(originKind != "" && !strings.EqualFold(originKind, "human")) ||
			(turnOrigin != "" && !strings.EqualFold(turnOrigin, "human")))
		excludedAssistant := typ == "assistant" && (detail.IsSidechain || detail.IsApiErrorMessage || detail.IsMeta)
		if excludedUser || excludedAssistant {
			parsed.Records = append(parsed.Records, claudeRecord{
				Type:              typ,
				UUID:              strings.TrimSpace(detail.UUID),
				SessionID:         strings.TrimSpace(detail.SessionID),
				Timestamp:         tsRaw,
				TimestampTime:     tsTime,
				TimestampOK:       tsOK,
				Cwd:               strings.TrimSpace(detail.Cwd),
				IsSidechain:       detail.IsSidechain,
				IsMeta:            detail.IsMeta,
				IsCompactSummary:  detail.IsCompactSummary,
				IsApiErrorMessage: detail.IsApiErrorMessage,
				OriginKind:        originKind,
				TurnOrigin:        turnOrigin,
				File:              info.Path,
				Line:              lineNo,
			})
			continue
		}
		if strings.TrimSpace(string(detail.Message)) == "" || strings.TrimSpace(string(detail.Message)) == "null" {
			parsed.MalformedRecords++
			continue
		}
		var msg claudeMessage
		if err := json.Unmarshal(detail.Message, &msg); err != nil {
			parsed.MalformedRecords++
			continue
		}
		role := strings.TrimSpace(msg.Role)
		if typ == "user" && role != "" && role != "user" {
			parsed.MalformedRecords++
			continue
		}
		if typ == "assistant" && role != "" && role != "assistant" {
			parsed.MalformedRecords++
			continue
		}
		syntheticAssistant := typ == "assistant" && strings.EqualFold(strings.TrimSpace(msg.Model), "<synthetic>")
		var usage *claudeUsageRaw
		if !syntheticAssistant && len(msg.Usage) > 0 && strings.TrimSpace(string(msg.Usage)) != "null" && strings.TrimSpace(string(msg.Usage)) != "" {
			if strings.TrimSpace(string(msg.Usage)) == "{}" {
				usage = &claudeUsageRaw{}
			} else {
				var u claudeUsageRaw
				if err := json.Unmarshal(msg.Usage, &u); err != nil {
					parsed.MalformedRecords++
					continue
				}
				usage = &u
			}
		}
		rec := claudeRecord{
			Type:              typ,
			UUID:              strings.TrimSpace(detail.UUID),
			SessionID:         strings.TrimSpace(detail.SessionID),
			Timestamp:         tsRaw,
			TimestampTime:     tsTime,
			TimestampOK:       tsOK,
			Cwd:               strings.TrimSpace(detail.Cwd),
			IsSidechain:       detail.IsSidechain,
			IsMeta:            detail.IsMeta,
			IsCompactSummary:  detail.IsCompactSummary,
			IsApiErrorMessage: detail.IsApiErrorMessage,
			OriginKind:        originKind,
			TurnOrigin:        turnOrigin,
			Role:              role,
			Content:           msg.Content,
			Model:             strings.TrimSpace(msg.Model),
			MessageID:         strings.TrimSpace(msg.ID),
			Usage:             usage,
			File:              info.Path,
			Line:              lineNo,
		}
		if !syntheticAssistant {
			if typ == "assistant" {
				if err := validateClaudeAssistantContent(rec.Content); err != nil {
					parsed.MalformedRecords++
					continue
				}
			} else {
				if _, _, _, ok := claudeUserContentText(rec.Content); !ok {
					parsed.MalformedRecords++
					continue
				}
			}
		}
		parsed.Records = append(parsed.Records, rec)
	}
	if strings.TrimSpace(parsed.SessionID) == "" {
		parsed.SessionID = strings.TrimSpace(info.SessionHint)
		parsed.SessionID = strings.TrimSpace(parsed.SessionID)
	}
	return parsed, nil
}

// claudeUserContentText extracts text from a user message.content value and
// reports whether it is a tool-result envelope or has no usable text. ok=false
// means malformed required content shape (not a string or array of blocks).
func claudeUserContentText(content json.RawMessage) (text string, isToolResult bool, hasText bool, ok bool) {
	trimmed := strings.TrimSpace(string(content))
	if trimmed == "" || trimmed == "null" {
		return "", false, false, false
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(content, &s); err != nil {
			return "", false, false, false
		}
		return s, false, strings.TrimSpace(s) != "", true
	}
	if !strings.HasPrefix(trimmed, "[") {
		return "", false, false, false
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(content, &blocks); err != nil {
		return "", false, false, false
	}
	var parts []string
	for _, rawBlock := range blocks {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawBlock, &obj); err != nil || obj == nil {
			return "", false, false, false
		}
		blockType := rawJSONString(obj["type"])
		if blockType == "" {
			return "", false, false, false
		}
		switch blockType {
		case "tool_result":
			isToolResult = true
		case "text":
			rawText, present := obj["text"]
			if !present {
				return "", false, false, false
			}
			var t string
			if err := json.Unmarshal(rawText, &t); err != nil {
				return "", false, false, false
			}
			if strings.TrimSpace(t) != "" {
				parts = append(parts, t)
			}
		default:
			// image/file/thinking/unknown blocks are not prompts; images and
			// binary attachments are never captured or decoded.
		}
	}
	if isToolResult {
		return "", true, false, true
	}
	joined := strings.Join(parts, "\n")
	return joined, false, strings.TrimSpace(joined) != "", true
}

func validateClaudeAssistantContent(content json.RawMessage) error {
	trimmed := strings.TrimSpace(string(content))
	if trimmed == "" || trimmed == "null" {
		return errors.New("missing assistant content")
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		return json.Unmarshal(content, &s)
	}
	if !strings.HasPrefix(trimmed, "[") {
		return errors.New("unexpected assistant content shape")
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(content, &blocks); err != nil {
		return err
	}
	for _, rawBlock := range blocks {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawBlock, &obj); err != nil || obj == nil {
			return errors.New("assistant content block is not an object")
		}
		blockType := rawJSONString(obj["type"])
		if blockType == "" {
			return errors.New("assistant content block missing type")
		}
		switch blockType {
		case "thinking":
			if raw, ok := obj["thinking"]; ok {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return err
				}
			}
		case "text":
			if raw, ok := obj["text"]; ok {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return err
				}
			}
		case "tool_use":
			if raw, ok := obj["name"]; ok {
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					return err
				}
			}
		default:
			// redacted_thinking (opaque), server tool blocks, unknown block
			// types: tolerated and ignored.
		}
	}
	return nil
}

// claudeStripSystemReminders removes complete injected <system-reminder> blocks
// from user prompt text before classification.
func claudeStripSystemReminders(text string) string {
	const openTag = "<system-reminder>"
	const closeTag = "</system-reminder>"
	out := text
	for {
		start := strings.Index(out, openTag)
		if start < 0 {
			break
		}
		endRel := strings.Index(out[start:], closeTag)
		if endRel < 0 {
			break
		}
		end := start + endRel + len(closeTag)
		out = out[:start] + " " + out[end:]
	}
	return strings.TrimSpace(out)
}

func isClaudeWarmupSentence(lower string) bool {
	if lower == "warmup" {
		return true
	}
	for _, prefix := range []string{"warmup:", "warmup message", "warmup prompt", "warmup instruction", "warmup request", "<warmup>"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func isClaudeShellBangCommand(text string) bool {
	if !strings.HasPrefix(text, "!") {
		return false
	}
	rest := strings.TrimSpace(text[1:])
	if rest == "" {
		return true
	}
	first := rest
	if i := strings.IndexAny(first, " \t\r\n"); i >= 0 {
		first = first[:i]
	}
	lowerFirst := strings.ToLower(first)
	if strings.ContainsAny(first, `/\`) || strings.HasPrefix(first, "~") || strings.HasPrefix(first, ".") || strings.HasPrefix(first, "$") || strings.HasPrefix(first, "%") {
		return true
	}
	if strings.Contains(first, "=") && !strings.HasPrefix(first, "=") {
		return true
	}
	switch lowerFirst {
	case "ls", "cat", "cd", "pwd", "echo", "grep", "rg", "find", "git", "npm", "yarn", "pnpm",
		"node", "python", "python3", "go", "cargo", "make", "curl", "wget", "sed", "awk",
		"head", "tail", "mkdir", "rm", "mv", "cp", "touch", "chmod", "docker", "kubectl",
		"terraform", "dotnet", "java", "javac", "sh", "bash", "powershell", "pwsh", "gh",
		"test", "env", "export", "printf", "sort", "uniq", "wc", "xargs", "tar", "zip", "unzip":
		return true
	}
	if strings.ContainsAny(rest, "|><") || strings.Contains(rest, "&&") || strings.Contains(rest, "$(") {
		return true
	}
	return false
}

// classifyClaudeUserText decides whether extracted user text is a human prompt
// or a synthetic/excluded user-side record (D11).
func classifyClaudeUserText(raw string) (prompt string, reason string, skip bool) {
	text := claudeStripSystemReminders(strings.TrimSpace(raw))
	if text == "" {
		return "", "empty prompt or injected system reminder", true
	}
	lower := strings.ToLower(text)
	if strings.HasPrefix(text, "[Request interrupted by user") {
		return "", "interrupt marker", true
	}
	if strings.HasPrefix(text, "This session is being continued") {
		return "", "compaction summary", true
	}
	if isClaudeWarmupSentence(lower) {
		return "", "warmup message", true
	}
	if strings.HasPrefix(lower, "caveat:") {
		return "", "harness caveat", true
	}
	if strings.HasPrefix(text, "Stop hook feedback") || strings.HasPrefix(text, "SubagentStop hook feedback") {
		return "", "hook feedback", true
	}
	if strings.HasPrefix(text, "Another Claude session sent a message:") {
		return "", "peer session message", true
	}
	if strings.HasPrefix(text, "<task-notification>") {
		return "", "task notification", true
	}
	for _, marker := range []string{
		"<command-name>", "<command-message>", "<command-args>",
		"<local-command-stdout>", "<local-command-stderr>", "<local-command-caveat>",
		"<bash-input>", "<bash-stdout>", "<bash-stderr>",
		"<TEXTBLOCK>", "<user-memory-input>", "<teammate-message>", "<system-reminder>",
	} {
		if strings.HasPrefix(text, marker) {
			return "", "synthetic/slash-command or shell record", true
		}
	}
	if isClaudeShellBangCommand(text) {
		return "", "shell command", true
	}
	return text, "", false
}

func claudeRecordLess(a, b claudeRecord) bool {
	// Total order: parseable timestamps rank before unparseable timestamps;
	// parseable records compare chronological time, then file/append-line;
	// unparseable records fall back to file/append-line. The rank-first key
	// keeps the comparator transitive/strict-weak across mixed validity.
	if a.TimestampOK != b.TimestampOK {
		return a.TimestampOK
	}
	if a.TimestampOK && !a.TimestampTime.Equal(b.TimestampTime) {
		return a.TimestampTime.Before(b.TimestampTime)
	}
	if a.File != b.File {
		return a.File < b.File
	}
	return a.Line < b.Line
}

func dedupeClaudeRecords(records []claudeRecord) []claudeRecord {
	sort.SliceStable(records, func(i, j int) bool { return claudeRecordLess(records[i], records[j]) })
	seen := map[string]bool{}
	out := make([]claudeRecord, 0, len(records))
	for _, r := range records {
		if r.UUID != "" {
			if seen[r.UUID] {
				continue
			}
			seen[r.UUID] = true
		}
		out = append(out, r)
	}
	return out
}

type claudePendingPrompt struct {
	uuid          string
	sequence      int
	timestamp     time.Time
	text          string
	models        []string
	changed       []string
	hints         []string
	changedSeen   map[string]bool
	hintsSeen     map[string]bool
	reasoning     strings.Builder
	reasoningSeen map[string]bool
	usage         claudeUsageRaw
	usageSet      bool
	usageSeen     map[string]bool
}

func newClaudePendingPrompt(r claudeRecord, seq int, ts time.Time, text string) *claudePendingPrompt {
	return &claudePendingPrompt{
		uuid:          r.UUID,
		sequence:      seq,
		timestamp:     ts,
		text:          text,
		changedSeen:   map[string]bool{},
		hintsSeen:     map[string]bool{},
		reasoningSeen: map[string]bool{},
		usageSeen:     map[string]bool{},
	}
}

func claudeRecordCwd(r claudeRecord, fallback string) string {
	if strings.TrimSpace(r.Cwd) != "" && !isNonLocalWindowsPath(r.Cwd) {
		return normalizeAbs(r.Cwd)
	}
	if strings.TrimSpace(fallback) != "" && !isNonLocalWindowsPath(fallback) {
		return normalizeAbs(fallback)
	}
	return ""
}

func (p *claudePendingPrompt) addEvidenceEntry(abs string, changed bool) {
	if abs == "" || isNonLocalWindowsPath(abs) {
		return
	}
	if !p.hintsSeen[pathKey(abs)] {
		p.hintsSeen[pathKey(abs)] = true
		p.hints = append(p.hints, abs)
	}
	if changed && !p.changedSeen[pathKey(abs)] {
		p.changedSeen[pathKey(abs)] = true
		p.changed = append(p.changed, abs)
	}
}

func (p *claudePendingPrompt) addEvidence(paths []string, changed bool) {
	for _, abs := range paths {
		p.addEvidenceEntry(abs, changed)
	}
}

func collectClaudeToolPaths(input map[string]any) []string {
	var out []string
	pathKeys := map[string]bool{
		"file_path": true, "filepath": true, "path": true,
		"filename": true, "notebook_path": true, "old_path": true, "new_path": true,
		"target_file": true,
	}
	var walk func(v any, depth int)
	walk = func(v any, depth int) {
		if v == nil || depth > 5 {
			return
		}
		switch x := v.(type) {
		case string:
			if strings.TrimSpace(x) != "" {
				out = append(out, x)
			}
		case []any:
			for _, item := range x {
				walk(item, depth+1)
			}
		case map[string]any:
			for k, val := range x {
				lk := strings.ToLower(k)
				if pathKeys[lk] || lk == "files" || lk == "targets" {
					if lk == "files" || lk == "targets" {
						walk(val, depth+1)
					} else {
						collectClaudePathValue(val, &out, depth+1)
					}
					continue
				}
				// Do not recurse into arbitrary content/prompt fields.
			}
		}
	}
	walk(input, 0)
	return out
}

func collectClaudePathValue(v any, out *[]string, depth int) {
	if v == nil || depth > 5 {
		return
	}
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			*out = append(*out, x)
		}
	case []any:
		for _, item := range x {
			collectClaudePathValue(item, out, depth+1)
		}
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(k)
			if lk == "fspath" || lk == "path" || lk == "fs_path" {
				collectClaudePathValue(val, out, depth+1)
			}
		}
	}
}

func isClaudeShellTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "powershell":
		return true
	}
	return false
}

func isClaudeWriteTool(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	switch name {
	case "notebookedit", "multiedit", "write", "edit", "str_replace_editor", "write_file",
		"edit_file", "create_file", "append_to_file", "apply_patch", "applypatch":
		return true
	}
	return isWriteToolName(name)
}

type claudeToolEvidence struct {
	Path    string
	Changed bool
}

type claudeAssistantExtraction struct {
	Thinking  []string
	Evidence  []claudeToolEvidence
	Malformed bool
}

// extractClaudeAssistantContent parses one attributable assistant record's
// content blocks into decoded thinking text and tool path evidence. Exclusion-
// flagged/synthetic records yield nothing. Paths resolve relative to the
// record cwd (or the session cwd fallback).
func extractClaudeAssistantContent(rec claudeRecord, fallbackCwd string) claudeAssistantExtraction {
	var out claudeAssistantExtraction
	if rec.IsSidechain || rec.IsMeta || rec.IsApiErrorMessage {
		return out
	}
	if strings.EqualFold(rec.Model, "<synthetic>") {
		return out
	}
	trimmed := strings.TrimSpace(string(rec.Content))
	if trimmed == "" || trimmed == "null" || strings.HasPrefix(trimmed, "\"") {
		return out
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(rec.Content, &blocks); err != nil {
		out.Malformed = true
		return out
	}
	cwd := claudeRecordCwd(rec, fallbackCwd)
	for _, rawBlock := range blocks {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawBlock, &obj); err != nil || obj == nil {
			out.Malformed = true
			return out
		}
		blockType := rawJSONString(obj["type"])
		switch blockType {
		case "thinking":
			rawThinking, ok := obj["thinking"]
			if !ok {
				continue
			}
			var thinking string
			if err := json.Unmarshal(rawThinking, &thinking); err != nil {
				out.Malformed = true
				return out
			}
			thinking = strings.TrimSpace(thinking)
			if thinking != "" {
				out.Thinking = append(out.Thinking, thinking)
			}
		case "tool_use":
			name := rawJSONString(obj["name"])
			if name == "" {
				continue
			}
			var inputPaths []string
			if rawInput, ok := obj["input"]; ok {
				var input map[string]any
				if err := json.Unmarshal(rawInput, &input); err == nil && input != nil {
					for _, p := range collectClaudeToolPaths(input) {
						if abs := resolveToolPath(cwd, p); abs != "" {
							inputPaths = append(inputPaths, abs)
						}
					}
					if isClaudeShellTool(name) {
						if cmd, ok := input["command"].(string); ok && strings.TrimSpace(cmd) != "" {
							for _, hint := range extractShellPathHints(cmd, cwd) {
								if hint != "" {
									inputPaths = append(inputPaths, hint)
								}
							}
						}
					}
				}
			}
			changed := isClaudeWriteTool(name)
			for _, p := range dedupeStrings(inputPaths) {
				out.Evidence = append(out.Evidence, claudeToolEvidence{Path: p, Changed: changed})
			}
		default:
			// text/server_tool/redacted_thinking/unknown blocks: ignored.
		}
	}
	return out
}

func processClaudeAssistantRecord(rec claudeRecord, pending *claudePendingPrompt, extraction claudeAssistantExtraction) {
	if pending == nil {
		return
	}
	if rec.IsSidechain || rec.IsMeta || rec.IsApiErrorMessage {
		return
	}
	if strings.EqualFold(rec.Model, "<synthetic>") {
		return
	}
	// Keep model order deduped; modelList also dedupes.
	if rec.Model != "" {
		seen := false
		for _, m := range pending.models {
			if m == rec.Model {
				seen = true
				break
			}
		}
		if !seen {
			pending.models = append(pending.models, rec.Model)
		}
	}
	if rec.Usage != nil {
		// Claude Code can write several assistant records for the same API
		// message (one per content block) with the same usage; dedupe by
		// message.id so token counts are never double counted. When no id is
		// present, count at most one usage object per prompt.
		key := rec.MessageID
		if key == "" {
			key = "\x00no-message-id"
		}
		if !pending.usageSeen[key] {
			pending.usageSeen[key] = true
			pending.usageSet = true
			if rec.Usage.InputTokens != nil {
				mergeClaudeInt(&pending.usage.InputTokens, *rec.Usage.InputTokens)
			}
			if rec.Usage.OutputTokens != nil {
				mergeClaudeInt(&pending.usage.OutputTokens, *rec.Usage.OutputTokens)
			}
			if rec.Usage.CacheCreationInputTokens != nil {
				mergeClaudeInt(&pending.usage.CacheCreationInputTokens, *rec.Usage.CacheCreationInputTokens)
			}
			if rec.Usage.CacheReadInputTokens != nil {
				mergeClaudeInt(&pending.usage.CacheReadInputTokens, *rec.Usage.CacheReadInputTokens)
			}
		}
	}
	for _, thinking := range extraction.Thinking {
		if !pending.reasoningSeen[thinking] {
			pending.reasoningSeen[thinking] = true
			if pending.reasoning.Len() > 0 {
				pending.reasoning.WriteString("\n\n")
			}
			pending.reasoning.WriteString(thinking)
		}
	}
	for _, ev := range extraction.Evidence {
		pending.addEvidenceEntry(ev.Path, ev.Changed)
	}
}

func mergeClaudeInt(dst **int64, add int64) {
	if *dst == nil {
		v := add
		*dst = &v
		return
	}
	**dst += add
}

func (p *claudePendingPrompt) logschemaUsage() *logschema.Usage {
	if !p.usageSet {
		return nil
	}
	u := &logschema.Usage{}
	set := func(dst **int, src *int64) {
		if src == nil {
			return
		}
		v := int(*src)
		*dst = &v
	}
	set(&u.InputTokens, p.usage.InputTokens)
	set(&u.OutputTokens, p.usage.OutputTokens)
	set(&u.CacheReadTokens, p.usage.CacheReadInputTokens)
	set(&u.CacheWriteTokens, p.usage.CacheCreationInputTokens)
	if u.InputTokens == nil && u.OutputTokens == nil && u.CacheReadTokens == nil && u.CacheWriteTokens == nil {
		return nil
	}
	return u
}

// --- capture -----------------------------------------------------------------

type claudeCapturedGroup struct {
	sessionID string
	files     []claudecodeFileInfo
	parsed    []claudeParsedFile
	order     []int // parsed file indices in sorted file order
	parsedAny bool
}

type claudeFileSelection struct {
	info      claudecodeFileInfo
	cached    bool
	sessionID string
	relevant  bool
	fromState bool
}

func claudeIdentityMatches(info claudecodeFileInfo, id claudecodeFileIdentity) bool {
	return id.Size == info.Size && id.ModTimeUnixNano == info.ModTimeUnixNano && pathKey(id.Path) == pathKey(info.Path)
}

func claudeCursorStampMatches(info claudecodeFileInfo, stamp claudecodeFileStamp) bool {
	return stamp.Size == info.Size && stamp.ModTimeUnixNano == info.ModTimeUnixNano && pathKey(stamp.Path) == pathKey(info.Path)
}

func captureClaudeCode(ctx context.Context, pOpts ProviderOptions) (ProviderResult, error) {
	var res ProviderResult
	res.Info.Source = SourceClaudeCode
	if err := ctx.Err(); err != nil {
		return res, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	if repoRoot == "" || isNonLocalWindowsPath(repoRoot) {
		return res, nil
	}
	discovery := discoverClaudeCodeLocations(ctx, pOpts)
	res.Warnings = append(res.Warnings, discovery.warnings...)
	res.Info.Locations = append(res.Info.Locations, discovery.projectsRoots...)
	res.Info.Present = len(discovery.projectsRoots) > 0
	if len(discovery.projectsRoots) == 0 {
		return res, nil
	}
	files, listWarnings, capped, err := listClaudeSessionFiles(ctx, discovery.projectsRoots)
	if err != nil {
		return res, err
	}
	res.Warnings = append(res.Warnings, listWarnings...)
	if len(files) == 0 {
		return res, nil
	}

	// Decode persisted provider state (file identity cache) and per-conversation cursors.
	prevIdentities := map[string]claudecodeFileIdentity{}
	if len(pOpts.ProviderState) > 0 {
		var prev claudecodeState
		if json.Unmarshal(pOpts.ProviderState, &prev) == nil {
			for _, id := range prev.Files {
				if strings.TrimSpace(id.Path) != "" && !isNonLocalWindowsPath(id.Path) {
					prevIdentities[pathKey(id.Path)] = id
				}
			}
		}
	}
	prevCursors := map[string]claudecodeCursor{}
	for convID, st := range pOpts.Conversations {
		if st.Source != "" && st.Source != SourceClaudeCode {
			continue
		}
		if convID == "" || len(st.Cursor) == 0 {
			continue
		}
		var c claudecodeCursor
		if json.Unmarshal(st.Cursor, &c) == nil && c.Store == "claudecode" {
			prevCursors[convID] = c
		}
	}

	// Select cached vs files needing parse (provider file-identity cache first,
	// then fall back to per-conversation cursor file stamps).
	selections := make([]claudeFileSelection, 0, len(files))
	for _, f := range files {
		sel := claudeFileSelection{info: f, sessionID: strings.TrimSpace(f.SessionHint)}
		if id, ok := prevIdentities[pathKey(f.Path)]; ok && claudeIdentityMatches(f, id) {
			sel.cached = true
			sel.fromState = true
			sel.relevant = id.Relevant
			if strings.TrimSpace(id.SessionID) != "" {
				sel.sessionID = strings.TrimSpace(id.SessionID)
			}
		} else if !sel.cached {
			for convID, c := range prevCursors {
				matched := false
				for _, st := range c.Files {
					if claudeCursorStampMatches(f, st) {
						matched = true
						break
					}
				}
				if matched {
					sel.cached = true
					sel.sessionID = convID
					sel.relevant = true
					break
				}
			}
		}
		selections = append(selections, sel)
	}

	// Group files by session. Cached files belong to their known session; files
	// needing parse group by filename stem and may learn a record sessionId.
	groups := map[string]*claudeCapturedGroup{}
	groupOrder := []string{}
	getGroup := func(id string) *claudeCapturedGroup {
		if g, ok := groups[id]; ok {
			return g
		}
		g := &claudeCapturedGroup{sessionID: id}
		groups[id] = g
		groupOrder = append(groupOrder, id)
		return g
	}
	for _, sel := range selections {
		g := getGroup(sel.sessionID)
		g.files = append(g.files, sel.info)
	}
	sort.Strings(groupOrder)

	stateComplete := !capped
	newIdentities := map[string]claudecodeFileIdentity{}
	cachedCount := 0
	parsedGroupCount := 0
	for _, gid := range groupOrder {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		g := groups[gid]
		// Determine whether every file in this group is cached.
		groupSelections := make([]claudeFileSelection, 0, len(g.files))
		allCached := true
		groupRelevant := false
		groupPrevSession := gid
		for _, fi := range g.files {
			for _, sel := range selections {
				if pathKey(sel.info.Path) == pathKey(fi.Path) {
					groupSelections = append(groupSelections, sel)
					if !sel.cached {
						allCached = false
					} else if sel.relevant {
						groupRelevant = true
					}
					if sel.fromState && sel.cached && strings.TrimSpace(sel.sessionID) != "" {
						groupPrevSession = sel.sessionID
					}
					break
				}
			}
		}
		if allCached && len(groupSelections) > 0 {
			cachedCount++
			if groupRelevant {
				res.Info.VisibleCount++
			}
			for _, fi := range g.files {
				key := pathKey(fi.Path)
				if id, ok := prevIdentities[key]; ok && claudeIdentityMatches(fi, id) {
					newIdentities[key] = id
				} else {
					newIdentities[key] = claudecodeFileIdentity{
						Path: fi.Path, Size: fi.Size, ModTimeUnixNano: fi.ModTimeUnixNano,
						SessionID: groupPrevSession, Relevant: groupRelevant,
					}
				}
			}
			continue
		}
		// Parse every file in this session group so ordering/dedupe over a
		// resumed multi-file session stays deterministic.
		parsedGroupCount++
		g.parsedAny = true
		groupFailed := false
		for _, fi := range g.files {
			if fi.Size > maxClaudeSessionFileBytes {
				res.Warnings = append(res.Warnings, "claudecode: skipped oversized session file "+claudeSafeSessionLabel(fi.SessionHint)+" (exceeds bounded read size; missing log for that session)")
				groupFailed = true
				continue
			}
			parsed, perr := parseClaudeTranscriptFile(ctx, fi)
			if perr != nil {
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				if errors.Is(perr, errFileTooLarge) {
					res.Warnings = append(res.Warnings, "claudecode: skipped oversized session file "+claudeSafeSessionLabel(fi.SessionHint)+" (exceeds bounded read size; missing log for that session)")
				} else if errors.Is(perr, os.ErrNotExist) {
					// Removed since discovery; ignore quietly.
					continue
				} else {
					res.Warnings = append(res.Warnings, "claudecode: skipped unreadable Claude Code session file "+claudeSafeSessionLabel(fi.SessionHint)+" (missing log for that session)")
				}
				groupFailed = true
				continue
			}
			if parsed.MalformedLines > 0 || parsed.MalformedRecords > 0 {
				res.Warnings = append(res.Warnings, fmt.Sprintf("claudecode: session %s has %d malformed transcript record(s) (unexpected Claude Code transcript structure); Claude Code prompts for that session were not captured", claudeSafeSessionLabel(parsed.SessionID), parsed.MalformedLines+parsed.MalformedRecords))
				groupFailed = true
				continue
			}
			g.parsed = append(g.parsed, parsed)
		}
		if groupFailed {
			stateComplete = false
			continue
		}
		sessionID := strings.TrimSpace(claudeGroupSessionID(g, gid))
		if sessionID == "" {
			sessionID = gid
		}
		// A multi-file session can merge; keep all parsed records.
		var records []claudeRecord
		for _, pf := range g.parsed {
			records = append(records, pf.Records...)
		}
		records = dedupeClaudeRecords(records)
		sessionCwd := ""
		projectDirName := ""
		if len(g.files) > 0 {
			projectDirName = g.files[0].ProjectDirName
		}
		for _, pf := range g.parsed {
			if sessionCwd == "" && strings.TrimSpace(pf.SessionCwd) != "" {
				sessionCwd = strings.TrimSpace(pf.SessionCwd)
			}
		}
		if sessionCwd == "" && projectDirName != "" && projectDirName == encodeClaudeProjectDirName(repoRoot) {
			sessionCwd = repoRoot
		}
		cwd := ""
		if sessionCwd != "" && !isNonLocalWindowsPath(sessionCwd) {
			cwd = normalizeAbs(sessionCwd)
		}
		prevCursor, hasPrevCursor := prevCursors[sessionID]
		if hasPrevCursor && sessionID != gid {
			if alt, ok := prevCursors[gid]; ok {
				prevCursor = alt
				hasPrevCursor = true
			}
		}

		// Handle file truncation / rotation / reset safely: reprocess the whole
		// conversation at-least-once (transport deduplicates) with a loud
		// value-free warning instead of silently missing or duplicating prompts.
		captured := map[string]bool{}
		resetWarned := false
		if hasPrevCursor {
			currentByKey := map[string]claudecodeFileStamp{}
			for _, fi := range g.files {
				currentByKey[pathKey(fi.Path)] = claudecodeFileStamp{Path: fi.Path, Size: fi.Size, ModTimeUnixNano: fi.ModTimeUnixNano}
			}
			shrankOrRotated := false
			for _, pf := range prevCursor.Files {
				cur, ok := currentByKey[pathKey(pf.Path)]
				if !ok {
					shrankOrRotated = true
					break
				}
				if cur.Size < pf.Size {
					shrankOrRotated = true
					break
				}
			}
			if shrankOrRotated {
				res.Warnings = append(res.Warnings, fmt.Sprintf("claudecode: session %s transcript shrank, rotated or was replaced (file truncated or reset); reprocessing conversation safely (at-least-once; transport deduplicates)", claudeSafeSessionLabel(sessionID)))
				resetWarned = true
			} else {
				for _, id := range prevCursor.CapturedEntryIDs {
					if id != "" {
						captured[id] = true
					}
				}
			}
		}
		_ = resetWarned

		// Process records in source order into human prompts with response
		// attribution (model, reasoning, file evidence, usage).
		session := CapturedSession{
			Source:         SourceClaudeCode,
			ConversationID: sessionID,
		}
		if cwd != "" {
			session.WorkspaceRoots = []string{cwd}
		}
		excludedReasons := map[string]bool{}
		exclude := func(reason string) {
			session.ExcludedPrompts++
			if !excludedReasons[reason] {
				excludedReasons[reason] = true
				session.ExcludedReasons = append(session.ExcludedReasons, reason)
			}
		}
		malformedTimes := 0
		processingMalformed := 0
		// Session-wide path evidence comes from all parsed attributable
		// assistant tool paths, including records for already-captured
		// prompts or unattached assistant records, so incremental scans and
		// full/backfill scans compute the same direct/multi-root targeting.
		sessionEvidenceInside := false
		sessionEvidenceOutside := false
		addSessionEvidence := func(path string) {
			if path == "" || isNonLocalWindowsPath(path) {
				return
			}
			if isWithin(repoRoot, path) {
				sessionEvidenceInside = true
			} else {
				sessionEvidenceOutside = true
			}
		}
		assistantExtractions := make([]claudeAssistantExtraction, len(records))
		for i := range records {
			if records[i].Type != "assistant" {
				continue
			}
			extraction := extractClaudeAssistantContent(records[i], cwd)
			assistantExtractions[i] = extraction
			if extraction.Malformed {
				processingMalformed++
			}
			for _, ev := range extraction.Evidence {
				addSessionEvidence(ev.Path)
			}
		}
		seq := 0
		var pending *claudePendingPrompt
		finalize := func(p *claudePendingPrompt) {
			if p == nil {
				return
			}
			if !isPromptTextUsable(p.text) {
				exclude("empty or binary prompt")
				return
			}
			entryID := p.uuid
			if entryID == "" {
				entryID = fmt.Sprintf("%s#%d", sessionID, p.sequence)
			}
			if captured[entryID] {
				return
			}
			captured[entryID] = true
			rec := PromptRecord{
				Source:         SourceClaudeCode,
				ConversationID: sessionID,
				EntryID:        entryID,
				Sequence:       p.sequence,
				Timestamp:      p.timestamp.UTC(),
				Prompt:         p.text,
				Model:          firstNonEmpty(p.models, ""),
				PromptOrigin:   PromptOriginHuman,
			}
			if len(p.models) > 0 {
				rec.MessageModels = append([]string(nil), p.models...)
			}
			if p.reasoning.Len() > 0 {
				rec.Reasoning = strings.TrimSpace(p.reasoning.String())
			}
			if len(p.changed) > 0 {
				rec.FilesChanged = append([]string(nil), p.changed...)
			}
			if len(p.hints) > 0 {
				rec.PathHints = append([]string(nil), p.hints...)
			}
			if u := p.logschemaUsage(); u != nil {
				rec.Usage = u
			}
			session.Prompts = append(session.Prompts, rec)
		}

		for i, rec := range records {
			if rec.Type == "assistant" {
				if pending != nil {
					processClaudeAssistantRecord(rec, pending, assistantExtractions[i])
				}
				continue
			}
			// type == "user"
			if rec.IsSidechain {
				exclude("sidechain/subagent user record (orchestrator)")
				continue
			}
			if rec.IsApiErrorMessage {
				exclude("API error message record")
				continue
			}
			if rec.IsMeta {
				exclude("meta/injected user record")
				continue
			}
			if rec.IsCompactSummary {
				exclude("compaction summary record")
				finalize(pending)
				pending = nil
				continue
			}
			if rec.OriginKind != "" && !strings.EqualFold(rec.OriginKind, "human") {
				exclude("non-human user record origin")
				finalize(pending)
				pending = nil
				continue
			}
			if rec.TurnOrigin != "" && !strings.EqualFold(rec.TurnOrigin, "human") {
				exclude("non-human user record origin")
				finalize(pending)
				pending = nil
				continue
			}
			text, isToolResult, hasText, contentShapeOK := claudeUserContentText(rec.Content)
			if !contentShapeOK {
				// Already validated in parse; defensive fail-loud count.
				processingMalformed++
				continue
			}
			if isToolResult {
				exclude("tool result record")
				continue
			}
			if !hasText {
				exclude("empty or attachment-only user record")
				continue
			}
			promptText, reason, skip := classifyClaudeUserText(text)
			if skip {
				exclude(reason)
				if reason != "task notification" && reason != "peer session message" {
					// Shell/slash/warmup/interrupt/compaction non-prompt user
					// records close the previous turn so later assistant records
					// do not attach to it; environment notifications/meta keep
					// the current turn open.
					finalize(pending)
					pending = nil
				}
				continue
			}
			if !rec.TimestampOK {
				malformedTimes++
				finalize(pending)
				pending = nil
				continue
			}
			finalize(pending)
			seq++
			// Assign sequence from human-prompt ordinal (including prompts
			// already captured so incremental scans keep stable positions).
			pending = newClaudePendingPrompt(rec, seq, rec.TimestampTime.UTC(), promptText)
		}
		finalize(pending)
		if malformedTimes > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("claudecode: session %s had %d prompt record(s) with a malformed timestamp that were skipped (no prompt captured for those records)", claudeSafeSessionLabel(sessionID), malformedTimes))
		}
		if processingMalformed > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("claudecode: session %s has %d malformed transcript record(s) (unexpected Claude Code transcript structure); Claude Code prompts for that session were not captured", claudeSafeSessionLabel(sessionID), processingMalformed))
			stateComplete = false
			continue
		}

		// Determine repository relevance and directness the same way as the
		// Copilot CLI store: cwd inside repo = candidate direct; cwd ancestor
		// or unrelated with in-repo file evidence = multi-root/evidence-required.
		cwdInside := cwd != "" && isWithin(repoRoot, cwd)
		evidenceInside := sessionEvidenceInside
		evidenceOutside := sessionEvidenceOutside
		relevant := cwdInside || evidenceInside
		for _, fi := range g.files {
			key := pathKey(fi.Path)
			newIdentities[key] = claudecodeFileIdentity{
				Path: fi.Path, Size: fi.Size, ModTimeUnixNano: fi.ModTimeUnixNano,
				SessionID: sessionID, Relevant: relevant,
			}
		}
		if !relevant {
			continue
		}
		session.Direct = cwdInside && !evidenceOutside
		res.Info.VisibleCount++
		res.Info.ScannedCount++
		// Emit the conversation when there are prompts to consider or a cursor
		// reset/update is needed; empty changed files still get file cursors
		// only when cursor state carries captured ids.
		if len(session.Prompts) > 0 || len(captured) > 0 {
			var ids []string
			for id := range captured {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			cursor := claudecodeCursor{Store: "claudecode", CapturedEntryIDs: ids}
			for _, fi := range g.files {
				cursor.Files = append(cursor.Files, claudecodeFileStamp{Path: fi.Path, Size: fi.Size, ModTimeUnixNano: fi.ModTimeUnixNano})
			}
			sort.Slice(cursor.Files, func(i, j int) bool { return cursor.Files[i].Path < cursor.Files[j].Path })
			if cj, merr := json.Marshal(cursor); merr == nil {
				session.Cursor = cj
			}
			res.Sessions = append(res.Sessions, session)
		}
	}
	if parsedGroupCount == 0 && cachedCount > 0 {
		res.Info.CachedSkip = true
	}
	if stateComplete {
		if len(newIdentities) > 0 {
			list := make([]claudecodeFileIdentity, 0, len(newIdentities))
			for _, id := range newIdentities {
				list = append(list, id)
			}
			sort.Slice(list, func(i, j int) bool { return list[i].Path < list[j].Path })
			if stateJSON, merr := json.Marshal(claudecodeState{Files: list}); merr == nil {
				res.State = stateJSON
			}
		}
	}
	return res, nil
}

func claudeGroupSessionID(g *claudeCapturedGroup, fallback string) string {
	for _, pf := range g.parsed {
		if strings.TrimSpace(pf.SessionID) != "" {
			return pf.SessionID
		}
	}
	return fallback
}

// --- doctor inspection -------------------------------------------------------

func scanClaudeHeaderMetadata(file claudecodeFileInfo) (sessionID, cwd string) {
	sessionID = strings.TrimSpace(file.SessionHint)
	if strings.TrimSpace(file.Path) == "" || isNonLocalWindowsPath(file.Path) {
		return sessionID, ""
	}
	if linfo, err := os.Lstat(file.Path); err != nil || linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return sessionID, ""
	}
	f, err := os.Open(file.Path)
	if err != nil {
		return sessionID, ""
	}
	defer f.Close()
	buf := make([]byte, maxClaudeHeaderBytes)
	n := 0
	for n < len(buf) {
		read, rerr := f.Read(buf[n:])
		n += read
		if rerr != nil || read == 0 {
			break
		}
	}
	if n <= 0 {
		return sessionID, ""
	}
	data := buf[:n]
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var meta struct {
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
		}
		if json.Unmarshal([]byte(line), &meta) != nil {
			continue
		}
		if sessionID == strings.TrimSpace(file.SessionHint) && strings.TrimSpace(meta.SessionID) != "" {
			sessionID = strings.TrimSpace(meta.SessionID)
		}
		if cwd == "" && strings.TrimSpace(meta.Cwd) != "" {
			cwd = strings.TrimSpace(meta.Cwd)
		}
		if cwd != "" && sessionID != "" {
			break
		}
	}
	return sessionID, cwd
}

// inspectClaudeCode is the read-only doctor inspection for the Claude Code
// provider. It reads only file metadata and the leading sessionId/cwd fields
// (never message content), and returns value-free details/warnings/fixes and
// watermark-ahead reasons.
func inspectClaudeCode(ctx context.Context, pOpts ProviderOptions) (ProviderInspection, error) {
	out := ProviderInspection{Source: SourceClaudeCode, Name: "Claude Code"}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	discovery := discoverClaudeCodeLocations(ctx, pOpts)
	out.Warnings = append(out.Warnings, discovery.warnings...)
	out.Fixes = append(out.Fixes, discovery.fixes...)
	if len(discovery.projectsRoots) == 0 {
		if discovery.overrideConfigured {
			out.Details = append(out.Details, "Claude Code projects: no readable projects directory at the configured location")
		} else {
			out.Details = append(out.Details, "Claude Code projects: no location found (Claude Code not installed or not used on this machine)")
		}
		return out, nil
	}
	out.Present = true
	out.Locations = append(out.Locations, discovery.projectsRoots...)
	now := pOpts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	files, listWarnings, _, err := listClaudeSessionFiles(ctx, discovery.projectsRoots)
	if err != nil {
		return out, err
	}
	out.Warnings = append(out.Warnings, listWarnings...)
	visible := 0
	recent := 0
	encodedRepoDir := encodeClaudeProjectDirName(repoRoot)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		metadataOnly := f.Size > maxClaudeSessionFileBytes
		if metadataOnly {
			continue
		}
		_, cwdRaw := scanClaudeHeaderMetadata(f)
		cwd := ""
		if strings.TrimSpace(cwdRaw) != "" && !isNonLocalWindowsPath(cwdRaw) {
			cwd = normalizeAbs(cwdRaw)
		}
		visibleFile := false
		switch {
		case cwd != "" && repoRoot != "":
			visibleFile = isWithin(cwd, repoRoot) || isWithin(repoRoot, cwd)
			// isWithin(cwd, repoRoot) matches repo inside cwd (cwd ancestor or
			// equal); isWithin(repoRoot, cwd) matches cwd inside repo.
		case cwd == "" && repoRoot != "" && f.ProjectDirName == encodedRepoDir:
			visibleFile = true
		}
		if !visibleFile {
			continue
		}
		visible++
		if now.Sub(time.Unix(0, f.ModTimeUnixNano).UTC()) <= recentSessionWindow {
			recent++
		}
	}
	out.VisibleCount = visible
	out.RecentCount = recent
	out.Details = append(out.Details, fmt.Sprintf("Claude Code projects: %s (present; %d session file(s) visible for this repository; %d updated in the last 24h; override(s) configured: %s)", strings.Join(discovery.projectsRoots, ", "), visible, recent, providerBoolLabel(discovery.overrideConfigured)))

	// Watermark file cursor ahead checks for Claude Code conversations.
	for convID, st := range pOpts.Conversations {
		if st.Source != "" && st.Source != SourceClaudeCode {
			continue
		}
		if len(st.Cursor) == 0 {
			continue
		}
		var c claudecodeCursor
		if json.Unmarshal(st.Cursor, &c) != nil || c.Store != "claudecode" {
			continue
		}
		_ = convID
		for _, f := range c.Files {
			if strings.TrimSpace(f.Path) == "" || isNonLocalWindowsPath(f.Path) {
				continue
			}
			info, serr := os.Stat(f.Path)
			if serr != nil || !info.Mode().IsRegular() {
				out.AheadReasons = append(out.AheadReasons, "capture watermark references a Claude Code session file that no longer exists (or is unreadable)")
				continue
			}
			if f.Size > 0 && info.Size() < f.Size {
				out.AheadReasons = append(out.AheadReasons, "capture watermark is ahead of a Claude Code session file whose size shrank")
			}
		}
	}
	return out, nil
}
