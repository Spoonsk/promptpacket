package redaction

import (
	"regexp"
	"strconv"
	"strings"
)

// Tier 1 — known formats. These patterns recognise standard, distinguishable
// secret shapes. A match is redacted in full (whole key, whole URL, whole
// certificate block) with the most specific placeholder type that fits.

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	rePGPPrivateKey = regexp.MustCompile(`(?s)-----BEGIN PGP PRIVATE KEY BLOCK-----.*?-----END PGP PRIVATE KEY BLOCK-----`)
)

// providerKeyPatterns are well-known provider API key formats. All map to
// [REDACTED:api-key]; specific provider identity is intentionally not part of
// the stored placeholder vocabulary.
var providerKeyPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\bSG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bnpm_[A-Za-z0-9]{30,}\b`),
	regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{30,}\b`),
	regexp.MustCompile(`\bhf_[A-Za-z0-9]{20,}\b`),
}

var (
	reJWT           = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reBearer        = regexp.MustCompile(`(?i)\bbearer[ \t]+["'\x60<\[(]?([A-Za-z0-9._~+/=-]{8,})`)
	reBasicHeader   = regexp.MustCompile(`(?i)\b(?:proxy-)?authorization[ \t]*:[ \t]*basic[ \t]+["'\x60<\[(]?([A-Za-z0-9+/=._~-]{8,})`)
	reBasicBare     = regexp.MustCompile(`(?i)\bbasic[ \t]+["'\x60<\[(]?([A-Za-z0-9+/=._~-]{8,})`)
	reCurlUserShort = regexp.MustCompile(`(?i)\bcurl\b[^\r\n]*?[ \t]-u[ \t]*=?[ \t]*`)
	reCurlUserLong  = regexp.MustCompile(`(?i)\bcurl\b[^\r\n]*?[ \t]--user(?:[ \t]*=[ \t]*|[ \t]+)`)
	reConnectionURI = regexp.MustCompile(`(?i)\b(?:postgres(?:ql)?|mysql|mariadb|mongodb(?:\+srv)?|rediss?|amqps?|mssql|sqlserver|clickhouse|oracle|jdbc:[a-z0-9]+|cockroachdb|neo4j(?:\+s)?|cassandra|couchdb|elasticsearch|memcached|influxdb)://[^\s'"<>\x60)\]]+`)
	// Key-value connection strings start at a key token, never at arbitrary
	// prose: only single-token keys and the common multi-word ADO.NET/JDBC key
	// names are allowed, so a prose prefix ("connect using Server=...") is not
	// absorbed into the first key.
	reKeyValueConn = regexp.MustCompile(`(?i)(?:[A-Za-z_][A-Za-z0-9_.-]*|user[ \t]+id|user[ \t]+name|data[ \t]+source|network[ \t]+address|initial[ \t]+catalog|trust[ \t]+server[ \t]+certificate|integrated[ \t]+security|application[ \t]+name)[ \t]*=[ \t]*[^;\r\n'"]+(?:;[ \t]*(?:[A-Za-z_][A-Za-z0-9_.-]*|user[ \t]+id|user[ \t]+name|data[ \t]+source|network[ \t]+address|initial[ \t]+catalog|trust[ \t]+server[ \t]+certificate|integrated[ \t]+security|application[ \t]+name)[ \t]*=[ \t]*[^;\r\n'"]+)+`)
	// Credentialed URLs: user:password@ (user may be empty), or token-only
	// userinfo user@. Both are redacted whole as credentialed-url.
	reCredentialedURL  = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://(?:[^/\s:@'"<>\x60]*:[^/\s@'"<>\x60]+|[^/\s:@'"<>\x60]+)@[^\s'"<>\x60)\]]+`)
	reInternalHostname = regexp.MustCompile(`(?i)\b(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)+(?:internal|local|corp|lan|intranet|private|localdomain|svc|consul|home\.arpa)\b`)
	reIPv4             = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
)

// Known-format priorities inside tier 1. Higher wins on overlap.
const (
	prioPrivateKey       = 100
	prioConnectionString = 97
	prioCredentialedURL  = 96
	prioAPIKey           = 90
	prioJWT              = 85
	prioBasicAuth        = 80
	prioBearer           = 75
	prioCurlCredential   = 95
	prioInternalHostname = 50
	prioIPAddress        = 40
)

