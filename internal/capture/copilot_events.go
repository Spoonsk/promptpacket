package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Copilot CLI keeps per-session event streams beside the session store:
// <dir>/session-state/<session-id>/events.jsonl. Only the decoded
// assistant.message.reasoningText values are extracted, and only in memory for
// the shared capture mapper to redact and truncate; assistant response content
// and encrypted/opaque reasoning are ignored and never stored.
const (
	copilotSessionStateDirName       = "session-state"
	copilotEventsFilename            = "events.jsonl"
	maxCopilotEventsFileBytes  int64 = 64 << 20
)

type copilotEventLine struct {
	Type string `json:"type"`
	Data struct {
		ReasoningText string `json:"reasoningText"`
	} `json:"data"`
}

// copilotSessionEventsPath returns the events.jsonl path for a session under
// the same directory as session-store.db. Session ids come from session data,
// so they must be a single safe path segment.
func copilotSessionEventsPath(dbPath, sessionID string) (string, bool) {
	dbPath = strings.TrimSpace(dbPath)
	sessionID = strings.TrimSpace(sessionID)
	if dbPath == "" || isNonLocalWindowsPath(dbPath) || !isSafeCopilotSessionID(sessionID) {
		return "", false
	}
	stateRoot := filepath.Join(filepath.Dir(dbPath), copilotSessionStateDirName)
	eventsPath := filepath.Join(stateRoot, sessionID, copilotEventsFilename)
	if isNonLocalWindowsPath(eventsPath) || !isWithin(stateRoot, eventsPath) {
		return "", false
	}
	return eventsPath, true
}

func isSafeCopilotSessionID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	if strings.ContainsAny(id, `/\:`) || strings.ContainsRune(id, 0) {
		return false
	}
	return filepath.Base(id) == id && !isNonLocalWindowsPath(id)
}

// loadCopilotTurnReasoning reads a Copilot CLI session events stream
// read-only and returns decoded reasoningText keyed by the session-store
// turn_index, concatenated in event order for each user turn. A missing file
// is normal (reasoning is optional); unreadable/oversized files return a
// value-free warning and no reasoning. The stream's user.message events delimit
// turns positionally in the session store's ordered turn list (matching the
// rows of `turns` ordered by turn_index, which may be sparse/non-zero-based);
// assistant.message events carry a per-assistant-step turnId that resets for
// each user message, so it is not the session-store turn_index. If the events
// stream's user-message count does not match len(turnIndices), the turn
// association is ambiguous and all reasoning for the session is omitted
// rather than shifted to the wrong turn.
func loadCopilotTurnReasoning(ctx context.Context, eventsPath string, turnIndices []int) (map[int]string, string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
	}
	data, err := readFileBounded(eventsPath, maxCopilotEventsFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", nil
		}
		if errors.Is(err, errFileTooLarge) {
			return nil, "copilot-cli: session-state events file exceeds bounded read size; reasoning tails omitted for that session", nil
		}
		return nil, "copilot-cli: could not read session-state events file; reasoning tails omitted for that session", nil
	}
	perTurn := map[int][]string{}
	userMessageIndex := -1
	userMessageCount := 0
	for _, rawLine := range bytes.Split(data, []byte{'\n'}) {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
		}
		line := bytes.TrimSpace(rawLine)
		if len(line) == 0 {
			continue
		}
		var ev copilotEventLine
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "user.message":
			userMessageIndex++
			userMessageCount++
		case "assistant.message":
			if userMessageIndex < 0 {
				continue
			}
			text := strings.TrimSpace(ev.Data.ReasoningText)
			if text == "" {
				continue
			}
			// Skip an identical immediate repeat without dropping distinct
			// assistant steps in the same user turn.
			list := perTurn[userMessageIndex]
			if len(list) > 0 && list[len(list)-1] == text {
				continue
			}
			perTurn[userMessageIndex] = append(list, text)
		}
	}
	if userMessageCount != len(turnIndices) {
		return nil, "copilot-cli: session-state events turn count does not match the session store; reasoning tails omitted for that session", nil
	}
	if len(perTurn) == 0 {
		return nil, "", nil
	}
	out := make(map[int]string, len(perTurn))
	for pos, parts := range perTurn {
		if pos < 0 || pos >= len(turnIndices) {
			return nil, "copilot-cli: session-state events turn mapping does not match the session store; reasoning tails omitted for that session", nil
		}
		out[turnIndices[pos]] = strings.Join(parts, "\n\n")
	}
	return out, "", nil
}
