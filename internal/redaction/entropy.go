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
		if isSensitiveAssignmentKeyBeforePlaceholder(text, m[0], m[1]) {
			continue
		}
		token := text[m[0]:m[1]]
		if isOpaqueSecret(token) {
			*out = append(*out, span{m[0], m[1], genericType, tierEntropy, 10})
		}
	}
}

// isSensitiveAssignmentKeyBeforePlaceholder is the narrow idempotence guard
// for already-redacted output: a token ending in '=' immediately before a
// placeholder, whose identifier-shaped key part looks like a sensitive key
// assignment (for example APP_DB_PASSWORD_PROD_2026_R8K4M2=[REDACTED:password]).
// Standalone opaque tokens merely adjacent to a placeholder are NOT skipped;
// they must still be redacted.
func isSensitiveAssignmentKeyBeforePlaceholder(text string, start, end int) bool {
	token := text[start:end]
	if !strings.HasSuffix(token, "=") || end >= len(text) || text[end] != '[' {
		return false
	}
	key := strings.TrimRight(token, "=")
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	envStyle := isEnvStyleKey(key)
	lowerKey := strings.ToLower(key)
	lowerSegmented := lowerKey == key && strings.ContainsAny(key, "_.-")
	if !envStyle && !lowerSegmented {
		return false
	}
	if _, sensitive := classifyKey(key, envStyle); sensitive {
		return true
	}
	upper := strings.ToUpper(key)
	return strings.Contains(upper, "KEY") || strings.Contains(upper, "SENSITIVE")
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
