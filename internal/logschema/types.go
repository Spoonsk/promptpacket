// Package logschema defines the promptreceipts log schema (v0.1), validation
// and the note-container encoding shared by the transport hooks and the
// extractor.
//
// The schema is documented in docs/schema-proposal.md. Each entry carries its
// own schemaVersion (`promptreceipts-log/0.1`); a note is a JSON container
// `{"entries":[...]}`. Native git-notes concatenation can leave several
// containers in one note separated by whitespace, so the reader accepts a
// stream of containers and flattens them.
package logschema

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// SchemaVersion is the approved v0.1 entry schema identifier.
const SchemaVersion = "promptreceipts-log/0.1"

// NoteRef is the git notes ref used for promptreceipts logs.
const NoteRef = "refs/notes/promptreceipts"

// Container is the minimal JSON note document: `{"entries":[...]}`. The
// per-entry schemaVersion is the compatibility unit; there is no envelope
// version.
type Container struct {
	Entries []Entry `json:"entries"`
}

// Conversation is the conversation grouping identity, scoped to
// (source, native session id).
type Conversation struct {
	Source   string `json:"source"`
	ID       string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
}

// Model is the entry's primary display model.
type Model struct {
	Name       string `json:"name"`
	Version    string `json:"version,omitempty"`
	RawID      string `json:"rawId"`
	Unresolved bool   `json:"unresolved,omitempty"`
}

// Usage holds the normalized unambiguous token counters. Pointers preserve
// the distinction between an absent metric and a genuinely reported zero
// (D8).
type Usage struct {
	InputTokens      *int `json:"inputTokens,omitempty"`
	OutputTokens     *int `json:"outputTokens,omitempty"`
	CacheReadTokens  *int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  *int `json:"reasoningTokens,omitempty"`
}

// Entry is one prompt event in one conversation (v0.1 core + optional fields).
// Unknown top-level optional fields are preserved in Extra so transport and
// extraction do not lose fields added by a compatible v0.1 writer.
type Entry struct {
	SchemaVersion string       `json:"schemaVersion"`
	EntryID       string       `json:"entryId"`
	Conversation  Conversation `json:"conversation"`
	Sequence      int          `json:"sequence"`
	Timestamp     string       `json:"timestamp"`
	Prompt        string       `json:"prompt"`
	Model         Model        `json:"model"`

	ReasoningEffort string          `json:"reasoningEffort,omitempty"`
	ReasoningTail   string          `json:"reasoningTail,omitempty"`
	MessageModels   []Model         `json:"messageModels,omitempty"`
	FilesChanged    []string        `json:"filesChanged,omitempty"`
	Usage           *Usage          `json:"usage,omitempty"`
	Outcomes        json.RawMessage `json:"outcomes,omitempty"`
	PromptOrigin    string          `json:"promptOrigin,omitempty"`
	TimestampBasis  string          `json:"timestampBasis,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var knownEntryFields = map[string]bool{
	"schemaVersion":   true,
	"entryId":         true,
	"conversation":    true,
	"sequence":        true,
	"timestamp":       true,
	"prompt":          true,
	"model":           true,
	"reasoningEffort": true,
	"reasoningTail":   true,
	"messageModels":   true,
	"filesChanged":    true,
	"usage":           true,
	"outcomes":        true,
	"promptOrigin":    true,
	"timestampBasis":  true,
}

// UnmarshalJSON decodes the known v0.1 fields and preserves unknown top-level
// optional fields (schema reader rule: ignore unknown optional fields, never
// crash).
func (e *Entry) UnmarshalJSON(data []byte) error {
	type alias Entry
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	*e = Entry(a)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for k, v := range raw {
		if knownEntryFields[k] {
			continue
		}
		if e.Extra == nil {
			e.Extra = make(map[string]json.RawMessage)
		}
		e.Extra[k] = v
	}
	return nil
}

// marshalNoHTML encodes v compactly without HTML escaping (json.Marshal
// escapes <, > and & by default, which would mangle prompt text).
func marshalNoHTML(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// MarshalJSON emits the known v0.1 fields plus any preserved unknown optional
// fields.
func (e Entry) MarshalJSON() ([]byte, error) {
	type alias Entry
	base, err := marshalNoHTML(alias(e))
	if err != nil {
		return nil, err
	}
	if len(e.Extra) == 0 {
		return base, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(base, &m); err != nil {
		return nil, err
	}
	for k, v := range e.Extra {
		if _, exists := m[k]; exists {
			continue
		}
		m[k] = v
	}
	return marshalNoHTML(m)
}

// HashNoteBody returns the trailer hash anchor for a canonical note container
// body: `sha256:<hex>` over the exact bytes of the container document
// (including its trailing newline as stored by git notes).
func HashNoteBody(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}
