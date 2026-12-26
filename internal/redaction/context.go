package redaction

import (
	"regexp"
	"strings"
	"unicode"
)

// Tier 2 — context keywords. These rules recognise a sensitive label
// (password, token, api key, username, host, ...) next to a value and redact
// the value only, keeping the label so review signal survives.

// phraseValuePattern matches a quoted (double, single, backtick) or unquoted
// value at the end of a phrase. It has four capture groups.
const phraseValuePattern = `(?:\x60([^\x60\r\n]+)\x60|"([^"\r\n]+)"|'([^'\r\n]+)'|([^\s"'\x60()\[\]{}<>]+))`

var (
	reEnvAssignment     = regexp.MustCompile(`\b([A-Z][A-Z0-9_]{2,})[ \t]*=[ \t]*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|([^\s"'\r\n]+))`)
	reGeneralAssignment = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]*)[ \t]*(?::|=)[ \t]*(?:"([^"\r\n]*)"|'([^'\r\n]*)'|([^\s"'\x60\r\n\)\]\}]+))`)
	reJSONPair          = regexp.MustCompile(`"([A-Za-z0-9_.-]+)"[ \t]*:[ \t]*"((?:[^"\\\r\n]|\\.)*)"`)
	reQueryParam        = regexp.MustCompile(`(?i)([?&]([A-Za-z0-9_.-]+)[ \t]*=)([^&\s'"#\r\n]+)`)
	reAuthHeader        = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|x-api-key|x-auth-token|x-access-token|x-api-token|x-secret|cookie|set-cookie)[ \t]*:[ \t]*([^\r\n"']+)`)

	rePhrasePassword = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(password|passwd|passphrase|pwd)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseAPIKey   = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(api[ \t-]*key|apikey|access[ \t-]*key|secret[ \t-]*key)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseToken    = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(bearer[ \t-]*token|auth[ \t-]*token|access[ \t-]*token|refresh[ \t-]*token|session[ \t-]*token|token)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseSecret   = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(client[ \t-]*secret|secret)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhrasePrivKey  = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(private[ \t-]*key)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseCred     = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(credentials?)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseUsername = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(username|user[ \t-]*name|login)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
	rePhraseHostname = regexp.MustCompile(`(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(hostname|host|server)[ \t]*(?:is|was|are|:)[ \t]*` + phraseValuePattern)
)

// Context-rule priorities inside tier 2. Higher wins on overlap.
const (
	prioHeader        = 100
	prioQueryParam    = 95
	prioJSONPair      = 90
	prioPhrase        = 80
	prioEnvAssignment = 75
	prioAssignment    = 70
)

func collectContextKeywords(text string, out *[]span) {
	emitValue := func(loc []int, groups []int, typ Type, priority int) {
		value, start, end, ok := pickValue(text, loc, groups)
		if !ok || strings.TrimSpace(value) == "" || containsPlaceholder(value) {
			return
		}
		*out = append(*out, span{start, end, typ, tierContext, priority})
	}

	// Authorization / API-key / cookie headers: redact the value after the
	// colon (the scheme word and header name survive). When a known-format
	// match sits inside the value (Bearer/Basic/JWT/provider key), the tier-1
	// span wins and this span is dropped as overlapping.
	for _, loc := range reAuthHeader.FindAllStringSubmatchIndex(text, -1) {
		header := strings.ToLower(text[loc[2]:loc[3]])
		typ := headerType(header)
		value, start, end, ok := pickValue(text, loc, []int{2})
		if !ok || containsPlaceholder(value) {
			continue
		}
		// Trim trailing horizontal whitespace from the value span.
		for end > start && (text[end-1] == ' ' || text[end-1] == '\t') {
			end--
		}
		if end <= start || strings.TrimSpace(text[start:end]) == "" {
			continue
		}
		*out = append(*out, span{start, end, typ, tierContext, prioHeader})
	}

	// Query-string parameters: ?api_key=... keeps the parameter name and
	// redacts only the value.
	for _, loc := range reQueryParam.FindAllStringSubmatchIndex(text, -1) {
		name := text[loc[4]:loc[5]]
		typ, ok := classifyKey(name, false)
		if !ok {
			continue
		}
		emitValue(loc, []int{3}, typ, prioQueryParam)
	}

	// JSON string pairs: "password": "..." keeps the key and redacts the
	// value inside the quotes.
	for _, loc := range reJSONPair.FindAllStringSubmatchIndex(text, -1) {
		key := text[loc[2]:loc[3]]
		typ, ok := classifyKey(key, false)
		if !ok {
			continue
		}
		emitValue(loc, []int{2}, typ, prioJSONPair)
	}

	// Natural-language phrases: "the password is ...", "my token is ...".
	addPhraseMatches(text, rePhrasePassword, func(string) (Type, bool) { return TypePassword, true }, out)
	addPhraseMatches(text, rePhraseAPIKey, func(string) (Type, bool) { return TypeAPIKey, true }, out)
	addPhraseMatches(text, rePhraseToken, func(string) (Type, bool) { return TypeToken, true }, out)
	addPhraseMatches(text, rePhraseSecret, func(string) (Type, bool) { return TypeSecret, true }, out)
	addPhraseMatches(text, rePhrasePrivKey, func(string) (Type, bool) { return TypePrivateKey, true }, out)
	addPhraseMatches(text, rePhraseCred, func(string) (Type, bool) { return TypeCredential, true }, out)
	addPhraseMatches(text, rePhraseUsername, func(string) (Type, bool) { return TypeUsername, true }, out)
	addPhraseMatches(text, rePhraseHostname, func(keyword string) (Type, bool) {
		return TypeHostname, true
	}, out)

	// Uppercase .env / shell export assignments: KEY=value (value only; quotes
	// stay). Bare PWD is a working directory, not a password, and is skipped.
	for _, loc := range reEnvAssignment.FindAllStringSubmatchIndex(text, -1) {
		key := text[loc[2]:loc[3]]
		typ, ok := classifyKey(key, true)
		if !ok {
			continue
		}
		emitValue(loc, []int{2, 3, 4}, typ, prioEnvAssignment)
	}

	// General key/value assignments: YAML, config files, code constants and
	// lowercase env names (db_password=..., password: ..., "api_key"=...).
	// All-uppercase env-style keys are left to the rule above.
	for _, loc := range reGeneralAssignment.FindAllStringSubmatchIndex(text, -1) {
		key := text[loc[2]:loc[3]]
		if isEnvStyleKey(key) {
			continue
		}
		typ, ok := classifyKey(key, false)
		if !ok {
			continue
		}
		emitValue(loc, []int{2, 3, 4}, typ, prioAssignment)
	}
}

func addPhraseMatches(text string, re *regexp.Regexp, resolve func(string) (Type, bool), out *[]span) {
	for _, loc := range re.FindAllStringSubmatchIndex(text, -1) {
		keyword := text[loc[2]:loc[3]]
		typ, ok := resolve(keyword)
		if !ok {
			continue
		}
		value, start, end, found := pickValue(text, loc, []int{2, 3, 4, 5})
		if !found || strings.TrimSpace(value) == "" || containsPlaceholder(value) {
			continue
		}
		if typ == TypeHostname && !looksLikeHostnameValue(value) {
			continue
		}
		// Trailing sentence punctuation is not part of the phrase's value.
		for end > start && strings.ContainsRune(".,;:!?", rune(text[end-1])) {
			end--
		}
		if end <= start {
			continue
		}
		*out = append(*out, span{start, end, typ, tierContext, prioPhrase})
	}
}

// pickValue returns the first matched capture group among groups (1-based
// regex group numbers) together with its byte span.
func pickValue(text string, loc []int, groups []int) (value string, start, end int, ok bool) {
	for _, g := range groups {
		idx := 2 * g
		if idx+1 >= len(loc) || loc[idx] < 0 || loc[idx+1] <= loc[idx] {
			continue
		}
		return text[loc[idx]:loc[idx+1]], loc[idx], loc[idx+1], true
	}
	return "", 0, 0, false
}

func headerType(header string) Type {
	switch header {
	case "x-api-key":
		return TypeAPIKey
	case "x-secret":
		return TypeSecret
	default:
		// authorization / proxy-authorization / cookie / set-cookie /
		// x-auth-token / x-access-token / x-api-token
		return TypeToken
	}
}

// looksLikeHostnameValue keeps natural-language "host is ..." phrases from
// redacting ordinary words ("the server is running") while accepting host
// names and addresses (db01, db-01.staging, db.corp.internal, 10.0.0.1).
func looksLikeHostnameValue(value string) bool {
	if strings.ContainsAny(value, ".:-") {
		return true
	}
	for i := 0; i < len(value); i++ {
		if value[i] >= '0' && value[i] <= '9' {
			return true
		}
	}
	return false
}

// isEnvStyleKey reports whether key looks like an uppercase environment
// variable name (API_KEY, DB_HOST, PWD).
func isEnvStyleKey(key string) bool {
	if len(key) < 3 {
		return false
	}
	first := key[0]
	if first < 'A' || first > 'Z' {
		return false
	}
	for i := 1; i < len(key); i++ {
		c := key[i]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

// splitKeyTokens splits a label into lowercase word tokens on separators and
// camelCase boundaries, so DB_PASSWORD, dbPassword, api-key and _authToken all
// tokenise sensibly.
func splitKeyTokens(key string) []string {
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
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && i > 0 && unicode.IsLower(runes[i-1]):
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

// classifyKey maps a label (env var name, config key, JSON key, header-ish
// name) to a placeholder type when it reads as sensitive. skipBarePWD is set
// for env-style keys because a bare PWD variable is the shell working
// directory.
func classifyKey(key string, skipBarePWD bool) (Type, bool) {
	tokens := splitKeyTokens(key)
	if len(tokens) == 0 {
		return "", false
	}
	has := func(want ...string) bool {
		for _, t := range tokens {
			for _, w := range want {
				if t == w {
					return true
				}
			}
		}
		return false
	}
	hasPair := func(a, b string) bool {
		for i := 0; i+1 < len(tokens); i++ {
			if tokens[i] == a && tokens[i+1] == b {
				return true
			}
		}
		return false
	}
	hasPassword := has("password", "passwd", "passphrase", "pass") ||
		(has("pwd") && !(skipBarePWD && len(tokens) == 1))

	switch {
	case hasPassword:
		return TypePassword, true
	case hasPair("private", "key"):
		return TypePrivateKey, true
	case has("secret", "secrets"):
		return TypeSecret, true
	case hasPair("api", "key") || hasPair("access", "key") || has("apikey", "accesskey"):
		return TypeAPIKey, true
	case has("credential", "credentials"):
		return TypeCredential, true
	case has("token", "tokens", "session", "cookie", "auth"):
		return TypeToken, true
	case has("username") || hasPair("user", "name") || has("user", "users", "login"):
		return TypeUsername, true
	case has("hostname") || has("host", "hosts"):
		return TypeHostname, true
	default:
		return "", false
	}
}
