package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// maxSessionFileBytes bounds one Copilot chat session read on the commit path;
// oversized session files are skipped with a value-free missing-log warning.
const maxSessionFileBytes int64 = 32 << 20

// maxWorkspaceMetadataBytes bounds VS Code workspace.json metadata reads.
const maxWorkspaceMetadataBytes int64 = 1 << 20

// maxWorkspaceFileBytes bounds .code-workspace folder-list reads.
const maxWorkspaceFileBytes int64 = 4 << 20

// LoadCopilotSessionFile reads and parses one VS Code Copilot chat session file
// (.json snapshot or .jsonl incremental envelope stream). Adapted from
// SpecStory's copilotide loader.go (Apache-2.0, pinned tag v2.17.0; see
// specstory/NOTICE.md), with the upstream debug/raw side-file paths removed so
// this package only ever returns in-memory data. Reads are bounded and Windows
// UNC/device paths are rejected.
func LoadCopilotSessionFile(path string) (*VSCodeComposer, error) {
	return loadCopilotSessionFileWithLimit(path, maxSessionFileBytes)
}

func loadCopilotSessionFileWithLimit(path string, maxBytes int64) (*VSCodeComposer, error) {
	data, err := readFileBounded(path, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("could not read Copilot session file")
	}
	var composer VSCodeComposer
	if strings.HasSuffix(strings.ToLower(path), ".jsonl") {
		composer, err = parseCopilotJSONL(data)
		if err != nil {
			return nil, err
		}
	} else {
		if err := json.Unmarshal(data, &composer); err != nil {
			return nil, fmt.Errorf("could not parse Copilot session JSON")
		}
	}
	return &composer, nil
}

func parseCopilotJSONL(data []byte) (VSCodeComposer, error) {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return VSCodeComposer{}, fmt.Errorf("empty Copilot session JSONL file")
	}
	lines := strings.Split(trimmed, "\n")
	var firstLine struct {
		Kind int             `json:"kind"`
		V    json.RawMessage `json:"v"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(lines[0], "\r")), &firstLine); err != nil {
		return VSCodeComposer{}, fmt.Errorf("could not parse first Copilot JSONL line")
	}
	if firstLine.Kind != 0 {
		return VSCodeComposer{}, fmt.Errorf("expected kind:0 in first Copilot JSONL line")
	}
	var composerMap map[string]any
	if err := json.Unmarshal(firstLine.V, &composerMap); err != nil {
		return VSCodeComposer{}, fmt.Errorf("could not parse initial Copilot JSONL state")
	}
	for i := 1; i < len(lines); i++ {
		line := strings.TrimSuffix(lines[i], "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var update struct {
			Kind int   `json:"kind"`
			K    []any `json:"k"`
			V    any   `json:"v"`
		}
		if err := json.Unmarshal([]byte(line), &update); err != nil {
			continue
		}
		if len(update.K) == 0 {
			continue
		}
		switch update.Kind {
		case 1:
			// Replace value at key path.
			_ = copilotSetAtPath(composerMap, update.K, update.V)
		case 2:
			// Append items to the array at key path (new requests/responses).
			_ = copilotAppendUpdate(composerMap, update.K, update.V)
		default:
			// Unknown future envelope kind: skip conservatively.
		}
	}
	finalData, err := json.Marshal(composerMap)
	if err != nil {
		return VSCodeComposer{}, fmt.Errorf("could not encode updated Copilot session")
	}
	var composer VSCodeComposer
	if err := json.Unmarshal(finalData, &composer); err != nil {
		return VSCodeComposer{}, fmt.Errorf("could not parse updated Copilot session")
	}
	return composer, nil
}

func copilotPathIndex(seg any) (int, bool) {
	f, ok := seg.(float64)
	if !ok || f != float64(int(f)) || f < 0 {
		return 0, false
	}
	return int(f), true
}

func copilotSetAtPath(container any, keyPath []any, value any) any {
	if len(keyPath) == 0 {
		return value
	}
	switch seg := keyPath[0].(type) {
	case string:
		m, ok := container.(map[string]any)
		if !ok {
			if container != nil {
				return nil
			}
			m = make(map[string]any)
		}
		m[seg] = copilotSetAtPath(m[seg], keyPath[1:], value)
		return m
	case float64:
		idx, ok := copilotPathIndex(seg)
		if !ok {
			return container
		}
		s, isSlice := container.([]any)
		if !isSlice {
			if container != nil {
				return container
			}
			s = []any{}
		}
		if idx > len(s) {
			return container
		}
		if idx == len(s) {
			s = append(s, nil)
		}
		s[idx] = copilotSetAtPath(s[idx], keyPath[1:], value)
		return s
	default:
		return container
	}
}

func copilotGetAtPath(container any, keyPath []any) any {
	current := container
	for _, seg := range keyPath {
		switch key := seg.(type) {
		case string:
			m, ok := current.(map[string]any)
			if !ok {
				return nil
			}
			current = m[key]
		case float64:
			idx, ok := copilotPathIndex(key)
			if !ok {
				return nil
			}
			s, isSlice := current.([]any)
			if !isSlice || idx >= len(s) {
				return nil
			}
			current = s[idx]
		default:
			return nil
		}
	}
	return current
}

func copilotAppendUpdate(composerMap map[string]any, keyPath []any, value any) error {
	newItems, isArray := value.([]any)
	if !isArray {
		copilotSetAtPath(composerMap, keyPath, value)
		return nil
	}
	if existing, ok := copilotGetAtPath(composerMap, keyPath).([]any); ok {
		newItems = append(existing, newItems...)
	}
	copilotSetAtPath(composerMap, keyPath, newItems)
	return nil
}

func copilotFileStem(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(strings.TrimSuffix(base, ".jsonl"), ".json")
}

var errCopilotNoSessionsDir = errors.New("chatSessions directory missing")
