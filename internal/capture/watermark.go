package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WatermarkSchemaVersion identifies the per-clone capture watermark document.
const WatermarkSchemaVersion = "promptreceipts-capture-watermark/0.1"

// watermarkFileName lives under <common-git-dir>/promptreceipts/ beside the
// other per-clone local caches (org rules/policy) and is never committed.
const watermarkFileName = "capture-watermark.json"

// OpenCodeCursor is the per-conversation incremental cursor/scan signature for
// an OpenCode SQLite session. The signature fields let an unchanged session be
// skipped without reading its message history; LastRowSeq is the highest
// session_message.seq already consumed.
type OpenCodeCursor struct {
	LastRowSeq        int64 `json:"lastRowSeq"`
	MessageCount      int64 `json:"messageCount"`
	LastMessageUpdate int64 `json:"lastMessageUpdate"`
	LastMessageSeq    int64 `json:"lastMessageSeq"`
	PartCount         int64 `json:"partCount,omitempty"`
	LastPartUpdate    int64 `json:"lastPartUpdate,omitempty"`
}

// CopilotCursor is the per-conversation cursor/file identity for a VS Code
// Copilot session file. FilePath is local-only (never prompt content).
type CopilotCursor struct {
	FilePath            string `json:"filePath,omitempty"`
	FileSize            int64  `json:"fileSize,omitempty"`
	FileModTimeUnixNano int64  `json:"fileModTimeUnixNano,omitempty"`
	LastRequestID       string `json:"lastRequestId,omitempty"`
	LastSequence        int    `json:"lastSequence,omitempty"`
}

// ConversationState is one per-(source, conversation.id) capture watermark
// entry. It stores identity/cursor metadata only, never prompt, reasoning or
// tool text.
type ConversationState struct {
	Source         string          `json:"source"`
	ConversationID string          `json:"conversationId"`
	ParentID       string          `json:"parentId,omitempty"`
	LastEntryID    string          `json:"lastEntryId,omitempty"`
	LastSequence   int             `json:"lastSequence,omitempty"`
	LastTimestamp  string          `json:"lastTimestamp,omitempty"`
	OpenCode       *OpenCodeCursor `json:"opencode,omitempty"`
	Copilot        *CopilotCursor  `json:"copilot,omitempty"`
	UpdatedAt      string          `json:"updatedAt,omitempty"`
}

// FileIdentity is the local metadata (path/size/modtime of the database and its
// WAL sidecar) used to skip reopening an unchanged OpenCode database on a
// commit with no new OpenCode activity. It contains no prompt/session content.
type FileIdentity struct {
	Path               string `json:"path"`
	Size               int64  `json:"size"`
	ModTimeUnixNano    int64  `json:"modTimeUnixNano"`
	WALSize            int64  `json:"walSize,omitempty"`
	WALModTimeUnixNano int64  `json:"walModTimeUnixNano,omitempty"`
}

// Watermark is the per-clone uncommitted capture cursor document. It records
// what session entries were already captured so each commit reads only newly
// appended session data.
type Watermark struct {
	SchemaVersion string                       `json:"schemaVersion"`
	UpdatedAt     string                       `json:"updatedAt,omitempty"`
	LastSyncAt    string                       `json:"lastSyncAt,omitempty"`
	Conversations map[string]ConversationState `json:"conversations"`
	OpenCodeDB    *FileIdentity                `json:"openCodeDb,omitempty"`
}

func openCodeFileIdentity(path string) *FileIdentity {
	path = filepath.Clean(path)
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	id := &FileIdentity{
		Path:            path,
		Size:            info.Size(),
		ModTimeUnixNano: info.ModTime().UnixNano(),
	}
	if walInfo, werr := os.Stat(path + "-wal"); werr == nil {
		id.WALSize = walInfo.Size()
		id.WALModTimeUnixNano = walInfo.ModTime().UnixNano()
	}
	return id
}

func (f *FileIdentity) matches(path string) bool {
	if f == nil {
		return false
	}
	if !pathsEqual(f.Path, path) {
		return false
	}
	cur := openCodeFileIdentity(path)
	if cur == nil {
		return false
	}
	return cur.Size == f.Size && cur.ModTimeUnixNano == f.ModTimeUnixNano &&
		cur.WALSize == f.WALSize && cur.WALModTimeUnixNano == f.WALModTimeUnixNano
}

func newWatermark() *Watermark {
	return &Watermark{SchemaVersion: WatermarkSchemaVersion, Conversations: map[string]ConversationState{}}
}

func conversationKey(source, id string) string {
	return source + "/" + id
}

// WatermarkPath returns the per-clone capture watermark path under the shared
// common git dir.
func WatermarkPath(commonGitDir string) string {
	return filepath.Join(commonGitDir, "promptreceipts", watermarkFileName)
}

