package capture

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// captureCopilot adapts the SpecStory VS Code Copilot (copilotide) provider's
// on-disk session reading and normalization (Apache-2.0, pinned tag v2.17.0,
// commit 7f45c94839e725957adc67bb4bd6f02fa9ebac0c; see specstory/NOTICE.md).
// It reads workspaceStorage/<id>/chatSessions files through the borrowed JSONL
// envelope parser, resolves autoModeResolution/narration thinking/path
// evidence from the live format, and maps prompts to the normalized in-memory
// contract. No markdown/debug/raw files are written and no analytics/cloud/exec
// code is present.

type copilotProvider struct{}

func (copilotProvider) Name() string { return SourceCopilot }

func (copilotProvider) Capture(ctx context.Context, opts ProviderOptions) (ProviderResult, error) {
	legacy, legacyErr := captureCopilot(ctx, opts)
	if legacyErr != nil {
		return legacy, legacyErr
	}
	store, storeErr := captureCopilotStore(ctx, opts)
	if storeErr != nil {
		return ProviderResult{}, storeErr
	}
	return mergeCopilotResults(legacy, store), nil
}

func (copilotProvider) Inspect(ctx context.Context, opts ProviderOptions) (ProviderInspection, error) {
	legacy, legacyErr := inspectCopilot(ctx, opts)
	if legacyErr != nil {
		return legacy, legacyErr
	}
	store, storeErr := inspectCopilotStore(ctx, opts)
	if storeErr != nil {
		return ProviderInspection{}, storeErr
	}
	return mergeCopilotInspection(legacy, store), nil
}

type copilotFileStamp struct {
	size        int64
	modUnixNano int64
}

