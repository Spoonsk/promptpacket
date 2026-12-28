package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// readPendingSpool reads existing pending entries from the per-worktree spool
// using the same multi-container stream format as the transport pending reader.
// It validates every existing entry before capture will append to it, so a
// corrupt or invalid spool is preserved untouched rather than clobbered.
// maxPendingSpoolBytes bounds the local pending spool read on the commit path.
const maxPendingSpoolBytes = 32 << 20

func readPendingSpool(path string) (entries []logschema.Entry, exists bool, err error) {
	if path == "" {
		return nil, false, errors.New("pending spool path is unavailable")
	}
	data, err := readFileBounded(path, maxPendingSpoolBytes)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if errors.Is(err, errFileTooLarge) {
			return nil, true, fmt.Errorf("pending spool exceeds bounded read size")
		}
		return nil, false, fmt.Errorf("pending spool could not be read")
	}
	entries, err = logschema.ParseStream(data)
	if err != nil {
		return nil, true, fmt.Errorf("pending spool is not a valid promptreceipts container: %w", err)
	}
	for i, e := range entries {
		if verr := logschema.ValidateEntry(e); verr != nil {
			return nil, true, fmt.Errorf("pending spool entry %d is invalid: %w", i+1, verr)
		}
	}
	return entries, true, nil
}

// mergePendingEntries preserves existing pending entries and appends new ones,
// deduplicating on the (conversation.source, conversation.id, entryId) triple.
func mergePendingEntries(existing, added []logschema.Entry) []logschema.Entry {
	combined := make([]logschema.Entry, 0, len(existing)+len(added))
	combined = append(combined, existing...)
	combined = append(combined, added...)
	return logschema.Dedupe(combined)
}

// durablePendingWrite is the temp+fsync+rename write of a merged pending spool
// container. It returns the number of newly added unique entries.
func durablePendingWrite(path string, existing, added []logschema.Entry) (merged []logschema.Entry, addedUnique int, err error) {
	if path == "" {
		return nil, 0, errors.New("pending spool path is unavailable")
	}
	if len(existing) > 0 {
		existingKeys := make(map[string]bool, len(existing))
		for _, e := range existing {
			existingKeys[e.Conversation.Source+"\x00"+e.Conversation.ID+"\x00"+e.EntryID] = true
		}
		newKeys := map[string]bool{}
		for _, e := range added {
			k := e.Conversation.Source + "\x00" + e.Conversation.ID + "\x00" + e.EntryID
			if existingKeys[k] || newKeys[k] {
				continue
			}
			newKeys[k] = true
			addedUnique++
		}
	} else {
		seen := map[string]bool{}
		for _, e := range added {
			k := e.Conversation.Source + "\x00" + e.Conversation.ID + "\x00" + e.EntryID
			if seen[k] {
				continue
			}
			seen[k] = true
			addedUnique++
		}
	}
	merged = mergePendingEntries(existing, added)
	for i, e := range merged {
		if verr := logschema.ValidateEntry(e); verr != nil {
			return nil, 0, fmt.Errorf("captured entry %d failed validation: %w", i+1, verr)
		}
	}
	body, err := logschema.EncodeContainer(merged)
	if err != nil {
		return nil, 0, fmt.Errorf("could not encode pending spool")
	}
	// Ensure directory exists before durable write (temp file is created in the
	// destination directory). Existing file permissions are replaced by the
	// canonical 0644 spool mode.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, 0, fmt.Errorf("could not create pending spool directory")
	}
	if err := writeFileDurable(path, body, 0o644); err != nil {
		return nil, 0, err
	}
	return merged, addedUnique, nil
}

// validateEncodedContainer decodes a container file body (used by tests to
// ensure raw prompt values never appear in the written spool without reading
// prompt content into logs). It returns entries only; callers inspect types.
func parseContainerForTests(body []byte) ([]logschema.Entry, error) {
	var raw json.RawMessage = body
	var container logschema.Container
	if err := json.Unmarshal(raw, &container); err != nil {
		return nil, err
	}
	return container.Entries, nil
}
