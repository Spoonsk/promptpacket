package publish

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// StatusSchemaVersion identifies the value-free local publication status file.
const StatusSchemaVersion = "promptpacket-publish-status/0.1"

// StatusFileRelPath is the per-clone uncommitted publication status path
// relative to the repository's common git dir. It stores only value-free
// bookkeeping (remote name, notes ref, object ids, timestamps, status and
// value-free error/recovery text) and never prompt text, note bodies, secrets
// or remote URLs.
const StatusFileRelPath = "promptpacket/publish-status.json"

// FailureInfo is the value-free record of the last failed publication attempt.
type FailureInfo struct {
	Error    string `json:"error"`
	Attempts int    `json:"attempts,omitempty"`
	At       string `json:"at,omitempty"`
	Recovery string `json:"recovery,omitempty"`
}

// RemoteStatus is the value-free recorded publication state for one remote.
type RemoteStatus struct {
	Remote        string `json:"remote"`
	NotesRef      string `json:"notesRef"`
	Status        string `json:"status"` // synced | pending | failed
	LocalOID      string `json:"localOid,omitempty"`
	RemoteOID     string `json:"remoteOid,omitempty"`
	Attempts      int    `json:"attempts,omitempty"`
	LastAttemptAt string `json:"lastAttemptAt,omitempty"`
	LastSuccessAt string `json:"lastSuccessAt,omitempty"`
	LastFailureAt string `json:"lastFailureAt,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	Recovery      string `json:"recovery,omitempty"`
}

// StatusFile is the on-disk publication status document.
type StatusFile struct {
	SchemaVersion string                  `json:"schemaVersion"`
	Remotes       map[string]RemoteStatus `json:"remotes"`
}

// PublishStatusPath returns the publication status file path under the
// repository's common git dir (shared by linked worktrees of one clone).
func PublishStatusPath(commonGitDir string) string {
	return filepath.Join(commonGitDir, filepath.FromSlash(StatusFileRelPath))
}

// LoadStatusFile reads the local publication status file. A missing or
// malformed file is treated as empty state (best-effort, never fails a
// publication or preview).
func LoadStatusFile(commonGitDir string) StatusFile {
	empty := StatusFile{SchemaVersion: StatusSchemaVersion, Remotes: map[string]RemoteStatus{}}
	if commonGitDir == "" {
		return empty
	}
	data, err := os.ReadFile(PublishStatusPath(commonGitDir))
	if err != nil {
		return empty
	}
	var sf StatusFile
	if err := json.Unmarshal(data, &sf); err != nil {
		return empty
	}
	if sf.Remotes == nil {
		sf.Remotes = map[string]RemoteStatus{}
	}
	if sf.SchemaVersion == "" {
		sf.SchemaVersion = StatusSchemaVersion
	}
	return sf
}

// SaveStatusFile writes the publication status file atomically (temp file in
// the same directory + rename). The write is best-effort: callers ignore
// errors and never fail a publication because bookkeeping could not be saved.
func SaveStatusFile(commonGitDir string, sf StatusFile) error {
	if commonGitDir == "" {
		return nil
	}
	if sf.SchemaVersion == "" {
		sf.SchemaVersion = StatusSchemaVersion
	}
	if sf.Remotes == nil {
		sf.Remotes = map[string]RemoteStatus{}
	}
	path := PublishStatusPath(commonGitDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".publish-status-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// recordSuccess updates the in-memory status file for remote with a verified
// synced outcome.
func recordSuccess(commonGitDir, remote, localOID, remoteOID string, attempts int, at time.Time) {
	sf := LoadStatusFile(commonGitDir)
	stamp := at.UTC().Format(time.RFC3339)
	st := sf.Remotes[remote]
	st.Remote = remote
	st.NotesRef = logschema.NoteRef
	st.Status = "synced"
	st.LocalOID = localOID
	st.RemoteOID = remoteOID
	st.Attempts = attempts
	st.LastAttemptAt = stamp
	st.LastSuccessAt = stamp
	st.LastFailureAt = ""
	st.LastError = ""
	st.Recovery = ""
	sf.Remotes[remote] = st
	_ = SaveStatusFile(commonGitDir, sf)
}

// recordFailure updates the in-memory status file for remote with a value-free
// failed outcome and recovery hint.
func recordFailure(commonGitDir, remote, localOID, remoteOID, reason, recovery string, attempts int, at time.Time) {
	sf := LoadStatusFile(commonGitDir)
	stamp := at.UTC().Format(time.RFC3339)
	st := sf.Remotes[remote]
	st.Remote = remote
	st.NotesRef = logschema.NoteRef
	st.Status = "failed"
	st.LocalOID = localOID
	st.RemoteOID = remoteOID
	st.Attempts = attempts
	st.LastAttemptAt = stamp
	st.LastFailureAt = stamp
	st.LastError = reason
	st.Recovery = recovery
	sf.Remotes[remote] = st
	_ = SaveStatusFile(commonGitDir, sf)
}