func collectKnownFormats(text string, out *[]span) {
	emitWhole := func(re *regexp.Regexp, priority int, typ Type) {
		for _, m := range re.FindAllStringIndex(text, -1) {
			start, end := m[0], m[1]
			if typ == TypeConnectionString || typ == TypeCredentialedURL {
				end = trimTrailingURLPunctuation(text, end)
			}
			if end > start {
				*out = append(*out, span{start, end, typ, tierKnownFormat, priority})
			}
		}
	}

	emitWhole(rePEMPrivateKey, prioPrivateKey, TypePrivateKey)
	emitWhole(rePGPPrivateKey, prioPrivateKey, TypePrivateKey)

	for _, re := range providerKeyPatterns {
		emitWhole(re, prioAPIKey, TypeAPIKey)
	}

	emitWhole(reJWT, prioJWT, TypeJWT)

	// Bearer and Basic redact the credential that follows the scheme word so
	// the review signal ("they pasted an Authorization header") survives.
	for _, loc := range reBearer.FindAllStringSubmatchIndex(text, -1) {
		start, end := loc[2], loc[3]
		if start < 0 || end <= start || !looksLikeOpaqueToken(text[start:end]) {
			continue
		}
		// A bracket wrapper must not turn an existing "[REDACTED:...]"
		// placeholder into a redacted token.
		if isBracketPlaceholderInterior(text, start) {
			continue
		}
		start, end = expandBracketWrapper(text, start, end)
		*out = append(*out, span{start, end, TypeBearerToken, tierKnownFormat, prioBearer})
	}
	for _, loc := range reBasicHeader.FindAllStringSubmatchIndex(text, -1) {
		start, end := loc[2], loc[3]
		if end > start && !isBracketPlaceholderInterior(text, start) {
			start, end = expandBracketWrapper(text, start, end)
			*out = append(*out, span{start, end, TypeBasicAuth, tierKnownFormat, prioBasicAuth})
		}
	}
	for _, loc := range reBasicBare.FindAllStringSubmatchIndex(text, -1) {
		start, end := loc[2], loc[3]
		if start < 0 || end <= start {
			continue
		}
		// "basic authentication" must not be read as Basic credentials.
		if !looksLikeBasicCredential(text[start:end]) {
			continue
		}
		if isBracketPlaceholderInterior(text, start) {
			continue
		}
		start, end = expandBracketWrapper(text, start, end)
		*out = append(*out, span{start, end, TypeBasicAuth, tierKnownFormat, prioBasicAuth})
	}

	for _, re := range []*regexp.Regexp{reCurlUserShort, reCurlUserLong} {
		for _, loc := range re.FindAllStringIndex(text, -1) {
			start, end, _, quoted, ok := scanFlagValue(text, loc[1])
			if !ok || end <= start {
				continue
			}
			value := text[start:end]
			if !strings.Contains(value, ":") || containsPlaceholder(value) {
				continue
			}
			if !quoted && strings.HasPrefix(value, "-") {
				continue
			}
			*out = append(*out, span{start, end, TypeCredential, tierKnownFormat, prioCurlCredential})
		}
	}

	emitWhole(reConnectionURI, prioConnectionString, TypeConnectionString)

	for _, m := range reKeyValueConn.FindAllStringIndex(text, -1) {
		if isConnectionKeyValue(text[m[0]:m[1]]) {
			end := trimTrailingURLPunctuation(text, m[1])
			*out = append(*out, span{m[0], end, TypeConnectionString, tierKnownFormat, prioConnectionString})
		}
	}

	emitWhole(reCredentialedURL, prioCredentialedURL, TypeCredentialedURL)

	emitWhole(reInternalHostname, prioInternalHostname, TypeHostname)

	for _, m := range reIPv4.FindAllStringIndex(text, -1) {
		if isPrivateIPv4(text[m[0]:m[1]]) {
			*out = append(*out, span{m[0], m[1], TypeIPAddress, tierKnownFormat, prioIPAddress})
		}
	}
}

// looksLikeOpaqueToken filters prose that follows "Bearer" ("bearer
// authentication is required") without rejecting real tokens: a value passes
// if it carries a digit, an uppercase letter, a token-ish symbol, is long
// enough (20+ chars) that ordinary prose is unlikely, or is a short
// all-lowercase token (8-19 letters) that is not a common auth-prose word.
func looksLikeOpaqueToken(value string) bool {
	if len(value) < 8 {
		return false
	}
	hasDigit, hasUpper := false, false
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		}
	}
	if hasDigit || hasUpper || strings.ContainsAny(value, "./_~+=") {
		return true
	}
	if isShortLowercaseCredential(value) {
		return true
	}
	return len(value) >= 20
}

