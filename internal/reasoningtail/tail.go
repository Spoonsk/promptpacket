// Package reasoningtail provides the shared reasoning-tail truncation helper
// used at capture time and at render time. It is a pure text helper and
// carries no configuration-layer behavior.
package reasoningtail

import "unicode"

// Truncate returns the trailing part of text within a length-rune budget.
// Non-positive lengths (0 or -1) keep the whole text unchanged, and text that
// is already within length runes is returned unchanged with no cut.
//
// When a cut is needed, the cut starts at the last length runes unless that
// window starts inside a word: the start then advances past the partial
// leading word to the next word start (and any separating whitespace), so the
// tail never starts with half a word and never exceeds the budget. If there
// is no whitespace boundary inside the window (for example a single long
// token), it falls back to the exact last-length-rune suffix. If the partial
// word is followed only by trailing whitespace to the end of the text, the
// tail starts at that whitespace boundary instead of inside the word.
//
// Truncation is rune-based so multi-byte UTF-8 text is never split.
func Truncate(text string, length int) string {
	if length <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= length {
		return text
	}
	start := len(runes) - length
	if startInsideWord(runes, start) {
		j := start
		for j < len(runes) && !unicode.IsSpace(runes[j]) {
			j++
		}
		if j < len(runes) {
			wordBoundary := j
			for j < len(runes) && unicode.IsSpace(runes[j]) {
				j++
			}
			if j < len(runes) {
				start = j
			} else {
				start = wordBoundary
			}
		}
	}
	return string(runes[start:])
}

// startInsideWord reports whether the cut before runes[start] would split a
// word. A cut at the start of text, adjacent to whitespace, or inside a run of
// whitespace is not inside a word.
func startInsideWord(runes []rune, start int) bool {
	return start > 0 && start < len(runes) &&
		!unicode.IsSpace(runes[start-1]) && !unicode.IsSpace(runes[start])
}
