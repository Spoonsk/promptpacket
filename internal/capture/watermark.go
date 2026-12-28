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

// maxWatermarkBytes bounds the local watermark read on the commit path.
const maxWatermarkBytes = 16 << 20

// ConversationState is one per-(source, conversation.id) capture watermark
// entry. It stores identity/cursor metadata only, never prompt, reasoning or
// tool text. Cursor is opaque provider-owned JSON so adding/replacing a provider
// never changes this shared structure.
type ConversationState struct {
	Source         string          `json:"source"`
	ConversationID string          `json:"conversationId"`
	ParentID       string          `json:"parentId,omitempty"`
	LastEntryID    string          `json:"lastEntryId,omitempty"`
	LastSequence   int             `json:"lastSequence,omitempty"`
	LastTimestamp  string          `json:"lastTimestamp,omitempty"`
	Cursor         json.RawMessage `json:"cursor,omitempty"`
	UpdatedAt      string          `json:"updatedAt,omitempty"`
}

// Watermark is the per-clone uncommitted capture cursor document. It records
// what session entries were already captured so each commit reads only newly
// appended session data. Providers holds opaque provider-level identity JSON
// keyed by Provider.Name() (for example a database file identity); shared code
// persists it without interpreting it.
type Watermark struct {
	SchemaVersion string                       `json:"schemaVersion"`
	UpdatedAt     string                       `json:"updatedAt,omitempty"`
	LastSyncAt    string                       `json:"lastSyncAt,omitempty"`
	Conversations map[string]ConversationState `json:"conversations"`
	Providers     map[string]json.RawMessage   `json:"providers,omitempty"`
}

func cloneRawJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	out := make(json.RawMessage, len(raw))
	copy(out, raw)
	return out
}

func newWatermark() *Watermark {
	return &Watermark{
		SchemaVersion: WatermarkSchemaVersion,
		Conversations: map[string]ConversationState{},
		Providers:     map[string]json.RawMessage{},
	}
}

func conversationKey(source, id string) string {
	return source + "/" + id
}

// conversationStatesForSource returns the persisted generic conversation states
// owned by source, keyed by conversation id, for one provider run.
func conversationStatesForSource(wm *Watermark, source string) map[string]ConversationState {
	out := map[string]ConversationState{}
	if wm == nil {
		return out
	}
	for _, st := range wm.Conversations {
		if st.Source != source || st.ConversationID == "" {
			continue
		}
		st.Cursor = cloneRawJSON(st.Cursor)
		out[st.ConversationID] = st
	}
	return out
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
	data, err := readFileBounded(path, maxWatermarkBytes)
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
	if parsed.Providers == nil {
		parsed.Providers = map[string]json.RawMessage{}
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
	if wm.Providers == nil {
		wm.Providers = map[string]json.RawMessage{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(wm); err != nil {
		return fmt.Errorf("could not encode capture watermark")
	}
	return writeFileDurable(WatermarkPath(commonGitDir), buf.Bytes(), 0o644)
}

// mergeCursors applies provider conversation cursor updates and provider-level
// identity updates into the watermark. Existing LastEntryID/LastSequence/
// LastTimestamp are filled by capture from the newest redacted entry actually
// written for that conversation (when present).
func mergeCursors(wm *Watermark, states []ConversationState, providerStates map[string]json.RawMessage, now time.Time) {
	if wm == nil {
		return
	}
	if wm.Conversations == nil {
		wm.Conversations = map[string]ConversationState{}
	}
	if wm.Providers == nil {
		wm.Providers = map[string]json.RawMessage{}
	}
	stamp := formatTimestampUTC(now)
	for _, state := range states {
		if state.ConversationID == "" || state.Source == "" {
			continue
		}
		key := conversationKey(state.Source, state.ConversationID)
		prev := wm.Conversations[key]
		if state.ParentID == "" {
			state.ParentID = prev.ParentID
		}
		if state.LastEntryID == "" {
			state.LastEntryID = prev.LastEntryID
		}
		if state.LastSequence == 0 {
			state.LastSequence = prev.LastSequence
		}
		if state.LastTimestamp == "" {
			state.LastTimestamp = prev.LastTimestamp
		}
		if len(state.Cursor) == 0 {
			state.Cursor = cloneRawJSON(prev.Cursor)
		} else {
			state.Cursor = cloneRawJSON(state.Cursor)
		}
		state.UpdatedAt = stamp
		wm.Conversations[key] = state
	}
	for name, raw := range providerStates {
		if strings.TrimSpace(name) == "" || len(raw) == 0 {
			continue
		}
		wm.Providers[name] = cloneRawJSON(raw)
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
