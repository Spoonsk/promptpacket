package redaction

import (
	"math"
	"regexp"
	"strings"
	"unicode"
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
		if isSensitiveAssignmentKeyBeforePlaceholder(text, m[0], m[1]) ||
			isPreservableStructuredSensitiveKey(text, m[0], m[1]) {
			continue
		}
		token := text[m[0]:m[1]]
		if isOpaqueSecret(token) {
			*out = append(*out, span{m[0], m[1], genericType, tierEntropy, 10})
		}
	}
}

// isPreservableStructuredSensitiveKey extends the clean-structured-key
// exemption to colon/quoted/spaced assignment styles: a clean sensitive key
// token (SERVICE2_PASSWORD, VERSION2_API_KEY, ...) followed by an assignment
// delimiter in any style (SERVICE2_PASSWORD: value, SERVICE2_PASSWORD = value,
// SERVICE2_PASSWORD="value", "SERVICE2_PASSWORD": value) is a structured key,
// not an opaque secret. Opaque random tokens that merely contain or end in a
// keyword fail isStructuredSensitiveKey and still redact recall-first.
func isPreservableStructuredSensitiveKey(text string, start, end int) bool {
	token := text[start:end]
	hasEqualsDelimiter := strings.HasSuffix(token, "=")
	key := strings.TrimRight(token, "=")
	key = trimOpaqueLeadingPunctuation(key)
	if key == "" || !isIdentifierKey(key) {
		return false
	}
	envLike := isEnvStyleKey(strings.TrimLeft(key, "_"))
	if _, sensitive := classifyKey(key, envLike); !sensitive {
		return false
	}
	if !isStructuredSensitiveKey(key) {
		return false
	}
	if hasEqualsDelimiter {
		// The token regex already consumed the '=' delimiter; whatever follows
		// (quote, placeholder, raw value, space, newline) is the value side.
		return true
	}
	// Otherwise the key token ends before its delimiter/quote. Accept optional
	// spaces, a colon/equals delimiter, or a closing quote followed by one.
	i := end
	for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
		i++
	}
	if i < len(text) && (text[i] == ':' || text[i] == '=') {
		return true
	}
	if end < len(text) && (text[end] == '"' || text[end] == '\'') {
		j := end + 1
		for j < len(text) && (text[j] == ' ' || text[j] == '\t') {
			j++
		}
		if j < len(text) && (text[j] == ':' || text[j] == '=') {
			return true
		}
	}
	return false
}

// isSensitiveAssignmentKeyBeforePlaceholder is the narrow idempotence guard
// for already-redacted output: a token ending in '=' immediately before a
// placeholder, whose identifier-shaped key part is a structured sensitive key
// assignment across key styles (APP_DB_PASSWORD_PROD_2026_R8K4M2=,
// DB-PASSWORD-2026-X9K4=, _API_KEY_2026=, longNumberedPassword2026=,
// LONG_SENSITIVE_PASSWORD_2026=). Standalone opaque tokens merely adjacent to
// a placeholder, including tokens ending in KEY=, are NOT skipped; they must
// still be redacted.
func isSensitiveAssignmentKeyBeforePlaceholder(text string, start, end int) bool {
	token := text[start:end]
	if !strings.HasSuffix(token, "=") || end >= len(text) || text[end] != '[' {
		return false
	}
	key := trimOpaqueLeadingPunctuation(strings.TrimRight(token, "="))
	if key == "" || !isIdentifierKey(key) {
		return false
	}
	envLike := isEnvStyleKey(strings.TrimLeft(key, "_"))
	if _, sensitive := classifyKey(key, envLike); !sensitive {
		return false
	}
	return isStructuredSensitiveKey(key)
}

// trimOpaqueLeadingPunctuation strips leading opaque-token punctuation/digits
// before an identifier key (for example "/" or "+" or a digit prefix that the
// entropy token regex includes but an assignment key does not start with).
func trimOpaqueLeadingPunctuation(s string) string {
	for len(s) > 0 {
		c := s[0]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_' {
			return s
		}
		s = s[1:]
	}
	return s
}