// looksLikeBasicCredential filters ordinary prose ("basic authentication")
// and accepts base64-looking values, plus short all-lowercase tokens
// (including hyphenated ones) that are not common auth-prose words.
// isBracketPlaceholderInterior reports whether start is the first byte after a
// '[' wrapper that opens one of our own [REDACTED:...] placeholder tokens, so
// an optional bracket wrapper in an auth-scheme pattern never redacts a
// placeholder's label.
func isBracketPlaceholderInterior(text string, start int) bool {
	return start > 0 && text[start-1] == '[' && strings.HasPrefix(text[start-1:], "[REDACTED:")
}

// expandBracketWrapper widens a matched token to include a balanced
// square-bracket wrapper so "[token]" becomes "[REDACTED:type]" rather than
// "[[REDACTED:type]]".
func expandBracketWrapper(text string, start, end int) (int, int) {
	if start > 0 && end < len(text) && text[start-1] == '[' && text[end] == ']' {
		return start - 1, end + 1
	}
	return start, end
}

func looksLikeBasicCredential(value string) bool {
	if len(value) < 8 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || c == '+' || c == '/' || c == '=' ||
			c == '_' || c == '.' || c == '~' {
			return true
		}
	}
	if isShortLowercaseCredential(value) {
		return true
	}
	return len(value) >= 20
}

// isShortLowercaseCredential accepts an 8-19 character all-lowercase token
// (hyphenated tokens are accepted too) unless it is a common word used in
// prose after an auth scheme ("bearer authentication", "basic
// authentication").
func isShortLowercaseCredential(value string) bool {
	if len(value) < 8 || len(value) > 19 {
		return false
	}
	hasLetter := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '-' {
			continue
		}
		if c < 'a' || c > 'z' {
			return false
		}
		hasLetter = true
	}
	if !hasLetter {
		return false
	}
	if _, prose := authSchemeProseWords[value]; prose {
		return false
	}
	return true
}

var authSchemeProseWords = map[string]struct{}{
	"authentication": {}, "authorization": {}, "auth": {}, "credential": {}, "credentials": {},
	"token": {}, "tokens": {}, "scheme": {}, "schemes": {}, "header": {}, "headers": {},
	"access": {}, "grant": {}, "flow": {}, "mode": {}, "realm": {}, "challenge": {},
	"support": {}, "supported": {}, "required": {}, "optional": {}, "prefix": {},
	"encoding": {}, "format": {}, "standard": {}, "specification": {}, "method": {},
	"mechanism": {}, "information": {}, "overview": {}, "security": {}, "example": {},
	"examples": {}, "usage": {}, "guide": {}, "docs": {}, "documentation": {},
	"protocol": {}, "session": {}, "sessions": {}, "policy": {}, "policies": {},
	"config": {}, "configuration": {}, "settings": {}, "parameter": {}, "parameters": {},
	"option": {}, "options": {}, "feature": {}, "features": {}, "behavior": {},
	"behaviour": {}, "semantics": {}, "implementation": {}, "details": {},
}

// isConnectionKeyValue validates an ADO.NET/JDBC-style "Key=Value;..."
// connection string: it must contain both a server/host endpoint key and a
// credential key (password or username/user id/uid). Recall-first: a
// connection string that names a user but omits the password is still a
// connection string and is redacted whole so the username never survives raw.
func isConnectionKeyValue(match string) bool {
	hasEndpoint, hasCredential := false, false
	for _, part := range strings.Split(match, ";") {
		key, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.Join(strings.Fields(key), " ")) {
		case "server", "host", "data source", "datasource", "address", "addr", "network address", "hostname":
			hasEndpoint = true
		case "password", "pwd", "passwd", "username", "user name", "user", "user id", "userid", "uid", "login":
			hasCredential = true
		}
	}
	return hasEndpoint && hasCredential
}

// isPrivateIPv4 reports whether an IPv4-looking string is syntactically valid
// and inside a private/link-local range (10/8, 172.16/12, 192.168/16,
// 169.254/16). Public addresses and version-like tuples are left alone.
func isPrivateIPv4(value string) bool {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return false
	}
	octets := [4]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
		octets[i] = n
	}
	switch {
	case octets[0] == 10:
		return true
	case octets[0] == 172 && octets[1] >= 16 && octets[1] <= 31:
		return true
	case octets[0] == 192 && octets[1] == 168:
		return true
	case octets[0] == 169 && octets[1] == 254:
		return true
	default:
		return false
	}
}