func captureCopilot(ctx context.Context, pOpts ProviderOptions) (ProviderResult, error) {
	var res ProviderResult
	res.Info.Source = SourceCopilot
	if err := ctx.Err(); err != nil {
		return res, err
	}
	repoRoot := normalizeAbs(pOpts.RepoRoot)
	if repoRoot == "" || isNonLocalWindowsPath(repoRoot) {
		return res, nil
	}
	discovery := discoverCopilotLocations(ctx, pOpts)
	res.Info.Locations = discovery.roots
	res.Info.Present = len(discovery.roots) > 0
	res.Warnings = append(res.Warnings, discovery.warnings...)
	searchRoots := discovery.searchRoots()
	if len(searchRoots) == 0 {
		if !discovery.overrideConfigured && !discovery.defaultRootRejected && appLooksRemoteContainer() {
			res.Warnings = append(res.Warnings, "copilotide: VS Code workspaceStorage is not visible in this Remote-SSH/dev-container environment; mount the host VS Code user-data directory (the parent of User) and set "+CopilotUserDataDirConfigKey+" to capture Copilot sessions (missing log for this source)")
		}
		return res, nil
	}
	matches, wsWarnings, err := findCopilotWorkspaces(ctx, searchRoots, repoRoot)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, err
	}
	res.Warnings = append(res.Warnings, wsWarnings...)
	if len(matches) == 0 {
		if discovery.overrideConfigured && len(discovery.missingOverrides) == 0 {
			res.Warnings = append(res.Warnings, "copilotide: configured VS Code user-data override did not match a workspace for this repository; check "+CopilotUserDataDirConfigKey+" (missing log for this source)")
		} else if !discovery.overrideConfigured && appLooksRemoteContainer() {
			res.Warnings = append(res.Warnings, "copilotide: VS Code workspaceStorage has no workspace matching this repository in this Remote-SSH/dev-container environment; mount the host VS Code user-data directory and set "+CopilotUserDataDirConfigKey+" (missing log for this source)")
		}
		return res, nil
	}

	// Build an unchanged-file index from persisted opaque cursors once.
	unchanged := map[string]copilotFileStamp{}
	for _, st := range pOpts.Conversations {
		if st.Source != "" && st.Source != SourceCopilot {
			continue
		}
		if len(st.Cursor) == 0 {
			continue
		}
		var c copilotCursor
		if json.Unmarshal(st.Cursor, &c) != nil || c.FilePath == "" || isNonLocalWindowsPath(c.FilePath) {
			continue
		}
		unchanged[pathKey(c.FilePath)] = copilotFileStamp{size: c.FileSize, modUnixNano: c.FileModTimeUnixNano}
	}

	for _, match := range matches {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		files, listErr := listCopilotSessionFiles(match.Dir)
		if listErr != nil {
			res.Info.Notes = append(res.Info.Notes, "workspace chatSessions unavailable")
			continue
		}
		res.Info.VisibleCount += len(files)
		workspaceBase := ""
		if len(match.WorkspaceRoots) > 0 && (match.Direct || len(match.WorkspaceRoots) == 1) {
			workspaceBase = match.WorkspaceRoots[0]
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if stamp, ok := unchanged[pathKey(file.Path)]; ok &&
				stamp.size == file.Size && stamp.modUnixNano == file.ModTimeNano {
				continue // unchanged session file: not parsed/rescanned
			}
			if file.Size > maxSessionFileBytes {
				res.Warnings = append(res.Warnings, "copilotide: skipped oversized session file "+filepath.Base(file.Path)+" (exceeds bounded read size; missing log for that session)")
				continue
			}
			res.Info.ScannedCount++
			composer, perr := LoadCopilotSessionFile(file.Path)
			if perr != nil {
				res.Warnings = append(res.Warnings, "copilotide: skipped unreadable or malformed session file "+filepath.Base(file.Path)+" (missing log for that session)")
				continue
			}
			if composer == nil {
				continue
			}
			sessionID := strings.TrimSpace(composer.SessionID)
			if sessionID == "" {
				sessionID = copilotFileStem(file.Path)
			}
			if sessionID == "" {
				continue
			}
			var prevCursor *copilotCursor
			if pOpts.Conversations != nil {
				if st, ok := pOpts.Conversations[sessionID]; ok {
					if len(st.Cursor) > 0 {
						var c copilotCursor
						if json.Unmarshal(st.Cursor, &c) == nil {
							prevCursor = &c
						}
					}
				}
			}
			resetCursor := false
			if prevCursor != nil && prevCursor.LastSequence > len(composer.Requests) && prevCursor.LastSequence > 0 {
				resetCursor = true
				res.Warnings = append(res.Warnings, "copilotide: session file has fewer requests than the watermark cursor (file truncated or replaced); reprocessing conversation safely (at-least-once; transport deduplicates)")
				prevCursor = nil
			}
			lastSeq := 0
			lastRequestID := ""
			if prevCursor != nil && !resetCursor {
				lastSeq = prevCursor.LastSequence
				lastRequestID = prevCursor.LastRequestID
			}
			session := CapturedSession{
				Source:         SourceCopilot,
				ConversationID: sessionID,
				WorkspaceRoots: append([]string(nil), match.WorkspaceRoots...),
				Direct:         match.Direct,
			}
			for i, req := range composer.Requests {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				seq := i + 1
				if seq <= lastSeq {
					continue
				}
				reqID := strings.TrimSpace(req.RequestID)
				// Advance the source-order cursor past every processed request;
				// empty requests are skipped as prompts but not re-read later.
				lastSeq = seq
				if reqID != "" {
					lastRequestID = reqID
				}
				if !isPromptTextUsable(req.Message.Text) {
					session.ExcludedPrompts++
					session.ExcludedReasons = append(session.ExcludedReasons, "empty request prompt")
					continue
				}
				rec := PromptRecord{
					Source:         SourceCopilot,
					ConversationID: sessionID,
					EntryID:        reqID,
					Sequence:       seq,
					Prompt:         req.Message.Text,
					// VS Code Copilot request entries are user chat turns; the
					// copilotide format exposes no parent/orchestrator signal (see
					// schema-proposal §8), so captured requests are labelled human.
					PromptOrigin:  PromptOriginHuman,
					Timestamp:     copilotTimestamp(req.Timestamp, composer.CreationDate),
					Model:         copilotModelID(req),
					MessageModels: nil,
					Reasoning:     extractCopilotThinking(req.Result.Metadata),
					PathHints:     nil,
					FilesChanged:  nil,
				}
				if req.Timestamp <= 0 {
					rec.TimestampBasis = "exchange"
				}
				if rec.EntryID == "" {
					rec.EntryID = sessionID + "#" + intToString(seq)
				}
				if usage := copilotUsage(req.Result.Metadata); usage != nil {
					rec.Usage = usage
				}
				changed, hints := extractCopilotEvidence(req, workspaceBase)
				rec.FilesChanged = changed
				rec.PathHints = hints
				session.Prompts = append(session.Prompts, rec)
			}
			nextCursor := copilotCursor{
				FilePath:            file.Path,
				FileSize:            file.Size,
				FileModTimeUnixNano: file.ModTimeNano,
				LastRequestID:       lastRequestID,
				LastSequence:        lastSeq,
			}
			if cursorJSON, merr := json.Marshal(nextCursor); merr == nil {
				session.Cursor = cursorJSON
			}
			res.Sessions = append(res.Sessions, session)
		}
	}
	return res, nil
}

