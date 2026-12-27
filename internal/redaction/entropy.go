package redaction

import (
	"math"
	"regexp"
	"strings"
)

// Tier 3 — entropy-only opaque strings. Any long, high-entropy token is
// redacted as the generic [REDACTED:secret], even when no format or keyword
// identifies it. Over-redacting commit SHAs, UUIDs, checksums, public
// certificate bodies and technical identifiers is an accepted loss.

var reOpaqueToken = regexp.MustCompile(`[A-Za-z0-9+/=_-]{16,}`)

const (
	opaqueMinLen              = 16
	opaqueMinEntropyWithDigit = 3.5
	opaqueMinEntropyNoDigit   = 4.2
	opaqueMinDistinctChars    = 8
)

func collectEntropy(text string, out *[]span) {
	for _, m := range reOpaqueToken.FindAllStringIndex(text, -1) {
		if followedByPlaceholderContext(text, m[1]) {
			continue
		}
		token := text[m[0]:m[1]]
		if isOpaqueSecret(token) {
			*out = append(*out, span{m[0], m[1], genericType, tierEntropy, 10})
		}
	}
}

// followedByPlaceholderContext reports whether a token ends immediately before
// an existing placeholder, allowing assignment-ish separators in between
// (KEY=[REDACTED:password], KEY: "[REDACTED]", KEY -> ...). Such a token is an
// assignment key/prefix, not an opaque secret; skipping it keeps Redact
// idempotent on already-redacted output.
func followedByPlaceholderContext(text string, pos int) bool {
	i := pos
	for i < len(text) {
		c := text[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '"' || c == '\'' || c == '`' ||
			c == ':' || c == '=' || c == '-' || c == '<' || c == '>' {
			i++
			continue
		}
		if strings.HasPrefix(text[i:], "\u201c") || strings.HasPrefix(text[i:], "\u201d") ||
			strings.HasPrefix(text[i:], "\u2018") || strings.HasPrefix(text[i:], "\u2019") {
			i += len("\u201c")
			continue
		}
		break
	}
	return strings.HasPrefix(text[i:], "[REDACTED:")
}

func isOpaqueSecret(token string) bool {
	if len(token) < opaqueMinLen {
		return false
	}
	distinct := make(map[byte]struct{}, len(token))
	hasDigit, hasLetter := false, false
	for i := 0; i < len(token); i++ {
		c := token[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			hasLetter = true
		}
		distinct[c] = struct{}{}
	}
	if !hasLetter || len(distinct) < opaqueMinDistinctChars {
		return false
	}
	entropy := shannonEntropy(token)
	if hasDigit {
		return entropy >= opaqueMinEntropyWithDigit
	}
	// All-letter long opaque tokens (e.g. base64 without digits) must clear a
	// higher bar so ordinary long words are not swept up.
	return entropy >= opaqueMinEntropyNoDigit
}

func shannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	var entropy float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}
