package transport

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// Commit-message trailer keys. The trailer carries identifiers only; the full
// redacted transcript lives in the git note.
const (
	TrailerLog     = "Promptreceipts-Log"
	TrailerCount   = "Promptreceipts-Count"
	TrailerHash    = "Promptreceipts-Hash"
	TrailerSession = "Promptreceipts-Session"
	TrailerModel   = "Promptreceipts-Model"

	trailerKeyPrefix = "Promptreceipts-"
)

// BuildTrailerLines renders the trailer block for the entries attached in this
// commit. Hash anchors the canonical note container body attached for these
// entries (sha256:<hex> over the exact JSON bytes, including trailing
// newline). Sessions are `<source>/<id>` pairs and models use the display
// label; both are deduplicated in first-appearance order.
func BuildTrailerLines(entries []logschema.Entry, body []byte) []string {
	lines := []string{
		fmt.Sprintf("%s: %s", TrailerLog, logschema.SchemaVersion),
		fmt.Sprintf("%s: %s", TrailerCount, strconv.Itoa(len(entries))),
		fmt.Sprintf("%s: %s", TrailerHash, logschema.HashNoteBody(body)),
	}
	seenSessions := map[string]bool{}
	seenModels := map[string]bool{}
	for _, e := range entries {
		session := sanitizeTrailerValue(e.Conversation.Source + "/" + e.Conversation.ID)
		if session != "" && !seenSessions[session] {
			seenSessions[session] = true
			lines = append(lines, fmt.Sprintf("%s: %s", TrailerSession, session))
		}
		model := sanitizeTrailerValue(modelLabel(e.Model))
		if model != "" && !seenModels[model] {
			seenModels[model] = true
			lines = append(lines, fmt.Sprintf("%s: %s", TrailerModel, model))
		}
	}
	return lines
}

func modelLabel(m logschema.Model) string {
	if m.Unresolved {
		return m.Name
	}
	if m.Version != "" {
		return m.Name + " " + m.Version
	}
	return m.Name
}

func sanitizeTrailerValue(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

func isTrailerLine(line string) (key, value string, ok bool) {
	if !strings.HasPrefix(line, trailerKeyPrefix) {
		return "", "", false
	}
	idx := strings.Index(line, ":")
	if idx <= len(trailerKeyPrefix) {
		return "", "", false
	}
	key = line[:idx]
	for _, r := range key[len(trailerKeyPrefix):] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return "", "", false
		}
	}
	return key, strings.TrimSpace(line[idx+1:]), true
}

// ParseTrailers extracts Promptreceipts-* trailer key/value pairs from a
// commit message. Repeated keys (Session, Model) are preserved in order.
func ParseTrailers(message string) map[string][]string {
	out := map[string][]string{}
	for _, raw := range strings.Split(message, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		key, value, ok := isTrailerLine(line)
		if !ok {
			continue
		}
		out[key] = append(out[key], value)
	}
	return out
}

// HasPromptreceiptsTrailer reports whether the message carries any
// Promptreceipts-* trailer.
func HasPromptreceiptsTrailer(message string) bool {
	for _, raw := range strings.Split(message, "\n") {
		if _, _, ok := isTrailerLine(strings.TrimSuffix(raw, "\r")); ok {
			return true
		}
	}
	return false
}

// StripPromptreceiptsTrailers removes existing Promptreceipts-* trailer lines
// before fresh identifiers are appended on an amend. The returned message
// keeps a single trailing newline when non-empty.
func StripPromptreceiptsTrailers(message string) string {
	var b strings.Builder
	for _, raw := range strings.SplitAfter(message, "\n") {
		line := strings.TrimSuffix(raw, "\n")
		line = strings.TrimSuffix(line, "\r")
		if _, _, ok := isTrailerLine(line); ok {
			continue
		}
		b.WriteString(raw)
	}
	out := strings.TrimRight(b.String(), " \t\r\n")
	if out == "" {
		return ""
	}
	return out + "\n"
}

// HasCommitMessageContent reports whether the commit message has a real
// message after Git's comment/scissors cleanup, so a trailer is never added to
// an empty message (which would otherwise defeat Git's empty-message abort).
func HasCommitMessageContent(message, commentPrefix string) bool {
	if commentPrefix == "" {
		commentPrefix = "#"
	}
	for _, raw := range strings.Split(message, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if isScissorsLine(line, commentPrefix) {
			break
		}
		if strings.HasPrefix(line, commentPrefix) {
			continue
		}
		if strings.TrimSpace(line) != "" {
			return true
		}
	}
	return false
}

func isScissorsLine(line, commentPrefix string) bool {
	if !strings.HasPrefix(line, commentPrefix) {
		return false
	}
	rest := strings.TrimPrefix(line, commentPrefix)
	rest = strings.TrimLeft(rest, " \t")
	return strings.HasPrefix(rest, "------------------------ >8")
}