func intToString(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func copilotTimestamp(ms, fallbackMs int64) time.Time {
	if ms <= 0 {
		ms = fallbackMs
	}
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func copilotModelID(req VSCodeRequestBlock) string {
	if resolved := extractCopilotResolvedModel(req.Response); resolved != "" {
		return resolved
	}
	if strings.TrimSpace(req.ModelID) != "" {
		return strings.TrimSpace(req.ModelID)
	}
	return "copilot/unknown"
}

// extractCopilotResolvedModel returns the model Copilot auto mode resolved to
// for this request (from autoModeResolution response items), if present. Last
// resolution wins (matching the pinned upstream provider).
func extractCopilotResolvedModel(responses []json.RawMessage) string {
	resolved := ""
	for _, raw := range responses {
		var item struct {
			Kind          string `json:"kind"`
			ResolvedModel string `json:"resolvedModel"`
		}
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		if item.Kind == "autoModeResolution" && item.ResolvedModel != "" {
			resolved = item.ResolvedModel
		}
	}
	return strings.TrimSpace(resolved)
}

// extractCopilotThinking mirrors SpecStory's ExtractThinkingFromMetadata: it
// collects visible streamed narration from tool-call rounds when the turn has
// real tool calls. Opaque kind:"thinking" response items are not decoded. The
// tail is redacted then truncated by the capture mapper.
func extractCopilotThinking(meta VSCodeResultMetadata) string {
	hasCalls := false
	for _, round := range meta.ToolCallRounds {
		if len(round.ToolCalls) > 0 {
			hasCalls = true
			break
		}
	}
	if !hasCalls {
		return ""
	}
	var b strings.Builder
	for _, round := range meta.ToolCallRounds {
		if len(round.ToolCalls) == 0 || strings.TrimSpace(round.Response) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(round.Response)
	}
	return strings.TrimSpace(b.String())
}

func copilotUsage(meta VSCodeResultMetadata) *logschema.Usage {
	if meta.PromptTokens == nil && meta.OutputTokens == nil {
		return nil
	}
	usage := &logschema.Usage{}
	if meta.PromptTokens != nil {
		v := *meta.PromptTokens
		usage.InputTokens = &v
	}
	if meta.OutputTokens != nil {
		v := *meta.OutputTokens
		usage.OutputTokens = &v
	}
	return usage
}

func isCopilotWriteToolName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if isWriteToolName(lower) {
		return true
	}
	switch {
	case strings.Contains(lower, "apply") && strings.Contains(lower, "patch"):
		return true
	case strings.Contains(lower, "create_file"), strings.Contains(lower, "createfile"):
		return true
	case strings.Contains(lower, "delete_file"), strings.Contains(lower, "deletefile"):
		return true
	case strings.Contains(lower, "replace"):
		return true
	case strings.Contains(lower, "insert_edit"), strings.Contains(lower, "insertedit"):
		return true
	case strings.Contains(lower, "edit"): // includes custom edit tools
		return true
	}
	return false
}

func extractCopilotEvidence(req VSCodeRequestBlock, workspaceBase string) (changed, hints []string) {
	var changedRaw, hintsRaw []string
	addChanged := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		changedRaw = append(changedRaw, p)
		hintsRaw = append(hintsRaw, p)
	}
	addHint := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		hintsRaw = append(hintsRaw, p)
	}

	for _, rawResp := range req.Response {
		var item struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(rawResp, &item) != nil {
			continue
		}
		switch item.Kind {
		case "textEditGroup", "notebookEditGroup":
			var group VSCodeTextEditGroupResponse
			if json.Unmarshal(rawResp, &group) == nil {
				p := group.Uri.FSPath
				if strings.TrimSpace(p) == "" {
					p = group.Uri.Path
				}
				addChanged(p)
			}
		case "toolInvocationSerialized":
			var inv VSCodeToolInvocationResponse
			if json.Unmarshal(rawResp, &inv) == nil {
				writeish := isCopilotWriteToolName(inv.ToolID)
				var paths []string
				collectCopilotPaths(inv.ResultDetails, &paths, 0)
				if len(paths) == 0 {
					if s, ok := inv.ResultDetails.(string); ok && s != "" {
						paths = append(paths, extractPatchPaths(s)...)
					}
				}
				for _, p := range paths {
					if writeish {
						addChanged(p)
					} else {
						addHint(p)
					}
				}
			}
		case "inlineReference":
			var ref struct {
				InlineReference VSCodeUri `json:"inlineReference"`
			}
			if json.Unmarshal(rawResp, &ref) == nil {
				p := ref.InlineReference.FSPath
				if strings.TrimSpace(p) == "" {
					p = ref.InlineReference.Path
				}
				addHint(p)
			}
		case "codeblockUri":
			var cb map[string]any
			if json.Unmarshal(rawResp, &cb) == nil {
				var paths []string
				collectCopilotPaths(cb, &paths, 0)
				for _, p := range paths {
					addHint(p)
				}
			}
		case "confirmation", "warning", "thinking", "autoModeResolution", "progressMessage", "progressTaskSerialized", "undoStop", "mcpServersStarting", "command":
			// No file-path evidence.
		default:
			// Unknown response kinds are ignored; never treated as prompts.
		}
	}

	meta := req.Result.Metadata
	for _, round := range meta.ToolCallRounds {
		for _, call := range round.ToolCalls {
			writeish := isCopilotWriteToolName(call.Name)
			var paths []string
			if args := strings.TrimSpace(call.Arguments); args != "" {
				var parsed any
				if json.Unmarshal([]byte(args), &parsed) == nil {
					collectCopilotPaths(parsed, &paths, 0)
				} else {
					paths = append(paths, extractPatchPaths(args)...)
				}
			}
			for _, p := range paths {
				if writeish {
					addChanged(p)
				} else {
					addHint(p)
				}
			}
		}
	}

	resolve := func(raw []string) []string {
		var out []string
		for _, p := range raw {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), "file://") {
				if dec, err := decodeURI(p); err == nil && dec != "" {
					p = dec
				}
			}
			p = strings.TrimSpace(p)
			if p == "" || strings.Contains(p, "://") {
				continue
			}
			p = filepath.FromSlash(p)
			if isNonLocalWindowsPath(p) {
				continue
			}
			if !filepath.IsAbs(p) {
				if workspaceBase == "" {
					continue
				}
				p = filepath.Join(normalizeAbs(workspaceBase), filepath.FromSlash(p))
			}
			out = append(out, normalizeAbs(p))
		}
		return dedupeStrings(out)
	}
	return resolve(changedRaw), resolve(hintsRaw)
}

