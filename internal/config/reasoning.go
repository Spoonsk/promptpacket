package config

import "github.com/Spoonsk/promptpacket/internal/reasoningtail"

// ReasoningTailLength semantics (D4: redact-then-truncate, configurable):
// positive values keep the last N characters (runes) of the already-redacted
// reasoning text, moving the cut forward to the next word boundary so a tail
// never starts with half a word; 0 or -1 keep the whole reasoning text
// untruncated; values below -1 or above the built-in maximum are rejected as
// out of range. The hook-time capture mapper calls this helper after redacting
// the reasoning text, and review-table rendering reuses the shared helper for
// render-time display truncation. The built-in capture default is 2000
// characters; display limits are pipeline environment variables, not
// configuration settings.

// TruncateReasoningTail applies the reasoningTailLength setting to already
// redacted reasoning text. Non-positive lengths keep the whole text; positive
// lengths keep the last length runes, advancing the cut to the next word
// boundary when the window would start inside a word (falling back to the
// exact last-length suffix when there is no next word start inside the window,
// such as a single long token or only trailing whitespace to the end of the
// text). Callers must redact before truncating.
func TruncateReasoningTail(text string, length int) string {
	return reasoningtail.Truncate(text, length)
}
