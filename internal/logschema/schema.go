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
	"unicode"
)

// ValidateEntry checks the core rules, the supported schemaVersion (current or
// legacy) and the optional branch/branchBasis rules. Error messages name the
// offending field only and never include prompt text, model ids, branch names
// or other arbitrary values.
func ValidateEntry(e Entry) error {
	if !IsSupportedSchemaVersion(e.SchemaVersion) {
		return fmt.Errorf("schemaVersion must be %q or %q", LegacySchemaVersion, SchemaVersion)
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
	if err := validateBranchAttribution(e.Branch, e.BranchBasis); err != nil {
		return err
	}
	return nil
}

// validateBranchAttribution enforces the v0.2 optional branch field rules.
// Errors never echo the branch or basis value.
func validateBranchAttribution(branch, basis string) error {
	switch basis {
	case "":
		if branch != "" {
			return errors.New("branch requires branchBasis reflog or capture")
		}
	case BranchBasisUnknown:
		if branch != "" {
			return errors.New("branch must be omitted when branchBasis is unknown")
		}
	case BranchBasisReflog, BranchBasisCapture:
		if branch == "" {
			return errors.New("branch is required when branchBasis is reflog or capture")
		}
		if !IsValidBranchName(branch) {
			return errors.New("branch must be a valid, trimmed branch name without control characters or whitespace")
		}
	default:
		return errors.New("branchBasis must be reflog, capture or unknown")
	}
	return nil
}

// IsValidBranchName reports whether name is a reasonable short git branch name
// (the rules of git check-ref-format --branch minus git's own ref store
// lookup). It intentionally accepts any valid UTF-8 git branch shape rather
// than a narrow ASCII allow-list, including names such as `@`, hex-looking
// names (`cafe`, `deadbeef`) and refs/heads-shaped names, while rejecting
// whitespace, control characters, revision syntax and ref-format-invalid names.
func IsValidBranchName(name string) bool {
	if name == "" || name == "HEAD" {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	if strings.HasSuffix(name, ".") {
		return false
	}
	if strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") {
		return false
	}
	for _, bad := range []string{"~", "^", ":", "?", "*", "[", "\\"} {
		if strings.Contains(name, bad) {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	for _, r := range name {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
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