func isIdentifierKey(key string) bool {
	if key == "" {
		return false
	}
	first := key[0]
	if !((first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z') || first == '_') {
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
	return true
}

var structuredSingleKeywords = []string{
	"authorization", "authorisation", "passphrase", "hostname", "privatekey", "clientsecret", "accesskey", "secretkey",
	"credentials", "credential", "password", "username", "apikey", "passwd",
	"secrets", "secret", "tokens", "token", "session", "cookie", "auth",
	"users", "user", "login", "hosts", "host", "pass", "pwd",
}

var structuredKeywordPairs = [][2]string{
	{"api", "key"}, {"access", "key"}, {"private", "key"}, {"user", "name"},
}

// structuredKeyTokens tokenises a key for structured-key recognition, also
// splitting at digit-to-uppercase transitions (password2026X9K4 ->
// password2026, x9k4) without changing classifyKey's own tokenisation.
func structuredKeyTokens(key string) []string {
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(key)
	for i, r := range runes {
		prevDigit := i > 0 && runes[i-1] >= '0' && runes[i-1] <= '9'
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && i > 0 && (unicode.IsLower(runes[i-1]) || prevDigit):
			flush()
			cur = append(cur, r)
		case unicode.IsUpper(r) && i > 0 && unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1]):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return tokens
}

// isStructuredSensitiveKey aligns the idempotence guard with classifyKey:
// realistic sensitive key assignments (separators, camelCase, env-style,
// concatenated keyword + numeric/letter suffix, numbered word prefixes such
// as service2/version3/postgres15, leading underscore) are recognised, while
// opaque random tokens that contain or end in a sensitive keyword are not
// exempted (recall-first over-redaction).
func isStructuredSensitiveKey(key string) bool {
	tokens := structuredKeyTokens(key)
	if len(tokens) == 0 {
		return false
	}
	for i, tok := range tokens {
		suffixTokens := strings.Join(tokens[i+1:], "")
		prefixTokens := tokens[:i]
		for idx := 0; idx < len(tok); idx++ {
			best := ""
			for _, kw := range structuredSingleKeywords {
				if idx+len(kw) <= len(tok) && tok[idx:idx+len(kw)] == kw && len(kw) > len(best) {
					best = kw
				}
			}
			if best == "" {
				continue
			}
			prefixWithin := tok[:idx]
			suffix := tok[idx+len(best):] + suffixTokens
			if structuredOccurrenceIsKey(prefixTokens, prefixWithin, suffix) {
				return true
			}
		}
		for _, pair := range structuredKeywordPairs {
			if tok != pair[0] || i+1 >= len(tokens) {
				continue
			}
			next := tokens[i+1]
			if !strings.HasPrefix(next, pair[1]) {
				continue
			}
			suffix := next[len(pair[1]):] + strings.Join(tokens[i+2:], "")
			if structuredOccurrenceIsKey(prefixTokens, "", suffix) {
				return true
			}
		}
	}
	return false
}

// structuredOccurrenceIsKey accepts a sensitive keyword occurrence only when
// the surrounding key structure is word-like: prefix tokens are clean
// letter/trailing-digit words with at most one numbered token, a keyword
// embedded inside a token has at most 5 plain letters before it, and the
// suffix is not a long opaque random token. Keyword-at-end clean keys (e.g.
// SERVICE2_PASSWORD, DBPASSWORD, LONG_SENSITIVE_PASSWORD) are accepted;
// opaque random keyword-containing tokens are not.
func structuredOccurrenceIsKey(prefixTokens []string, prefixWithin, suffix string) bool {
	if !cleanStructuredPrefixTokens(prefixTokens) {
		return false
	}
	if !cleanStructuredPrefixWithin(prefixWithin) {
		return false
	}
	if len(suffix) >= opaqueMinLen && isOpaqueSecret(suffix) {
		return false
	}
	return true
}

// cleanStructuredToken reports whether a token looks word-like: all letters,
// or letters followed by a short digit run (<=4), or pure digits of length <=4.
// Digits followed by letters (random alnum mixing) are rejected.
func cleanStructuredToken(tok string) (hasDigits, ok bool) {
	if tok == "" {
		return false, false
	}
	run := 0
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigits = true
			run++
			if run > 4 {
				return false, false
			}
		case c >= 'a' && c <= 'z':
			if run > 0 {
				return false, false
			}
		default:
			return false, false
		}
	}
	return hasDigits, true
}

func cleanStructuredPrefixTokens(tokens []string) bool {
	digitTokens := 0
	for _, tok := range tokens {
		hasDigits, ok := cleanStructuredToken(tok)
		if !ok {
			return false
		}
		if hasDigits {
			digitTokens++
		}
	}
	return digitTokens <= 1
}

func cleanStructuredPrefixWithin(s string) bool {
	if s == "" {
		return true
	}
	if len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}

// isOpaqueTokenCandidate reports whether s is exactly one high-entropy opaque
// token as the entropy tier sees it (including '=' assignment delimiters).
func isOpaqueTokenCandidate(s string) bool {
	loc := reOpaqueToken.FindStringIndex(s)
	return loc != nil && loc[0] == 0 && loc[1] == len(s) && isOpaqueSecret(s)
}

func isOpaqueTokenChar(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '+' || c == '/' || c == '=' || c == '_' || c == '-'
}

// opaqueAttachedValueSpan returns an entropy-tier span for an attached value
// token when the combined key=value token (starting at keyStart, ending at the
// end of the contiguous value token) is itself a high-entropy opaque token.
// This preserves the entropy tier's whole-token redaction when an opaque key
// prefix span has already been emitted on the first pass. Typed value spans
// (tier 1/2) overlap this tier-3 span and win precedence.
func opaqueAttachedValueSpan(text string, keyStart, delimEnd int) (span, bool) {
	i := delimEnd
	for i < len(text) && isOpaqueTokenChar(text[i]) {
		i++
	}
	if i <= delimEnd {
		return span{}, false
	}
	if !isOpaqueTokenCandidate(text[keyStart:i]) {
		return span{}, false
	}
	return span{delimEnd, i, genericType, tierEntropy, 10}, true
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
