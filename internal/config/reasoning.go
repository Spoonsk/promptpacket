package config

// ReasoningTailLength semantics (D4: redact-then-truncate, configurable):
// positive values keep the last N characters (runes) of the already-redacted
// reasoning text; 0 or -1 keep the whole reasoning text untruncated; values
// below -1 or above the built-in maximum are rejected as out of range. Capture
// is still a stub, so this is a pure helper wired for the capture slice; the
// setting is validated and inspectable now.

// TruncateReasoningTail applies the reasoningTailLength setting to already
// redacted reasoning text. Non-positive lengths keep the whole text; positive
// lengths keep the last length runes. Callers must redact before truncating.
func TruncateReasoningTail(text string, length int) string {
	if length <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= length {
		return text
	}
	return string(runes[len(runes)-length:])
}