// LoadWatermark reads the watermark. A missing file is not an error and yields
// an empty watermark with exists=false. Invalid/schema-mismatched content is
// returned as an error so callers can warn loudly and reprocess safely
// (at-least-once; transport triple dedupe absorbs duplicates).
func LoadWatermark(commonGitDir string) (wm *Watermark, exists bool, err error) {
	if strings.TrimSpace(commonGitDir) == "" {
		return newWatermark(), false, nil
	}
	path := WatermarkPath(commonGitDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return newWatermark(), false, nil
		}
		return newWatermark(), false, fmt.Errorf("could not read capture watermark")
	}
	var parsed Watermark
	if err := json.Unmarshal(bytes.TrimSpace(data), &parsed); err != nil {
		return newWatermark(), true, fmt.Errorf("capture watermark is not valid JSON")
	}
	if parsed.SchemaVersion != WatermarkSchemaVersion {
		return newWatermark(), true, fmt.Errorf("capture watermark has an unsupported schemaVersion")
	}
	if parsed.Conversations == nil {
		parsed.Conversations = map[string]ConversationState{}
	}
	return &parsed, true, nil
}

// SaveWatermark durably writes the watermark (temp file, fsync, rename).
func SaveWatermark(commonGitDir string, wm *Watermark) error {
	if wm == nil {
		wm = newWatermark()
	}
	if strings.TrimSpace(commonGitDir) == "" {
		return errors.New("common git dir is unavailable; capture watermark not saved")
	}
	wm.SchemaVersion = WatermarkSchemaVersion
	if wm.Conversations == nil {
		wm.Conversations = map[string]ConversationState{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(wm); err != nil {
		return fmt.Errorf("could not encode capture watermark")
	}
	return writeFileDurable(WatermarkPath(commonGitDir), buf.Bytes(), 0o644)
}

// mergeCursors applies provider cursor updates into the watermark. Existing
// conversation state is replaced by the provider's updated state; LastEntryID/
// LastSequence/LastTimestamp are filled by capture from the newest redacted
// entry actually written for that conversation (when present).
func mergeCursors(wm *Watermark, sessions []CapturedSession, now time.Time) {
	if wm == nil {
		return
	}
	if wm.Conversations == nil {
		wm.Conversations = map[string]ConversationState{}
	}
	stamp := formatTimestampUTC(now)
	for _, s := range sessions {
		if s.ConversationID == "" {
			continue
		}
		key := conversationKey(s.Source, s.ConversationID)
		state := s.Cursor
		state.Source = s.Source
		state.ConversationID = s.ConversationID
		if s.ParentID != "" && state.ParentID == "" {
			state.ParentID = s.ParentID
		}
		state.UpdatedAt = stamp
		prev := wm.Conversations[key]
		if state.LastEntryID == "" {
			state.LastEntryID = prev.LastEntryID
		}
		if state.LastSequence == 0 {
			state.LastSequence = prev.LastSequence
		}
		if state.LastTimestamp == "" {
			state.LastTimestamp = prev.LastTimestamp
		}
		wm.Conversations[key] = state
	}
	wm.UpdatedAt = stamp
	wm.LastSyncAt = stamp
}

// recordCapturedEntry updates a conversation cursor's captured-entry identity
// fields (and returns the effective state) after an entry is mapped.
func updateCursorEntry(state *ConversationState, entryID string, sequence int, timestamp string) {
	if state == nil {
		return
	}
	if sequence >= state.LastSequence {
		state.LastSequence = sequence
		state.LastEntryID = entryID
		state.LastTimestamp = timestamp
	}
}

// copilotFileUnchanged reports whether a session file at path with size/modTime
// was already parsed and recorded in the watermark. This lets a hook skip
// parsing unchanged session files entirely.
func (wm *Watermark) copilotFileUnchanged(path string, size, modUnixNano int64) bool {
	if wm == nil {
		return false
	}
	for _, st := range wm.Conversations {
		if st.Copilot == nil {
			continue
		}
		if st.Copilot.FilePath != "" && pathsEqual(st.Copilot.FilePath, path) &&
			st.Copilot.FileSize == size && st.Copilot.FileModTimeUnixNano == modUnixNano {
			return true
		}
	}
	return false
}

// writeFileDurable writes data to a temp file in the destination directory,
// fsyncs it, renames it over path, and best-effort fsyncs the directory on
// platforms that support it. A failed write leaves any existing file untouched.
func writeFileDurable(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("could not create directory for %s", filepath.Base(path))
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("could not create temporary file for %s", filepath.Base(path))
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("could not write temporary file for %s", filepath.Base(path))
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("could not sync temporary file for %s", filepath.Base(path))
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("could not close temporary file for %s", filepath.Base(path))
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("could not set permissions for %s", filepath.Base(path))
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("could not atomically replace %s", filepath.Base(path))
	}
	// Best-effort directory fsync (Unix); on Windows opening a directory as a
	// file fails and is ignored. Directory durability is a best-effort extra;
	// the file itself was fsynced before rename.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