var copilotPathKeys = map[string]bool{
	"filepath": true, "file_path": true, "path": true, "file": true, "filename": true,
	"target_file": true, "targetfile": true, "files": true, "uri": true, "fspath": true,
	"oldpath": true, "newpath": true, "fileuri": true, "relativefilepath": true,
}

func collectCopilotPaths(v any, out *[]string, depth int) {
	if v == nil || depth > 6 {
		return
	}
	switch x := v.(type) {
	case string:
		if strings.Contains(x, "*** ") || strings.Contains(x, "+++ ") {
			*out = append(*out, extractPatchPaths(x)...)
		}
	case []any:
		for _, item := range x {
			collectCopilotPaths(item, out, depth+1)
		}
	case map[string]any:
		for k, val := range x {
			lk := strings.ToLower(k)
			if copilotPathKeys[lk] {
				collectPathValue(val, out, depth+1)
				continue
			}
			if strings.Contains(lk, "patch") || lk == "input" || lk == "arguments" || lk == "content" {
				if s, ok := val.(string); ok {
					*out = append(*out, extractPatchPaths(s)...)
				}
			}
			collectCopilotPaths(val, out, depth+1)
		}
	}
}

func collectPathValue(v any, out *[]string, depth int) {
	if v == nil || depth > 6 {
		return
	}
	switch x := v.(type) {
	case string:
		if strings.TrimSpace(x) != "" {
			*out = append(*out, x)
		}
	case []any:
		for _, item := range x {
			collectPathValue(item, out, depth+1)
		}
	case map[string]any:
		// URI objects: {"fsPath": "...", "path": "..."} etc.
		for k, val := range x {
			lk := strings.ToLower(k)
			if lk == "fspath" || lk == "path" || lk == "fs_path" {
				collectPathValue(val, out, depth+1)
			}
		}
	}
}

// extractPatchPaths conservatively extracts file paths from apply-patch style
// text arguments (*** Update File:, *** Add File:, +++ b/...).
func extractPatchPaths(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		for _, prefix := range []string{"*** Update File:", "*** Add File:", "*** Delete File:", "*** Move to:"} {
			if strings.HasPrefix(trimmed, prefix) {
				if p := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); p != "" {
					out = append(out, p)
				}
			}
		}
		for _, prefix := range []string{"+++ b/", "--- a/"} {
			if strings.HasPrefix(trimmed, prefix) {
				if p := strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)); p != "" && p != "/dev/null" {
					out = append(out, p)
				}
			}
		}
	}
	return out
}
