package logschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// ValidateEntry checks the core v0.1 rules and the schemaVersion match. Error
// messages name the offending field only and never include prompt text,
// model ids or other arbitrary values.
func ValidateEntry(e Entry) error {
	if e.SchemaVersion != SchemaVersion {
		return fmt.Errorf("schemaVersion must be %q", SchemaVersion)
	}
	if strings.TrimSpace(e.EntryID) == "" {
		return errors.New("entryId is required")
	}
	if strings.TrimSpace(e.Conversation.Source) == "" {
		return errors.New("conversation.source is required")
	}
	if strings.TrimSpace(e.Conversation.ID) == "" {
		return errors.New("conversation.id is required")
	}
	if e.Sequence < 1 {
		return errors.New("sequence must be >= 1")
	}
	if strings.TrimSpace(e.Timestamp) == "" {
		return errors.New("timestamp is required")
	}
	ts, err := time.Parse(time.RFC3339Nano, e.Timestamp)
	if err != nil {
		return errors.New("timestamp must be an RFC 3339 UTC timestamp")
	}
	if _, offset := ts.Zone(); offset != 0 {
		return errors.New("timestamp must be UTC (no local offset)")
	}
	if strings.TrimSpace(e.Prompt) == "" {
		return errors.New("prompt is required")
	}
	if strings.TrimSpace(e.Model.Name) == "" {
		return errors.New("model.name is required")
	}
	if strings.TrimSpace(e.Model.RawID) == "" {
		return errors.New("model.rawId is required")
	}
	if e.Model.Unresolved && e.Model.Version != "" {
		return errors.New("model.version must be omitted when model.unresolved is true")
	}
	switch e.PromptOrigin {
	case "", "human", "orchestrator":
	default:
		return errors.New("promptOrigin must be human or orchestrator")
	}
	switch e.TimestampBasis {
	case "", "prompt", "exchange", "checkpoint":
	default:
		return errors.New("timestampBasis must be prompt, exchange or checkpoint")
	}
	return nil
}

// EncodeContainer renders a canonical note container document: compact JSON
// with HTML escaping disabled, followed by a single newline. The returned
// bytes are what a hook writes to git notes and what HashNoteBody hashes.
func EncodeContainer(entries []Entry) ([]byte, error) {
	if entries == nil {
		entries = make([]Entry, 0)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(Container{Entries: entries}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ParseStream reads one or more JSON containers from data and flattens their
// entries in order. Whitespace between containers is normal: native git notes
// concatenation joins note bodies with a blank line. A blank note yields no
// entries and no error.
func ParseStream(data []byte) ([]Entry, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	entries := make([]Entry, 0)
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			var syntaxErr *json.SyntaxError
			if errors.As(err, &syntaxErr) {
				return nil, fmt.Errorf("invalid JSON in prompt log at byte %d", syntaxErr.Offset)
			}
			return nil, errors.New("invalid JSON in prompt log")
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, errors.New("prompt log container must be a JSON object")
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, fmt.Errorf("invalid prompt log container: %w", err)
		}
		entriesRaw, ok := obj["entries"]
		if !ok {
			return nil, errors.New("prompt log container is missing the entries array")
		}
		entriesTrimmed := bytes.TrimSpace(entriesRaw)
		if len(entriesTrimmed) == 0 || entriesTrimmed[0] != '[' {
			return nil, errors.New("prompt log container entries must be an array")
		}
		var list []Entry
		if err := json.Unmarshal(entriesRaw, &list); err != nil {
			return nil, fmt.Errorf("invalid entries in prompt log container: %w", err)
		}
		entries = append(entries, list...)
	}
	return entries, nil
}

type entryKey struct {
	source  string
	id      string
	entryID string
}

func keyOf(e Entry) entryKey {
	return entryKey{source: e.Conversation.Source, id: e.Conversation.ID, entryID: e.EntryID}
}

// Dedupe keeps the first entry for each (conversation.source,
// conversation.id, entryId) triple, preserving input order.
func Dedupe(entries []Entry) []Entry {
	out := make([]Entry, 0, len(entries))
	seen := make(map[entryKey]bool, len(entries))
	for _, e := range entries {
		k := keyOf(e)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, e)
	}
	return out
}

// SortEntries orders entries by conversation (source, id), then conversation
// sequence, then entryId. This is the deterministic cross-note assembly order
// from docs/schema-proposal.md §5.3; sequence is authoritative within a
// conversation.
func SortEntries(entries []Entry) []Entry {
	out := make([]Entry, len(entries))
	copy(out, entries)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Conversation.Source != b.Conversation.Source {
			return a.Conversation.Source < b.Conversation.Source
		}
		if a.Conversation.ID != b.Conversation.ID {
			return a.Conversation.ID < b.Conversation.ID
		}
		if a.Sequence != b.Sequence {
			return a.Sequence < b.Sequence
		}
		return a.EntryID < b.EntryID
	})
	return out
}
