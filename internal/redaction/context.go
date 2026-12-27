package redaction

import (
	"regexp"
	"strings"
	"unicode"
)

// Tier 2 — context keywords. These rules recognise a sensitive label
// (password, token, api key, username, host, ...) next to a value and redact
// the value only, keeping the label so review signal survives.

// phraseConnector matches the text between a keyword and its value:
//
//	keyword is X / keyword is: X / keyword is : X / keyword: X
//	keyword is = X / keyword: is X
//	keyword for <label> is X / keyword to <label> is X / keyword for <label>: X
//	keyword for <label> = X / keyword to <label> = X
//	keyword (for <label>): X / keyword (for <label>) is X / keyword (to <label>) = X
//
// Existing placeholders are masked as atomic label atoms in the phrase-match
// view so a connector never matches a ':' inside "[REDACTED:<type>]" and
// bracket/nested label matching never splits a placeholder; a malformed
// unclosed "[REDACTED:" literal is also masked to the end of its line and left
// untouched. A "for/to <label>" label that ends in an existing placeholder
// with no trailing connector preserves the placeholder; raw tokens immediately
// after the placeholder boundary are redacted recall-first (stopping at prose
// stopwords/punctuation). Square-bracket labels ("[<label>]"), including nested
// and unclosed brackets, are accepted as labels too. Labels are line-scoped; a
// connector that ends a line may take its value from the next non-empty line,
// while wrapped continuation lines beyond that are handled independently, not
// joined to the value.
const (
	phraseIsPart       = `(?:is|was|are)\b[ \t]*(?:[:=][ \t]*){0,2}`
	phraseColonPart    = `:[ \t]*(?:(?:is|was|are)\b[ \t]*)?(?:[:=][ \t]*){0,2}`
	phraseEqualsPart   = `=[ \t]*`
	phrasePlaceholder  = `\[REDACTED:[^\]\r\n]+\]`
	phraseBracketLabel = `\[[^\[\]\r\n]+\]`
	phraseLabelAtom    = `(?:` + phrasePlaceholder + `|` + phraseBracketLabel + `|[^\[\]\r\n]|\[|\])`
	phraseLabelPart    = `(?:` + phraseLabelAtom + `)+?`
	phraseLabelConn    = `(?:[ \t]+` + phraseIsPart + `|[ \t]*` + phraseColonPart + `|[ \t]*` + phraseEqualsPart + `)`
	phraseParenLabel   = `[ \t]*\([ \t]*(?:for|to)[ \t]+` + phraseLabelPart + `\)` + phraseLabelConn
	phraseConnector    = `(?:[ \t]*(?:` + phraseIsPart + `|` + phraseColonPart + `)|[ \t]+(?:for|to)[ \t]+` + phraseLabelPart + phraseLabelConn + `|` + phraseParenLabel + `)`

	// phrasePlaceholderMask marks the bytes of an existing placeholder in the
	// phrase-match view so connectors never see a ':' inside "[REDACTED:<type>]".
	phrasePlaceholderMask = '~'
	phraseMaskedLabelPart = `[^~:=\r\n]*?`
	phraseMaskedTailConn  = `(~+)\]?[ \t]+`
)

// phraseRegexes builds the primary phrase matcher and a companion matcher for
// a "for/to <label>" phrase whose label ends in an existing placeholder with
// no trailing connector, so an adjacent raw value is still redacted.
func phraseRegexes(keywords string) (phrase, placeholderTail *regexp.Regexp) {
	prefix := `(?i)\b(?:the[ \t]+|my[ \t]+|our[ \t]+|your[ \t]+)?(?:` + keywords + `)`
	phrase = regexp.MustCompile(prefix + phraseConnector)
	placeholderTail = regexp.MustCompile(prefix + `[ \t]+(?:for|to)[ \t]+` + phraseMaskedLabelPart + phraseMaskedTailConn)
	return phrase, placeholderTail
}

var (
	rePhrasePassword, rePhrasePasswordTail = phraseRegexes(`password|passwd|passphrase|passcode|pwd`)
	rePhraseAPIKey, rePhraseAPIKeyTail     = phraseRegexes(`api[ \t-]*key|apikey|access[ \t-]*key|secret[ \t-]*key`)
	rePhraseToken, rePhraseTokenTail       = phraseRegexes(`bearer[ \t-]*token|auth[ \t-]*token|access[ \t-]*token|refresh[ \t-]*token|session[ \t-]*token|token`)
	rePhraseSecret, rePhraseSecretTail     = phraseRegexes(`client[ \t-]*secret|secret`)
	rePhrasePrivKey, rePhrasePrivKeyTail   = phraseRegexes(`private[ \t-]*key`)
	rePhraseCred, rePhraseCredTail         = phraseRegexes(`credentials?`)
	rePhraseUsername, rePhraseUsernameTail = phraseRegexes(`username|user[ \t-]*name|user[ \t-]*id|uid|user|login`)
	rePhraseHostname, rePhraseHostnameTail = phraseRegexes(`hostname|host[ \t-]*name|server[ \t-]*name|host|server`)

	rePhraseLogInAs         = regexp.MustCompile(`(?i)\b(?:log[ \t]*in|login|sign[ \t]*in|signin)[ \t]+as(?:[ \t]*:[ \t]*|[ \t]+)`)
	reSQLPasswordPrefix     = regexp.MustCompile(`(?i)\b(?:password|passwd)[ \t]+`)
	reSQLIdentifiedByPrefix = regexp.MustCompile(`(?i)\bidentified[ \t]+by[ \t]+`)

	reAuthHeader       = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|x-api-key|x-auth-token|x-access-token|x-api-token|x-secret|cookie|set-cookie)[ \t]*:[ \t]*([^\r\n"']+)`)
	reQueryParam       = regexp.MustCompile(`(?i)([?&]([A-Za-z0-9_.-]+)[ \t]*=)([^&\s'"#\r\n]+)`)
	reJSONPair         = regexp.MustCompile(`"([^"\r\n]+)"[ \t]*:[ \t]*"((?:[^"\\\r\n]|\\.)*)"`)
	reJSONUnclosedPair = regexp.MustCompile(`"([^"\r\n]+)"[ \t]*:[ \t]*"([^"\r\n]*)`)
	reJSONNumber       = regexp.MustCompile(`"([^"\r\n]+)"[ \t]*:[ \t]*(-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?)`)
	reAssignmentHead   = regexp.MustCompile(`(?i)(?:\b([A-Za-z_][A-Za-z0-9_.-]*|user[ \t]+id|user[ \t]+name)|"([^"\r\n]+)"|'([^'\r\n]+)')[ \t]*(===|!==|==|!=|:[ \t]*=|->|=>|:|=)[ \t]*`)

	reSshpassFlag     = regexp.MustCompile(`(?i)\bsshpass\b[^\r\n]*?[ \t]-p[ \t]*=?[ \t]*`)
	reMySQLFlag       = regexp.MustCompile(`(?i)\b(?:mysql(?:dump|admin)?|mariadb)\b[^\r\n]*?[ \t]-p[ \t]*=?[ \t]*`)
	reDockerLoginFlag = regexp.MustCompile(`(?i)\bdocker[ \t]+login\b[^\r\n]*?[ \t](?:-p[ \t]*=?[ \t]*|--password(?:[ \t]*=[ \t]*|[ \t]+))`)
	reNpmAuthTokenSet = regexp.MustCompile(`(?i)\bnpm[ \t]+(?:config[ \t]+)?set\b[^\r\n]*?:_authToken[ \t]*(?:=[ \t]*)?`)
	reKeytoolPassFlag = regexp.MustCompile(`(?i)(?:^|[ \t])(?:-storepass|-keypass)(?:[ \t]*=[ \t]*|[ \t]+)`)
	reRedisAuthFlag   = regexp.MustCompile(`(?i)\bredis-cli\b[^\r\n]*?[ \t](?:-a[ \t]+|--pass(?:[ \t]*=[ \t]*|[ \t]+))`)

	// Space-separated env/CLI assignment forms: Dockerfile ENV, Windows setx,
	// PowerShell set / Set-Variable, aws configure set, gh secret set --body,
	// npm config set.
	reDockerfileENV    = regexp.MustCompile(`(?i)\bENV[ \t]+`)
	reSetxSpace        = regexp.MustCompile(`(?i)\bsetx[ \t]+`)
	reSetSpace         = regexp.MustCompile(`(?i)\bset[ \t]+`)
	reSetVariableCmd   = regexp.MustCompile(`(?i)\bset-variable\b`)
	reSetVariableName  = regexp.MustCompile(`(?i)(?:^|[ \t])-name[ \t]+["']?([A-Za-z_][A-Za-z0-9_.-]*)`)
	reSetVariableValue = regexp.MustCompile(`(?i)(?:^|[ \t])-value(?:[ \t]*=[ \t]*|[ \t]+)`)
	reAwsWord          = regexp.MustCompile(`(?i)\baws\b`)
	reGHWord           = regexp.MustCompile(`(?i)\bgh\b`)
	reGHSecretBody     = regexp.MustCompile(`(?i)(?:^|[ \t])(?:--body(?:[ \t]*=[ \t]*|[ \t]+)|-b(?:[ \t]*=[ \t]*|[ \t]+))`)
	reNpmConfigSet     = regexp.MustCompile(`(?i)\bnpm[ \t]+(?:config[ \t]+)?set[ \t]+`)
	reCLIOptionToken   = regexp.MustCompile(`^-[A-Za-z0-9][A-Za-z0-9_-]*`)

	reNameField  = regexp.MustCompile(`(?i)(?:^|[\s\-])name[ \t]*:[ \t]*("[^"\r\n]*"|'[^'\r\n]*'|[^\r\n#]+)`)
	reValueField = regexp.MustCompile(`(?i)\bvalue[ \t]*:[ \t]*`)

	reNaturalPhraseConnector = regexp.MustCompile(`(?i)\b(?:is|was|are|for|to)\b`)
)

// Context-rule priorities inside tier 2. Higher wins on overlap.
const (
	prioHeader        = 100
	prioQueryParam    = 95
	prioJSONPair      = 90
	prioXML           = 88
	prioSQL           = 86
	prioCommandFlag   = 85
	prioNameValue     = 85
	prioPhrase        = 80
	prioEnvAssignment = 75
	prioAssignment    = 70
)

func collectContextKeywords(text string, out *[]span) {
	// Authorization / API-key / cookie headers: redact the value after the
	// colon (the scheme word and header name survive). When a known-format
	// match sits inside the value (Bearer/Basic/JWT/provider key), the tier-1
	// span wins and this span is dropped as overlapping. Existing placeholders
	// are preserved while raw text before/after them is redacted.
	for _, loc := range reAuthHeader.FindAllStringSubmatchIndex(text, -1) {
		header := strings.ToLower(text[loc[2]:loc[3]])
		typ := headerType(header)
		_, start, end, ok := pickValue(text, loc, []int{2})
		if !ok {
			continue
		}
		emitPlaceholderAwareSegments(text, start, end, typ, prioHeader, out, func(seg string) bool {
			return !isAuthSchemeWord(strings.TrimRight(seg, " \t["))
		})
	}

	// Query-string parameters: ?api_key=... keeps the parameter name and
	// redacts only the value.
	for _, loc := range reQueryParam.FindAllStringSubmatchIndex(text, -1) {
		name := text[loc[4]:loc[5]]
		typ, ok := classifyKey(name, false)
		if !ok {
			continue
		}
		emitValue(text, loc, []int{3}, typ, prioQueryParam, out)
	}

	// JSON string pairs (including escaped quotes): "password": "..." keeps
	// the key and redacts the value inside the quotes.
	for _, loc := range reJSONPair.FindAllStringSubmatchIndex(text, -1) {
		key := text[loc[2]:loc[3]]
		typ, ok := classifyKey(key, isEnvStyleKey(key))
		if !ok {
			continue
		}
		emitValue(text, loc, []int{2}, typ, prioJSONPair, out)
	}

	// Numeric JSON values for sensitive keys: "password": 12345.
	for _, loc := range reJSONNumber.FindAllStringSubmatchIndex(text, -1) {
		key := text[loc[2]:loc[3]]
		typ, ok := classifyKey(key, isEnvStyleKey(key))
		if !ok {
			continue
		}
		emitValue(text, loc, []int{2}, typ, prioJSONPair, out)
	}

	// Unclosed JSON string values: {"password": "raw-to-line-end. The string
	// value has no closing quote before the line break; fall back to
	// redacting the line-end remainder instead of dropping the pair.
	for _, loc := range reJSONUnclosedPair.FindAllStringSubmatchIndex(text, -1) {
		if loc[5] < len(text) && text[loc[5]] == '"' {
			// Closed pair: owned by reJSONPair above.
			continue
		}
		key := text[loc[2]:loc[3]]
		typ, ok := classifyKey(key, isEnvStyleKey(key))
		if !ok {
			continue
		}
		emitValue(text, loc, []int{2}, typ, prioJSONPair, out)
	}

	// Simple XML elements: <password>...</password>. Opening and closing tag
	// names must match; the element content (including multi-line content and
	// CDATA sections) is redacted with the tag's type.
	collectXMLElements(text, out)

	// Natural-language / connector phrases.
	addPhraseMatches(text, rePhrasePassword, rePhrasePasswordTail, TypePassword, out)
	addPhraseMatches(text, rePhraseAPIKey, rePhraseAPIKeyTail, TypeAPIKey, out)
	addPhraseMatches(text, rePhraseToken, rePhraseTokenTail, TypeToken, out)
	addPhraseMatches(text, rePhraseSecret, rePhraseSecretTail, TypeSecret, out)
	addPhraseMatches(text, rePhrasePrivKey, rePhrasePrivKeyTail, TypePrivateKey, out)
	addPhraseMatches(text, rePhraseCred, rePhraseCredTail, TypeCredential, out)
	addPhraseMatches(text, rePhraseUsername, rePhraseUsernameTail, TypeUsername, out)
	addPhraseMatches(text, rePhraseHostname, rePhraseHostnameTail, TypeHostname, out)
	addPhraseMatches(text, rePhraseLogInAs, nil, TypeUsername, out)

	// SQL password clauses: PASSWORD '<value>' and IDENTIFIED BY "<value>".
	for _, loc := range reSQLPasswordPrefix.FindAllStringIndex(text, -1) {
		pos := loc[1]
		if pos >= len(text) || (text[pos] != '\'' && text[pos] != '"') {
			continue
		}
		start, end, _, ok := scanQuotedValue(text, pos, len(text))
		if !ok || end <= start {
			continue
		}
		emitPlaceholderAwareSegments(text, start, end, TypePassword, prioSQL, out, nil)
	}
	for _, loc := range reSQLIdentifiedByPrefix.FindAllStringIndex(text, -1) {
		start, end, _, ok := scanPhraseValue(text, loc[1], false, true)
		if !ok || end <= start {
			continue
		}
		emitPlaceholderAwareSegments(text, start, end, TypePassword, prioSQL, out, nil)
	}

	// Command-line password/token flags.
	addFlagMatches(text, reSshpassFlag, TypePassword, false, out)
	addFlagMatches(text, reMySQLFlag, TypePassword, false, out)
	addFlagMatches(text, reDockerLoginFlag, TypePassword, false, out)
	addFlagMatches(text, reNpmAuthTokenSet, TypeToken, true, out)
	addFlagMatches(text, reKeytoolPassFlag, TypePassword, false, out)
	addFlagMatches(text, reRedisAuthFlag, TypePassword, false, out)

	// YAML name/value split items: "name: DB_PASSWORD" / "value: <value>".
	collectNameValuePairs(text, out)

	// Space-separated env/CLI assignment forms (Dockerfile ENV, setx, set,
	// Set-Variable, aws configure set, gh secret set --body).
	collectSpaceSeparatedAssignments(text, out)

	// Key/value assignments (env, YAML, JSON-ish, code, Go :=, arrows, SQL
	// boundary newline/block scalars).
	collectAssignments(text, out)
}

func emitValue(text string, loc []int, groups []int, typ Type, priority int, out *[]span) {
	_, start, end, ok := pickValue(text, loc, groups)
	if !ok {
		return
	}
	emitPlaceholderAwareSegments(text, start, end, typ, priority, out, nil)
}

// phraseTypeAllowsMultiWord reports whether an unquoted phrase value may be a
// multi-word passphrase. Recall-first: for these core secret phrases the value
// runs to the end of the clause/line, not just the first word.
func phraseTypeAllowsMultiWord(typ Type) bool {
	switch typ {
	case TypePassword, TypeSecret, TypeToken, TypeCredential, TypeAPIKey, TypePrivateKey:
		return true
	}
	return false
}

func addPhraseMatches(text string, re, placeholderTail *regexp.Regexp, typ Type, out *[]span) {
	multiWord := phraseTypeAllowsMultiWord(typ)
	masked, placeholderSpans := maskPlaceholdersForPhrases(text)
	for _, loc := range re.FindAllStringIndex(masked, -1) {
		matched := text[loc[0]:loc[1]]
		naturalPhrase := reNaturalPhraseConnector.FindStringIndex(matched) != nil
		// Skip compound identifier/header segments such as "X-API-Key:" or
		// "DB_Password:" (connector colon/equals without a natural-language
		// connector word), but still redact natural hyphenated phrases like
		// "db-password is ..." or "x-api-key for <label> is ...".
		if loc[0] > 0 {
			prev := text[loc[0]-1]
			if prev == '-' || prev == '_' || isWordByte(prev) {
				if !naturalPhrase {
					continue
				}
			}
		}
		start, end, _, ok := scanPhraseValue(text, loc[1], multiWord, naturalPhrase)
		if !ok {
			continue
		}
		emitPhraseValueSpans(text, start, end, typ, out)
	}
	if placeholderTail == nil {
		return
	}
	// A "for/to <label>" phrase whose label ends in an existing placeholder and
	// has no trailing connector: never split the placeholder; if a raw token
	// run follows the placeholder boundary, redact it recall-first.
	for _, loc := range placeholderTail.FindAllStringSubmatchIndex(masked, -1) {
		phStart, phEnd := loc[2], loc[3]
		origEnd, ok := placeholderSpans[phStart]
		if !ok || origEnd != phEnd {
			continue
		}
		if startsPhraseConnector(text, loc[1]) {
			continue
		}
		pEnd := origEnd
		if pEnd < len(text) && text[pEnd] == ']' {
			// Balanced "[[" wrapper around the placeholder.
			pEnd++
		}
		lineEnd := lineEndIndex(text, pEnd)
		if loc[1] > lineEnd {
			continue
		}
		runEnd := extendPlaceholderRunWithNextToken(text, pEnd, lineEnd)
		if runEnd > pEnd {
			emitPhraseValueSpans(text, pEnd, runEnd, typ, out)
		}
	}
}

// maskPlaceholdersForPhrases returns a same-length view of text with every
// placeholder token replaced by phrasePlaceholderMask bytes, plus the map from
// each masked span start to its original end. Existing placeholders then
// behave as atomic label text: no connector can match a ':' inside
// "[REDACTED:<type>]" and bracket/nested label matching cannot split one.
// Unclosed "[REDACTED:" literals are masked to the end of their line so they
// stay untouched instead of being torn apart.
func maskPlaceholdersForPhrases(text string) (string, map[int]int) {
	if !strings.Contains(text, "[REDACTED:") {
		return text, nil
	}
	var b strings.Builder
	b.Grow(len(text))
	spans := map[int]int{}
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "[REDACTED:") {
			cle := lineEndIndex(text, i)
			end := cle
			if rel := strings.IndexByte(text[i:cle], ']'); rel >= 0 {
				end = i + rel + 1
			}
			for j := i; j < end; j++ {
				b.WriteByte(byte(phrasePlaceholderMask))
			}
			spans[i] = end
			i = end
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String(), spans
}

// startsPhraseConnector reports whether text at pos begins a phrase connector
// word/character (is/was/are, ':' or '='), in which case the main phrase
// matcher already owns the value.
func startsPhraseConnector(text string, pos int) bool {
	pos = skipHSpace(text, pos)
	if pos >= len(text) {
		return true
	}
	if text[pos] == ':' || text[pos] == '=' {
		return true
	}
	for _, word := range []string{"is", "was", "are"} {
		if pos+len(word) <= len(text) && strings.EqualFold(text[pos:pos+len(word)], word) {
			after := pos + len(word)
			if after >= len(text) || !isWordByte(text[after]) {
				return true
			}
		}
	}
	return false
}

// emitPhraseValueSpans redacts a phrase value while preserving existing
// placeholders inside it. Both raw text before the first placeholder and raw
// text after a placeholder are redacted; the placeholder tokens themselves
// survive untouched. After the first pass only placeholders/punctuation/space
// remain, so a second pass emits nothing (idempotent).
func emitPhraseValueSpans(text string, start, end int, typ Type, out *[]span) {
	hasPlaceholder := strings.Contains(text[start:end], "[REDACTED:")
	validate := func(seg string) bool {
		if typ == TypeHostname {
			if looksLikeHostnameValue(seg) {
				return true
			}
			// Recall-first at the placeholder boundary: bare alphabetic tokens
			// adjacent to an existing placeholder are redacted rather than
			// exempted just because they have no dot/digit/dash shape.
			return hasPlaceholder && areBareHostnameTokens(seg)
		}
		return true
	}
	emitPlaceholderAwareSegments(text, start, end, typ, prioPhrase, out, validate)
}

func isBareHostnameToken(seg string) bool {
	if seg == "" || isPhraseProseTailStopword(seg) {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

func areBareHostnameTokens(seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if !isBareHostnameToken(f) {
			return false
		}
	}
	return true
}

// emitPlaceholderAwareSegments redacts raw text in text[start:end] while
// leaving existing [REDACTED:<type>] placeholders untouched. If the span has
// no placeholder, the whole trimmed span is emitted. If it has placeholders,
// each raw segment before/between/after them is trimmed and emitted separately
// so a raw value next to an already-redacted placeholder never survives and a
// second pass emits nothing.
func emitPlaceholderAwareSegments(text string, start, end int, typ Type, priority int, out *[]span, validate func(string) bool) {
	if start < 0 {
		start = 0
	}
	if end > len(text) {
		end = len(text)
	}
	if start >= end {
		return
	}
	pos := start
	for pos < end {
		if pEnd, ok := placeholderEndWithin(text, pos, end); ok {
			pos = pEnd
			continue
		}
		// A balanced square-bracket wrapper around an existing placeholder
		// ("[[REDACTED:<type>]]") is kept intact: the wrapper brackets are not
		// raw value text.
		if text[pos] == '[' {
			if pEnd, ok := placeholderEndWithin(text, pos+1, end); ok {
				if pEnd < end && text[pEnd] == ']' {
					pEnd++
				}
				pos = pEnd
				continue
			}
		}
		rel := strings.Index(text[pos:end], "[REDACTED:")
		if rel < 0 {
			emitTrimmedSegment(text, pos, end, typ, priority, out, validate)
			return
		}
		phStart := pos + rel
		emitTrimmedSegment(text, pos, phStart, typ, priority, out, validate)
		pEnd, ok := placeholderEndWithin(text, phStart, end)
		if !ok {
			// Malformed/unclosed placeholder: leave the rest untouched rather
			// than risk corrupting a placeholder token.
			return
		}
		pos = pEnd
		if pos > start && text[pos-1] == ']' && pos < end && text[pos] == ']' {
			// Closing bracket of a balanced "[[" wrapper after a placeholder.
			pos++
		}
	}
}

func emitTrimmedSegment(text string, start, end int, typ Type, priority int, out *[]span, validate func(string) bool) {
	for start < end && isPlaceholderTrimSpace(text[start]) {
		start++
	}
	for end > start && strings.ContainsRune(" \t\r\n.,;:!?", rune(text[end-1])) {
		end--
	}
	if end <= start {
		return
	}
	seg := text[start:end]
	if strings.Contains(seg, "[REDACTED:") {
		return
	}
	if validate != nil && !validate(seg) {
		return
	}
	*out = append(*out, span{start, end, typ, tierContext, priority})
}

func isPlaceholderTrimSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// placeholderEndWithin reports whether text[pos:bound] starts with one of our
// placeholders and returns the index just past its closing ']'.
func placeholderEndWithin(text string, pos, bound int) (int, bool) {
	if pos < 0 || pos >= bound || bound > len(text) {
		return 0, false
	}
	if !strings.HasPrefix(text[pos:bound], "[REDACTED:") {
		return 0, false
	}
	rel := strings.IndexByte(text[pos:bound], ']')
	if rel < 0 {
		return 0, false
	}
	return pos + rel + 1, true
}

func addFlagMatches(text string, re *regexp.Regexp, typ Type, allowLeadingHyphen bool, out *[]span) {
	for _, loc := range re.FindAllStringIndex(text, -1) {
		start, end, _, quoted, ok := scanFlagValue(text, loc[1])
		if !ok || end <= start {
			continue
		}
		value := text[start:end]
		if strings.TrimSpace(value) == "" {
			continue
		}
		if !allowLeadingHyphen && !quoted && strings.HasPrefix(value, "-") {
			continue
		}
		end = trimTrailingURLPunctuation(text, end)
		if end <= start {
			continue
		}
		emitPlaceholderAwareSegments(text, start, end, typ, prioCommandFlag, out, nil)
	}
}

// scanIdentifierToken reads an identifier-like key token starting at pos.
func scanIdentifierToken(text string, pos int) (start, end, next int, ok bool) {
	if pos >= len(text) {
		return 0, 0, pos, false
	}
	c := text[pos]
	if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
		return 0, 0, pos, false
	}
	i := pos + 1
	for i < len(text) {
		b := text[i]
		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '.' || b == '-' {
			i++
			continue
		}
		break
	}
	return pos, i, i, true
}

// scanSpaceAssignment parses "KEY value" after a command keyword at pos: the
// key token must be followed by horizontal whitespace and a same-line value;
// "KEY=value" (assignment delimiter) is left to the assignment rule.
func scanSpaceAssignment(text string, pos int) (keyStart, keyEnd, valuePos int, ok bool) {
	ks, ke, next, ok := scanIdentifierToken(text, pos)
	if !ok {
		return 0, 0, 0, false
	}
	vp := skipHSpace(text, next)
	if vp == next || vp >= len(text) || text[vp] == '\r' || text[vp] == '\n' || text[vp] == '=' {
		return 0, 0, 0, false
	}
	return ks, ke, vp, true
}

func emitSpaceSameLineValue(text string, valuePos int, typ Type, priority int, out *[]span) {
	if valuePos >= len(text) || text[valuePos] == '\r' || text[valuePos] == '\n' {
		return
	}
	start, end, _, ok := scanSameLineValue(text, valuePos)
	if !ok || end <= start {
		return
	}
	emitPlaceholderAwareSegments(text, start, end, typ, priority, out, nil)
}

func emitSpaceFlagValue(text string, valuePos int, typ Type, priority int, out *[]span) {
	start, end, _, _, ok := scanFlagValue(text, valuePos)
	if !ok || end <= start {
		return
	}
	emitPlaceholderAwareSegments(text, start, end, typ, priority, out, nil)
}

// collectSpaceSeparatedAssignments handles space-separated sensitive
// key=value forms that carry no '=' or ':' delimiter:
//
//	ENV DB_PASSWORD value            (Dockerfile)
//	setx DB_PASSWORD value           (Windows)
//	set DB_PASSWORD value            (PowerShell)
//	Set-Variable -Name DB_PASSWORD -Value value
//	aws configure set aws_secret_access_key value
//	gh secret set DB_PASSWORD --body value
//
// Keys are classified with the same sensitivity rules as assignments, so
// ordinary prose without a sensitive key is left untouched (recall-first).
func collectSpaceSeparatedAssignments(text string, out *[]span) {
	// Dockerfile ENV KEY value.
	for _, m := range reDockerfileENV.FindAllStringIndex(text, -1) {
		ks, ke, vp, ok := scanSpaceAssignment(text, m[1])
		if !ok {
			continue
		}
		key := text[ks:ke]
		typ, sensitive := classifyKey(key, isEnvStyleKey(key))
		if !sensitive {
			continue
		}
		emitSpaceSameLineValue(text, vp, typ, prioEnvAssignment, out)
	}

	// Windows setx [/M] [/S host] [/U user] [/P password] VAR value, including
	// quoted variable names.
	for _, m := range reSetxSpace.FindAllStringIndex(text, -1) {
		collectSetxAssignment(text, m[1], out)
	}

	// PowerShell set KEY value / set "KEY" value / set -Name KEY -Value value
	// (alias of Set-Variable). Skip "set" used as a subcommand of another tool
	// (aws configure set, gh secret set, npm config set, ...), which their own
	// rules handle.
	for _, m := range reSetSpace.FindAllStringIndex(text, -1) {
		if precededByCommandSubcommand(text, m[0]) {
			continue
		}
		lineEnd := lineEndIndex(text, m[1])
		segment := text[m[1]:lineEnd]
		trimmed := strings.TrimLeft(segment, " \t")
		lowerTrimmed := strings.ToLower(trimmed)
		if strings.HasPrefix(lowerTrimmed, "-name") || strings.HasPrefix(lowerTrimmed, "-value") {
			collectSetVariableFlags(text, m[1], lineEnd, out)
			continue
		}
		if len(trimmed) > 0 && (trimmed[0] == '"' || trimmed[0] == '\'') {
			qpos := m[1] + len(segment) - len(trimmed)
			s, e, next, qok := scanQuotedValue(text, qpos, lineEnd)
			if !qok || e <= s {
				continue
			}
			vp := skipHSpace(text, next)
			if vp == next || vp >= lineEnd {
				continue
			}
			typ, sensitive := classifyKey(text[s:e], isEnvStyleKey(text[s:e]))
			if !sensitive {
				continue
			}
			emitSpaceSameLineValue(text, vp, typ, prioEnvAssignment, out)
			continue
		}
		ks, ke, vp, ok := scanSpaceAssignment(text, m[1])
		if !ok {
			continue
		}
		key := text[ks:ke]
		typ, sensitive := classifyKey(key, isEnvStyleKey(key))
		if !sensitive {
			continue
		}
		emitSpaceSameLineValue(text, vp, typ, prioEnvAssignment, out)
	}

	// PowerShell Set-Variable -Name KEY -Value value (flags in either order).
	for _, m := range reSetVariableCmd.FindAllStringIndex(text, -1) {
		lineEnd := lineEndIndex(text, m[1])
		collectSetVariableFlags(text, m[1], lineEnd, out)
	}

	// aws configure set KEY value, with global/command options before or after
	// "set" (--profile, --region, ...).
	collectAwsConfigureSet(text, out)

	// gh secret set KEY --body value (also -b / --body=value), including
	// global flags before the subcommand.
	collectGHSecretSet(text, out)

	// npm config set KEY value (for example npm config set password <value>).
	collectNpmConfigSet(text, out)
}

// collectSetVariableFlags handles PowerShell Set-Variable and the `set` alias
// flag form: [-Name] KEY/-Value value flags in either order.
func collectSetVariableFlags(text string, segmentStart, lineEnd int, out *[]span) {
	segment := text[segmentStart:lineEnd]
	nl := reSetVariableName.FindStringSubmatchIndex(segment)
	if nl == nil {
		return
	}
	name := segment[nl[2]:nl[3]]
	typ, sensitive := classifyKey(name, isEnvStyleKey(name))
	if !sensitive {
		return
	}
	vl := reSetVariableValue.FindStringIndex(segment)
	if vl == nil {
		return
	}
	emitSpaceFlagValue(text, segmentStart+vl[1], typ, prioCommandFlag, out)
}

// collectSetxAssignment parses a Windows setx command: optional /M, /S host,
// /U user and /P password flags, a bare or quoted variable name, and a
// same-line value.
func collectSetxAssignment(text string, pos int, out *[]span) {
	lineEnd := lineEndIndex(text, pos)
	p := skipHSpace(text, pos)
	for p < lineEnd && text[p] == '/' {
		tokEnd := p
		for tokEnd < lineEnd && text[tokEnd] != ' ' && text[tokEnd] != '\t' {
			tokEnd++
		}
		flag := strings.ToLower(text[p:tokEnd])
		p = skipHSpace(text, tokEnd)
		switch flag {
		case "/m":
			// machine scope flag takes no argument
		case "/s", "/u", "/p":
			if p >= lineEnd {
				return
			}
			start, end, next, quoted, ok := scanFlagValue(text, p)
			if !ok || end <= start {
				return
			}
			value := text[start:end]
			switch flag {
			case "/p":
				emitPlaceholderAwareSegments(text, start, end, TypePassword, prioCommandFlag, out, nil)
			case "/u":
				emitPlaceholderAwareSegments(text, start, end, TypeUsername, prioCommandFlag, out, nil)
			case "/s":
				if quoted || looksLikeHostnameValue(value) {
					emitPlaceholderAwareSegments(text, start, end, TypeHostname, prioCommandFlag, out, nil)
				}
			}
			p = skipHSpace(text, next)
		default:
			// Unknown flag: skip the flag token and keep parsing.
		}
		if p == tokEnd {
			return
		}
	}
	if p >= lineEnd {
		return
	}
	var key string
	var after int
	if text[p] == '"' || text[p] == '\'' {
		s, e, next, ok := scanQuotedValue(text, p, lineEnd)
		if !ok || e <= s {
			return
		}
		key = text[s:e]
		after = next
	} else {
		ks, ke, next, ok := scanIdentifierToken(text, p)
		if !ok {
			return
		}
		key = text[ks:ke]
		after = next
	}
	vp := skipHSpace(text, after)
	if vp == after || vp >= lineEnd || text[vp] == '=' {
		return
	}
	typ, sensitive := classifyKey(key, isEnvStyleKey(key))
	if !sensitive {
		return
	}
	emitSpaceSameLineValue(text, vp, typ, prioEnvAssignment, out)
}

// skipCLIOptionToken advances past one command-line option token at pos and,
// when the option takes an argument, past its value token.
func skipCLIOptionToken(text string, pos, lineEnd int) int {
	pos = skipHSpace(text, pos)
	if pos >= lineEnd || text[pos] != '-' {
		return pos
	}
	end := pos
	for end < lineEnd && text[end] != ' ' && text[end] != '\t' {
		end++
	}
	tok := strings.ToLower(text[pos:end])
	if strings.Contains(tok, "=") || cliBooleanOptions[tok] {
		return end
	}
	nxt := skipHSpace(text, end)
	if nxt >= lineEnd || text[nxt] == '-' {
		return end
	}
	_, _, next, _, ok := scanFlagValue(text, nxt)
	if ok && next > nxt {
		return next
	}
	return end
}

var cliBooleanOptions = map[string]bool{
	"--debug": true, "-d": true, "--help": true, "-h": true, "--version": true,
	"--verbose": true, "--force": true, "--yes": true, "--no-verify-ssl": true,
	"--no-sign-request": true, "--no-paginate": true, "--no-cli-pager": true,
	"--cli-auto-prompt": true, "--no-cli-auto-prompt": true,
}

// skipCLIOptionsUntilWord skips option tokens (and their arguments) until the
// next non-option token, which is returned so the caller can compare it with
// the expected subcommand word.
func skipCLIOptionsUntilWord(text string, pos, lineEnd int) int {
	for {
		p := skipHSpace(text, pos)
		if p >= lineEnd {
			return lineEnd
		}
		if text[p] != '-' {
			return p
		}
		next := skipCLIOptionToken(text, p, lineEnd)
		if next <= p {
			return p
		}
		pos = next
	}
}

func tokenEndAt(text string, pos, lineEnd int) int {
	end := pos
	for end < lineEnd && text[end] != ' ' && text[end] != '\t' {
		end++
	}
	return end
}

func collectAwsConfigureSet(text string, out *[]span) {
	for _, m := range reAwsWord.FindAllStringIndex(text, -1) {
		p := skipCLIOptionsUntilWord(text, m[1], lineEndIndex(text, m[1]))
		lineEnd := lineEndIndex(text, p)
		if p >= lineEnd {
			continue
		}
		tokEnd := tokenEndAt(text, p, lineEnd)
		if !strings.EqualFold(text[p:tokEnd], "configure") {
			continue
		}
		p = skipCLIOptionsUntilWord(text, tokEnd, lineEnd)
		tokEnd = tokenEndAt(text, p, lineEnd)
		if p >= lineEnd || !strings.EqualFold(text[p:tokEnd], "set") {
			continue
		}
		p = skipCLIOptionsUntilWord(text, tokEnd, lineEnd)
		if p >= lineEnd || text[p] == '-' {
			continue
		}
		ks, ke, next, ok := scanIdentifierToken(text, p)
		if !ok {
			continue
		}
		vp := skipHSpace(text, next)
		if vp == next || vp >= lineEnd || text[vp] == '=' {
			continue
		}
		typ, sensitive := classifyKey(text[ks:ke], isEnvStyleKey(text[ks:ke]))
		if !sensitive {
			continue
		}
		emitSpaceFlagValue(text, vp, typ, prioCommandFlag, out)
	}
}

func collectGHSecretSet(text string, out *[]span) {
	for _, m := range reGHWord.FindAllStringIndex(text, -1) {
		lineEnd := lineEndIndex(text, m[1])
		p := skipCLIOptionsUntilWord(text, m[1], lineEnd)
		if p >= lineEnd {
			continue
		}
		tokEnd := tokenEndAt(text, p, lineEnd)
		if !strings.EqualFold(text[p:tokEnd], "secret") {
			continue
		}
		p = skipCLIOptionsUntilWord(text, tokEnd, lineEnd)
		tokEnd = tokenEndAt(text, p, lineEnd)
		if p >= lineEnd || !strings.EqualFold(text[p:tokEnd], "set") {
			continue
		}
		segmentStart := skipHSpace(text, tokEnd)
		segment := text[segmentStart:lineEnd]
		bl := reGHSecretBody.FindStringIndex(segment)
		if bl == nil {
			continue
		}
		name := firstCommandToken(segment)
		typ := TypeSecret
		if t, sensitive := classifyKey(name, isEnvStyleKey(name)); sensitive {
			typ = t
		}
		emitSpaceFlagValue(text, segmentStart+bl[1], typ, prioCommandFlag, out)
	}
}

func collectNpmConfigSet(text string, out *[]span) {
	for _, m := range reNpmConfigSet.FindAllStringIndex(text, -1) {
		lineEnd := lineEndIndex(text, m[1])
		p := skipCLIOptionsUntilWord(text, m[1], lineEnd)
		if p >= lineEnd || text[p] == '-' {
			continue
		}
		var key string
		var after int
		if text[p] == '"' || text[p] == '\'' {
			s, e, next, ok := scanQuotedValue(text, p, lineEnd)
			if !ok || e <= s {
				continue
			}
			key = text[s:e]
			after = next
		} else {
			end := tokenEndAt(text, p, lineEnd)
			if end <= p {
				continue
			}
			key = text[p:end]
			after = end
		}
		vp := skipHSpace(text, after)
		if vp == after || vp >= lineEnd {
			continue
		}
		typ, sensitive := classifyKey(key, isEnvStyleKey(key))
		if !sensitive {
			continue
		}
		emitSpaceFlagValue(text, vp, typ, prioCommandFlag, out)
	}
}

// precededByCommandSubcommand reports whether the word before pos (skipping
// horizontal whitespace) is a tool subcommand word such as configure/config/
// secret, so "set" there is not treated as the PowerShell set alias.
func precededByCommandSubcommand(text string, pos int) bool {
	i := pos
	for i > 0 && (text[i-1] == ' ' || text[i-1] == '\t') {
		i--
	}
	end := i
	for i > 0 && isWordByte(text[i-1]) {
		i--
	}
	if i == end {
		return false
	}
	switch strings.ToLower(text[i:end]) {
	case "configure", "config", "secret", "option":
		return true
	}
	return false
}

func firstCommandToken(segment string) string {
	i := skipHSpace(segment, 0)
	if i >= len(segment) {
		return ""
	}
	if segment[i] == '"' || segment[i] == '\'' {
		q := segment[i]
		j := i + 1
		for j < len(segment) && segment[j] != q {
			j++
		}
		return segment[i+1 : j]
	}
	j := i
	for j < len(segment) && segment[j] != ' ' && segment[j] != '\t' {
		j++
	}
	return segment[i:j]
}

// scanFlagValue parses a command-line flag's value starting at pos. Quoted
// values (including spaces, punctuation and escaped quotes) are returned as
// their interior span; unquoted values run to whitespace or a quote.
func scanFlagValue(text string, pos int) (start, end, next int, quoted, ok bool) {
	pos = skipHSpace(text, pos)
	if pos >= len(text) || text[pos] == '\r' || text[pos] == '\n' {
		return 0, 0, 0, false, false
	}
	if text[pos] == '"' || text[pos] == '\'' || text[pos] == '`' {
		s, e, n, qok := scanQuotedValue(text, pos, lineEndIndex(text, pos))
		if !qok {
			return 0, 0, 0, false, false
		}
		return s, e, n, true, true
	}
	i := pos
	for i < len(text) {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '"' || b == '\'' || b == '`' {
			break
		}
		i++
	}
	start, end = pos, i
	for end > start && strings.ContainsRune(".,;", rune(text[end-1])) {
		end--
	}
	if end <= start {
		return 0, 0, i, false, false
	}
	return start, end, i, false, true
}

// collectNameValuePairs handles YAML list items where a sensitive name is
// split from its value:
//
//   - name: DB_PASSWORD
//     value: ...
func collectNameValuePairs(text string, out *[]span) {
	nameMatches := reNameField.FindAllStringSubmatchIndex(text, -1)
	for i, loc := range nameMatches {
		rawName := strings.TrimSpace(text[loc[2]:loc[3]])
		name := strings.Trim(strings.TrimSpace(strings.Trim(rawName, "\"'")), " \t")
		typ, ok := classifyKey(name, isEnvStyleKey(name))
		if !ok {
			continue
		}
		searchFrom := loc[1]
		searchEnd := len(text)
		if i+1 < len(nameMatches) && nameMatches[i+1][0] < searchEnd {
			searchEnd = nameMatches[i+1][0]
		}
		if searchEnd-searchFrom > 400 {
			searchEnd = searchFrom + 400
		}
		if searchEnd <= searchFrom {
			continue
		}
		vloc := reValueField.FindStringSubmatchIndex(text[searchFrom:searchEnd])
		if vloc == nil {
			continue
		}
		valuePos := searchFrom + vloc[1]
		start, end, _, found := scanAssignmentValue(text, valuePos)
		if !found || end <= start {
			continue
		}
		emitPlaceholderAwareSegments(text, start, end, typ, prioNameValue, out, nil)
	}
}

// collectAssignments finds key/value assignments. It deliberately allows
// overlapping matches: when a non-sensitive key such as "config:" or "note:"
// is followed by a sensitive assignment on the same line, the search resumes
// after the non-sensitive delimiter instead of consuming the sensitive key as
// the non-sensitive value.
func collectAssignments(text string, out *[]span) {
	pos := 0
	for pos < len(text) {
		loc, base, ok := findAssignmentHead(text, pos)
		if !ok {
			break
		}
		matchStart := base + loc[0]
		headEnd := base + loc[1]
		var keyStart, keyEnd int
		quotedKey := false
		switch {
		case loc[2] >= 0:
			keyStart, keyEnd = base+loc[2], base+loc[3]
		case loc[4] >= 0:
			keyStart, keyEnd = base+loc[4], base+loc[5]
			quotedKey = true
		case loc[6] >= 0:
			keyStart, keyEnd = base+loc[6], base+loc[7]
			quotedKey = true
		default:
			pos = matchStart + 1
			continue
		}
		delimStart := base + loc[8]
		delimEnd := base + loc[9]
		key := text[keyStart:keyEnd]
		delim := text[delimStart:delimEnd]
		envStyle := isEnvStyleKey(key)
		contiguousEquals := !quotedKey && keyEnd == delimStart && delim != "" && strings.Trim(delim, "=") == ""

		typ, sensitive := classifyKey(key, envStyle)
		keyPrefixSpan := span{keyStart, delimEnd, genericType, tierContext, prioAssignment}
		keyIsOpaquePrefix := contiguousEquals && isOpaqueTokenCandidate(text[keyStart:delimEnd])
		if !sensitive {
			// Recall-first: an opaque high-entropy token immediately before an
			// '=' assignment delimiter is redacted even when the key name is not
			// classifier-sensitive, so a later pass cannot re-redact the raw
			// key prefix next to an existing placeholder.
			if keyIsOpaquePrefix {
				*out = append(*out, keyPrefixSpan)
				if valueSpan, ok := opaqueAttachedValueSpan(text, keyStart, delimEnd); ok {
					*out = append(*out, valueSpan)
				}
			}
			pos = headEnd
			if pos <= matchStart {
				pos = matchStart + 1
			}
			continue
		}
		if keyIsOpaquePrefix && !isStructuredSensitiveKey(key) {
			*out = append(*out, keyPrefixSpan)
			if valueSpan, ok := opaqueAttachedValueSpan(text, keyStart, delimEnd); ok {
				*out = append(*out, valueSpan)
			}
		}
		// Unquoted colon headers are owned by the header rule (which keeps
		// scheme words like Bearer/Basic/token intact); assignment parsing is
		// only needed for quoted header values.
		if delim == ":" && !quotedKey && isHeaderLikeKey(key) {
			ns := skipHSpace(text, headEnd)
			if ns >= len(text) || (text[ns] != '"' && text[ns] != '\'' && text[ns] != '`') {
				pos = headEnd
				if pos <= matchStart {
					pos = matchStart + 1
				}
				continue
			}
		}

		start, end, next, found := scanAssignmentValue(text, headEnd)
		prio := prioAssignment
		if envStyle {
			prio = prioEnvAssignment
		}
		if found && end > start {
			emitPlaceholderAwareSegments(text, start, end, typ, prio, out, assignmentValueValidator(text, start, end, typ))
		}
		// Colon-delimited '#' content is redacted recall-first as the value,
		// and a following YAML next-line value is still redacted too.
		if isColonHashValue(text, headEnd, delim) {
			lineEnd := lineEndIndex(text, skipHSpace(text, headEnd))
			if s2, e2, n2, ok2 := scanNextLineValue(text, lineEnd); ok2 && e2 > s2 {
				emitPlaceholderAwareSegments(text, s2, e2, typ, prio, out, assignmentValueValidator(text, s2, e2, typ))
				if n2 > next {
					next = n2
				}
			}
		}
		if next > headEnd {
			pos = next
		} else {
			pos = headEnd
		}
		if pos <= matchStart {
			pos = matchStart + 1
		}
	}
}

func isColonHashValue(text string, headEnd int, delim string) bool {
	if !strings.HasPrefix(delim, ":") || strings.Contains(delim, "=") {
		return false
	}
	ns := skipHSpace(text, headEnd)
	return ns < len(text) && text[ns] == '#'
}

// assignmentValueValidator keeps placeholder-adjacent raw URL/prose tails from
// being re-typed as a username/hostname after an assignment's existing
// placeholder (for example "curl --user=[REDACTED:credential] https://...").
func assignmentValueValidator(text string, start, end int, typ Type) func(string) bool {
	if (typ != TypeUsername && typ != TypeHostname) || !strings.Contains(text[start:end], "[REDACTED:") {
		return nil
	}
	return func(seg string) bool {
		return !strings.Contains(seg, "://")
	}
}

// assignmentKeyFromLoc extracts the key text (interior of quotes for quoted
// keys) from a reAssignmentHead submatch. reAssignmentHead captures keys in
// groups 1..3 (unquoted, double-quoted, single-quoted; delimiter is group 4),
// so each key group's byte span sits at loc[2*g], loc[2*g+1].
func assignmentKeyFromLoc(text string, loc []int) string {
	for _, g := range []int{1, 2, 3} {
		idx := 2 * g
		if idx+1 < len(loc) && loc[idx] >= 0 {
			return text[loc[idx]:loc[idx+1]]
		}
	}
	return ""
}

func findAssignmentHead(text string, from int) (loc []int, base int, ok bool) {
	for from < len(text) {
		loc = reAssignmentHead.FindStringSubmatchIndex(text[from:])
		if loc == nil {
			return nil, 0, false
		}
		// A slice starting at 'from' sees a synthetic word boundary at the
		// slice start; reject a match there if the real preceding byte is a
		// word character.
		if loc[0] == 0 && from > 0 && isWordByte(text[from-1]) {
			from++
			continue
		}
		return loc, from, true
	}
	return nil, 0, false
}

func isWordByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_'
}

func isHeaderLikeKey(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "proxy-authorization", "x-api-key", "x-auth-token",
		"x-access-token", "x-api-token", "x-secret", "cookie", "set-cookie":
		return true
	}
	return false
}

// scanAssignmentValue parses a value after an assignment delimiter. It handles
// same-line quoted/unquoted values, escaped quotes, YAML block scalars, and
// values placed on the next line after the key.
func scanAssignmentValue(text string, pos int) (start, end, next int, ok bool) {
	if pos >= len(text) {
		return 0, 0, pos, false
	}
	if text[pos] == '\r' || text[pos] == '\n' {
		return scanNextLineValue(text, pos)
	}
	return scanSameLineValue(text, pos)
}

func scanSameLineValue(text string, pos int) (start, end, next int, ok bool) {
	pos = skipHSpace(text, pos)
	if pos >= len(text) || text[pos] == '\r' || text[pos] == '\n' {
		return 0, 0, pos, false
	}
	lineEnd := lineEndIndex(text, pos)

	// Skip redundant connector noise after the delimiter ("key: is value",
	// "key: = value", "key:: value") so the actual value is redacted once
	// rather than the connector noise.
	pos = skipAssignmentConnectorNoise(text, pos, lineEnd)

	// A value position that is just a line-continuation backslash (Dockerfile
	// "ENV KEY \", "ENV KEY=\", or a shell-style continuation) carries its
	// value on the next line. Skip the backslash line(s) and redact the value
	// there while preserving the continuation marker.
	for pos < lineEnd && text[pos] == '\\' && isLineContinuationTail(text[pos:lineEnd]) {
		pos = skipHSpace(text, skipNewline(text, lineEnd))
		if pos >= len(text) || text[pos] == '\r' || text[pos] == '\n' {
			return 0, 0, lineEnd, false
		}
		lineEnd = lineEndIndex(text, pos)
		pos = skipAssignmentConnectorNoise(text, pos, lineEnd)
	}
	if pos >= lineEnd {
		return 0, 0, lineEnd, false
	}

	// '#'-leading content after a sensitive key is redacted recall-first as the
	// value (over-redaction is acceptable); comment semantics are not assumed
	// for sensitive keys.
	if text[pos] == '#' {
		end := lineEnd
		for end > pos && strings.ContainsRune(" \t.,;:!?", rune(text[end-1])) {
			end--
		}
		if end > pos {
			return pos, end, lineEnd, true
		}
		return 0, 0, lineEnd, false
	}

	if isBlockScalarLine(text[pos:lineEnd]) {
		bs, be, bnext, bok := blockScalarSpan(text, pos, indentOfLineContaining(text, pos))
		if bok {
			return bs, be, bnext, true
		}
		return 0, 0, bnext, false
	}

	if s, e, n, ok := scanCurlyQuoted(text, pos, lineEnd); ok {
		return s, e, n, true
	}
	switch text[pos] {
	case '"', '\'', '`':
		if s, e, n, ok := scanQuotedValue(text, pos, lineEnd); ok {
			return s, e, n, true
		}
		return 0, 0, pos, false
	}

	// Unquoted sensitive assignment values are redacted to the end of the
	// clause/line in one pass (recall-first). A multi-word passphrase must not
	// leak its tail or fail to converge word-by-word; stopwords inside the value
	// are part of the value, not prose. Clear shell clause separators and
	// sentence punctuation are preserved. When the value starts with an existing
	// placeholder, stop at structural JSON/query delimiters so a following
	// field is not swallowed on a later pass.
	start = pos
	if _, ok := placeholderEndWithin(text, start, lineEnd); ok {
		end = scanPlaceholderStartClauseEnd(text, start, lineEnd)
	} else {
		end = scanAssignmentClauseEnd(text, pos, lineEnd)
	}
	for end > start && strings.ContainsRune(" \t\r.,;:!?", rune(text[end-1])) {
		end--
	}
	if end <= start {
		return 0, 0, pos, false
	}
	return start, end, clampClauseNext(text, end, lineEnd), true
}

// scanPlaceholderStartClauseEnd scans an unquoted assignment value that starts
// with an existing placeholder. Placeholder tokens are skipped atomically; raw
// text after them is redacted until a clear clause or structural delimiter.
func scanPlaceholderStartClauseEnd(text string, pos, lineEnd int) int {
	for i := pos; i < lineEnd; {
		if pEnd, ok := placeholderEndWithin(text, i, lineEnd); ok {
			i = pEnd
			continue
		}
		c := text[i]
		if c == '&' || c == ',' || c == ']' || c == '}' || c == ')' {
			return i
		}
		if i+1 < lineEnd && ((c == '&' && text[i+1] == '&') || (c == '|' && text[i+1] == '|')) {
			return i
		}
		if c == '|' && i > pos && (text[i-1] == ' ' || text[i-1] == '\t') &&
			(i+1 >= lineEnd || text[i+1] == ' ' || text[i+1] == '\t') {
			return i
		}
		i++
	}
	return lineEnd
}

// scanAssignmentClauseEnd finds the end of an unquoted sensitive assignment
// value before a clear shell clause separator (&&, || or a spaced |). Everything
// else up to lineEnd is part of the value (recall-first; semicolon and comma may
// belong to a passphrase and are only trimmed as trailing punctuation).
func scanAssignmentClauseEnd(text string, pos, lineEnd int) int {
	for i := pos; i < lineEnd; i++ {
		if i+1 < lineEnd && ((text[i] == '&' && text[i+1] == '&') || (text[i] == '|' && text[i+1] == '|')) {
			return i
		}
		if text[i] == '|' && i > pos && (text[i-1] == ' ' || text[i-1] == '\t') &&
			(i+1 >= lineEnd || text[i+1] == ' ' || text[i+1] == '\t') {
			return i
		}
	}
	return lineEnd
}

// clampClauseNext returns the position the assignment scanner should resume
// from: the trimmed value end (including any clause separator right after it).
func clampClauseNext(text string, end, lineEnd int) int {
	next := end
	for next < lineEnd && (text[next] == ' ' || text[next] == '\t') {
		next++
	}
	if next < lineEnd {
		return next
	}
	return lineEnd
}

func isValueTokenBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '&', ',', ';', '(', ')', '[', ']', '{', '}', '<', '>', '|':
		return true
	}
	return false
}

// scanPhrasePlaceholderContinuation returns the end of a non-multi-word phrase
// value that starts at pos with an existing placeholder: consecutive
// placeholders are skipped and the following run of raw non-prose tokens is
// included for redaction in the same pass (so an 8+ token raw value converges
// in a bounded number of passes instead of one token per fixpoint pass).
func scanPhrasePlaceholderContinuation(text string, pos, lineEnd int) int {
	pEnd, ok := placeholderEndWithin(text, pos, lineEnd)
	if !ok {
		return pos
	}
	return extendPlaceholderRunWithNextToken(text, pEnd, lineEnd)
}

// extendPlaceholderRunWithNextToken walks a run of placeholders separated by
// horizontal whitespace and includes the following run of raw tokens until a
// prose stopword or punctuation/clause boundary.
func extendPlaceholderRunWithNextToken(text string, pEnd, lineEnd int) int {
	end := pEnd
	cur := pEnd
	for {
		nxt := skipHSpace(text, cur)
		if nxt < lineEnd {
			if p2, ok := placeholderEndWithin(text, nxt, lineEnd); ok {
				cur = p2
				end = cur
				continue
			}
		}
		break
	}
	pos := skipHSpace(text, end)
	for pos < lineEnd && !isValueTokenBoundary(text[pos]) {
		tokEnd := pos
		for tokEnd < lineEnd && !isValueTokenBoundary(text[tokEnd]) {
			tokEnd++
		}
		word := strings.TrimRight(text[pos:tokEnd], ".,;:!?")
		if word == "" || isPhraseProseTailStopword(word) {
			break
		}
		end = tokEnd
		pos = skipHSpace(text, end)
	}
	return end
}

var phraseProseTailStopwords = map[string]struct{}{
	"for": {}, "to": {}, "in": {}, "on": {}, "at": {}, "with": {}, "from": {},
	"by": {}, "of": {}, "the": {}, "a": {}, "an": {}, "and": {}, "or": {},
	"but": {}, "nor": {}, "so": {}, "yet": {}, "is": {}, "was": {}, "are": {},
	"were": {}, "be": {}, "been": {}, "being": {}, "as": {}, "if": {},
	"then": {}, "else": {}, "than": {}, "that": {}, "this": {}, "these": {},
	"those": {}, "it": {}, "its": {}, "we": {}, "our": {}, "you": {}, "your": {},
	"they": {}, "their": {}, "he": {}, "she": {}, "his": {}, "her": {},
	"them": {}, "us": {}, "me": {}, "my": {}, "not": {}, "no": {}, "yes": {},
	"do": {}, "does": {}, "did": {}, "have": {}, "has": {}, "had": {},
	"can": {}, "could": {}, "should": {}, "would": {}, "will": {}, "must": {},
	"may": {}, "might": {}, "about": {}, "above": {}, "after": {}, "again": {},
	"against": {}, "all": {}, "am": {}, "because": {}, "before": {}, "below": {},
	"between": {}, "both": {}, "down": {}, "during": {}, "each": {}, "few": {},
	"more": {}, "most": {}, "other": {}, "over": {}, "own": {}, "same": {},
	"some": {}, "such": {}, "through": {}, "under": {}, "until": {}, "up": {},
	"very": {}, "when": {}, "where": {}, "which": {}, "while": {}, "who": {},
	"whom": {}, "why": {}, "how": {}, "also": {}, "only": {}, "just": {},
	"via": {}, "per": {}, "synthetic": {}, "example": {}, "placeholder": {},
}

func isPhraseProseTailStopword(word string) bool {
	_, ok := phraseProseTailStopwords[strings.ToLower(word)]
	return ok
}

func skipAssignmentConnectorNoise(text string, pos, lineEnd int) int {
	for {
		p := skipHSpace(text, pos)
		if p >= lineEnd {
			return p
		}
		if (text[p] == '=' || text[p] == ':') && p+1 < lineEnd && (text[p+1] == ' ' || text[p+1] == '\t') {
			pos = p + 1
			continue
		}
		matched := false
		for _, word := range []string{"is", "was", "are"} {
			after := p + len(word)
			if after < lineEnd && strings.EqualFold(text[p:after], word) &&
				(text[after] == ' ' || text[after] == '\t') {
				pos = after
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		return p
	}
}

// scanNextLineValue handles a sensitive key whose value starts on the next
// non-empty line (YAML style). A following sensitive assignment is not eaten
// as the value.
func scanNextLineValue(text string, pos int) (start, end, next int, ok bool) {
	p := pos
	for p < len(text) && (text[p] == '\r' || text[p] == '\n' || text[p] == ' ' || text[p] == '\t') {
		p++
	}
	if p >= len(text) {
		return 0, 0, len(text), false
	}
	lineStart := p
	lineEnd := lineEndIndex(text, lineStart)
	trimmed := strings.TrimSpace(text[lineStart:lineEnd])
	if trimmed == "" {
		return 0, 0, skipNewline(text, lineEnd), false
	}
	if isBlockScalarLine(trimmed) {
		bs, be, bnext, bok := blockScalarSpan(text, lineStart, indentOfLineContaining(text, lineStart))
		if bok {
			return bs, be, bnext, true
		}
		return 0, 0, bnext, false
	}
	// Do not consume a following sensitive assignment as this key's value.
	if loc := reAssignmentHead.FindStringSubmatchIndex(text[lineStart:]); loc != nil && loc[0] == 0 {
		candidate := assignmentKeyFromLoc(text[lineStart:], loc)
		if candidate != "" {
			if _, sensitive := classifyKey(candidate, isEnvStyleKey(candidate)); sensitive {
				return 0, 0, lineStart, false
			}
		}
	}
	if s, e, n, ok := scanCurlyQuoted(text, lineStart, lineEnd); ok {
		return s, e, n, true
	}
	switch text[lineStart] {
	case '"', '\'', '`':
		if s, e, n, ok := scanQuotedValue(text, lineStart, lineEnd); ok {
			return s, e, n, true
		}
	}
	end = lineEnd
	for end > lineStart && (text[end-1] == ' ' || text[end-1] == '\t' || text[end-1] == '\r') {
		end--
	}
	if end <= lineStart {
		return 0, 0, lineEnd, false
	}
	return lineStart, end, lineEnd, true
}

func scanPhraseValue(text string, pos int, multiWord, naturalPhrase bool) (start, end, next int, ok bool) {
	pos = skipHSpace(text, pos)
	if pos >= len(text) {
		return 0, 0, 0, false
	}
	if text[pos] == '\r' || text[pos] == '\n' {
		// A phrase connector ending at a line break may carry its value on the
		// next non-empty line (recall-first, same shape as assignment values).
		return scanNextLineValue(text, pos)
	}
	lineEnd := lineEndIndex(text, pos)
	// YAML block scalars are not phrase values.
	if isBlockScalarLine(text[pos:lineEnd]) {
		return 0, 0, 0, false
	}
	// YAML comments are assignment-style only: "KEY: # comment" with a colon
	// delimiter. An equals assignment ("password = #value") is a value
	// (recall-first), and a natural-language phrase value starting with '#'
	// after any connector form is always a phrase value.
	if text[pos] == '#' {
		if !naturalPhrase && isYAMLCommentAfterDelimiter(text, pos) {
			return 0, 0, 0, false
		}
		if !naturalPhrase && isAfterEqualsDelimiter(text, pos) {
			if pos+1 < len(text) && (text[pos+1] == ' ' || text[pos+1] == '\t') {
				end := lineEnd
				for end > pos && strings.ContainsRune(" \t\r.,;:!?", rune(text[end-1])) {
					end--
				}
				if end > pos {
					return pos, end, lineEnd, true
				}
				return 0, 0, 0, false
			}
		}
	}
	if s, e, n, ok := scanCurlyQuoted(text, pos, lineEnd); ok {
		return s, e, n, true
	}
	if !multiWord {
		if _, ok := placeholderEndWithin(text, pos, lineEnd); ok {
			// A non-multi-word phrase value that starts with an existing
			// placeholder continues to adjacent placeholders and, when the next
			// token is not ordinary prose, one following raw token so
			// placeholder-aware segment emission redacts it while leaving
			// trailing prose untouched.
			end := scanPhrasePlaceholderContinuation(text, pos, lineEnd)
			if end > pos {
				return pos, end, end, true
			}
		}
	}
	if text[pos] == '(' {
		if close := findClosingParen(text, pos); close >= 0 {
			inner := skipHSpace(text, pos+1)
			if inner < close {
				if s, e, n, ok2 := scanPhraseValueBounded(text, inner, close, multiWord); ok2 {
					if skipHSpace(text, n) == close {
						return s, e, close + 1, true
					}
				}
				e := close
				for e > inner && (text[e-1] == ' ' || text[e-1] == '\t') {
					e--
				}
				if e > inner {
					return inner, e, close + 1, true
				}
			}
		}
		// Unclosed/empty parenthesis: fall through and treat the text as an
		// ordinary (multi-word) value rather than skipping the phrase.
	}
	return scanPhraseValueBounded(text, pos, len(text), multiWord)
}

func scanPhraseValueBounded(text string, pos, bound int, multiWord bool) (start, end, next int, ok bool) {
	pos = skipHSpace(text, pos)
	if pos >= bound || pos >= len(text) {
		return 0, 0, 0, false
	}
	if text[pos] == '\r' || text[pos] == '\n' {
		return 0, 0, 0, false
	}
	if s, e, n, ok := scanCurlyQuoted(text, pos, bound); ok {
		return s, e, n, true
	}
	switch text[pos] {
	case '"', '\'', '`':
		return scanQuotedValue(text, pos, bound)
	}
	if multiWord {
		i := pos
		for i < bound && i < len(text) && text[i] != '\r' && text[i] != '\n' {
			i++
		}
		start, end = pos, i
		for end > start && strings.ContainsRune(" \t.,;:!?", rune(text[end-1])) {
			end--
		}
		if end <= start {
			return 0, 0, 0, false
		}
		if isBlockScalarIndicator(text[start:end]) {
			return 0, 0, 0, false
		}
		return start, end, end, true
	}
	i := pos
	for i < bound && i < len(text) {
		b := text[i]
		if b == '\r' || b == '\n' || b == ' ' || b == '\t' || b == '"' || b == '\'' || b == '`' ||
			b == '(' || b == ')' || b == '[' || b == ']' || b == '{' || b == '}' || b == '<' || b == '>' {
			break
		}
		i++
	}
	start, end = pos, i
	for end > start && strings.ContainsRune(".,;:!?", rune(text[end-1])) {
		end--
	}
	if end <= start {
		return 0, 0, 0, false
	}
	if isBlockScalarIndicator(text[start:end]) {
		return 0, 0, 0, false
	}
	return start, end, i, true
}

// scanQuotedValue scans a quoted string starting at the opening quote and
// returns the interior span. Backslash escapes and doubled quote characters
// stay part of the value so an escaped quote never leaks the tail. If the
// closing quote is missing before the bound/line end, recall-first falls back
// to the remainder up to that bound so an unclosed quote cannot hide the value.
func scanQuotedValue(text string, pos, bound int) (start, end, next int, ok bool) {
	if pos >= bound || pos >= len(text) {
		return 0, 0, 0, false
	}
	if bound > len(text) {
		bound = len(text)
	}
	quote := text[pos]
	if quote != '"' && quote != '\'' && quote != '`' {
		return 0, 0, 0, false
	}
	i := pos + 1
	for i < bound && i < len(text) {
		c := text[i]
		if c == '\r' || c == '\n' {
			break
		}
		if c == '\\' && i+1 < bound && i+1 < len(text) {
			i += 2
			continue
		}
		if c == quote {
			if i+1 < bound && i+1 < len(text) && text[i+1] == quote {
				i += 2
				continue
			}
			if i <= pos+1 {
				return 0, 0, 0, false
			}
			return pos + 1, i, i + 1, true
		}
		i++
	}
	if i > pos+1 {
		return pos + 1, i, i, true
	}
	return 0, 0, 0, false
}

// scanCurlyQuoted scans a typographic (curly) quoted value starting at pos and
// returns the interior span so quote tails never leak.
func scanCurlyQuoted(text string, pos, bound int) (start, end, next int, ok bool) {
	if pos >= bound || pos >= len(text) {
		return 0, 0, 0, false
	}
	pairs := [][2]string{
		{"\u201c", "\u201d"}, // “ ”
		{"\u2018", "\u2019"}, // ‘ ’
		{"\u00ab", "\u00bb"}, // « »
		{"\u201e", "\u201c"}, // „ “
	}
	rest := text[pos:]
	searchLimit := bound
	if searchLimit > len(text) {
		searchLimit = len(text)
	}
	for _, pair := range pairs {
		if !strings.HasPrefix(rest, pair[0]) {
			continue
		}
		contentStart := pos + len(pair[0])
		lineEnd := contentStart
		for lineEnd < searchLimit && text[lineEnd] != '\r' && text[lineEnd] != '\n' {
			lineEnd++
		}
		idx := strings.Index(text[contentStart:lineEnd], pair[1])
		if idx == 0 {
			return 0, 0, 0, false
		}
		if idx < 0 {
			// Unclosed curly quote: fall back to the line-end remainder.
			if lineEnd > contentStart {
				return contentStart, lineEnd, lineEnd, true
			}
			return 0, 0, 0, false
		}
		endPos := contentStart + idx
		return contentStart, endPos, endPos + len(pair[1]), true
	}
	return 0, 0, 0, false
}

func findClosingParen(text string, open int) int {
	depth := 0
	var quote byte
	for i := open; i < len(text); i++ {
		c := text[i]
		if c == '\r' || c == '\n' {
			return -1
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(text) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'', '`':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func blockScalarSpan(text string, indicatorPos, parentIndent int) (start, end, next int, ok bool) {
	lineEnd := lineEndIndex(text, indicatorPos)
	p := skipNewline(text, lineEnd)
	contentStart, contentEnd := -1, -1
	lastNext := p
	for p < len(text) {
		lineStart := p
		le := lineEndIndex(text, lineStart)
		line := text[lineStart:le]
		trimmed := strings.TrimSpace(line)
		nextLine := skipNewline(text, le)
		if trimmed == "" {
			p = nextLine
			lastNext = nextLine
			continue
		}
		indent := 0
		for indent < len(line) && (line[indent] == ' ' || line[indent] == '\t') {
			indent++
		}
		if indent <= parentIndent {
			lastNext = lineStart
			break
		}
		contentBegin := lineStart + indent
		contentFinish := le
		for contentFinish > contentBegin && (text[contentFinish-1] == ' ' || text[contentFinish-1] == '\t') {
			contentFinish--
		}
		if contentBegin < contentFinish {
			if contentStart < 0 {
				contentStart = contentBegin
			}
			contentEnd = contentFinish
		}
		p = nextLine
		lastNext = nextLine
	}
	if contentStart < 0 || contentEnd <= contentStart {
		if lastNext <= indicatorPos {
			lastNext = lineEnd
		}
		return 0, 0, lastNext, false
	}
	return contentStart, contentEnd, lastNext, true
}

func isYAMLCommentAfterDelimiter(text string, pos int) bool {
	if pos <= 0 || text[pos] != '#' || (text[pos-1] != ' ' && text[pos-1] != '\t') {
		return false
	}
	i := pos - 1
	for i >= 0 && (text[i] == ' ' || text[i] == '\t') {
		i--
	}
	return i >= 0 && text[i] == ':'
}

func isAfterEqualsDelimiter(text string, pos int) bool {
	i := pos - 1
	for i >= 0 && (text[i] == ' ' || text[i] == '\t') {
		i--
	}
	return i >= 0 && text[i] == '='
}

func isBlockScalarIndicator(s string) bool {
	if s == "" || (s[0] != '|' && s[0] != '>') {
		return false
	}
	rest := s[1:]
	for len(rest) > 0 && (rest[0] == '+' || rest[0] == '-' || (rest[0] >= '0' && rest[0] <= '9')) {
		rest = rest[1:]
	}
	return strings.TrimSpace(rest) == ""
}

// isBlockScalarLine is like isBlockScalarIndicator but also accepts a trailing
// YAML comment after the indicator ("| # comment").
func isBlockScalarLine(s string) bool {
	t := strings.TrimSpace(s)
	if t == "" || (t[0] != '|' && t[0] != '>') {
		return false
	}
	rest := t[1:]
	for len(rest) > 0 && (rest[0] == '+' || rest[0] == '-' || (rest[0] >= '0' && rest[0] <= '9')) {
		rest = rest[1:]
	}
	rest = strings.TrimSpace(rest)
	return rest == "" || strings.HasPrefix(rest, "#")
}

func skipHSpace(text string, pos int) int {
	for pos < len(text) && (text[pos] == ' ' || text[pos] == '\t') {
		pos++
	}
	return pos
}

func lineEndIndex(text string, pos int) int {
	i := pos
	for i < len(text) && text[i] != '\r' && text[i] != '\n' {
		i++
	}
	return i
}

func skipNewline(text string, i int) int {
	if i < len(text) && text[i] == '\r' {
		i++
	}
	if i < len(text) && text[i] == '\n' {
		i++
	}
	return i
}

// isLineContinuationTail reports whether s (the remainder of a line starting
// at a backslash) is a line-continuation marker: a backslash optionally
// followed by trailing horizontal whitespace. Dockerfile ENV and shell-style
// assignments use this to continue a value on the next line.
func isLineContinuationTail(s string) bool {
	return strings.TrimRight(s, " \t") == `\`
}

func indentOfLineContaining(text string, pos int) int {
	start := pos
	for start > 0 && text[start-1] != '\n' && text[start-1] != '\r' {
		start--
	}
	n := 0
	for start+n < len(text) && (text[start+n] == ' ' || text[start+n] == '\t') {
		n++
	}
	return n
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

func isAuthSchemeWord(segment string) bool {
	switch strings.ToLower(strings.TrimSpace(segment)) {
	case "bearer", "basic", "token", "digest", "negotiate", "ntlm", "bot":
		return true
	}
	return false
}

func isXMLSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func isXMLNameStart(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
}

func isXMLNameChar(c byte) bool {
	return isXMLNameStart(c) || (c >= '0' && c <= '9') || c == '.' || c == '-'
}

// collectXMLElements scans simple XML elements whose opening and closing tag
// names match. Unlike a single-line regex it handles multi-line content and
// CDATA sections, and it redacts raw text around existing placeholders.
// Content inside XML comments is scanned too: commented-out markup can still
// carry a synthetic-sensitive element value.
func collectXMLElements(text string, out *[]span) {
	collectXMLElementsRange(text, 0, len(text), out)
}

func collectXMLElementsRange(text string, start, end int, out *[]span) {
	i := start
	for i < end {
		rel := strings.IndexByte(text[i:end], '<')
		if rel < 0 {
			return
		}
		lt := i + rel
		rest := text[lt:end]
		switch {
		case strings.HasPrefix(rest, "<!--"):
			e := strings.Index(text[lt+4:end], "-->")
			if e < 0 {
				// Malformed unclosed comment: scan the remaining content for
				// sensitive elements (commented-out markup is scanned too).
				collectXMLElementsRange(text, lt+4, end, out)
				return
			}
			contentStart := lt + 4
			contentEnd := contentStart + e
			collectXMLElementsRange(text, contentStart, contentEnd, out)
			i = contentEnd + 3
			continue
		case strings.HasPrefix(rest, "<![CDATA["):
			e := strings.Index(text[lt+9:end], "]]>")
			if e < 0 {
				return
			}
			i = lt + 9 + e + 3
			continue
		case strings.HasPrefix(rest, "<?"):
			e := strings.Index(text[lt+2:end], "?>")
			if e < 0 {
				return
			}
			i = lt + 2 + e + 2
			continue
		case strings.HasPrefix(rest, "<!"):
			e := strings.IndexByte(text[lt+2:end], '>')
			if e < 0 {
				return
			}
			i = lt + 2 + e + 1
			continue
		}
		if lt+1 >= end || !isXMLNameStart(text[lt+1]) {
			i = lt + 1
			continue
		}
		k := lt + 2
		for k < end && isXMLNameChar(text[k]) {
			k++
		}
		name := text[lt+1 : k]
		gtRel := strings.IndexByte(text[k:end], '>')
		if gtRel < 0 {
			// Malformed unclosed opening tag: keep scanning the remainder for
			// sensitive elements/tags instead of stopping the document.
			i = lt + 2
			continue
		}
		gt := k + gtRel
		selfClosing := gt > 0 && text[gt-1] == '/'
		openEnd := gt + 1
		typ, sensitive := classifyKey(name, isEnvStyleKey(name))
		collectXMLTagAttributes(text, k, gt, selfClosing, typ, sensitive, out)
		if selfClosing {
			i = openEnd
			continue
		}
		if !sensitive {
			i = openEnd
			continue
		}
		closeStart, _, found := findXMLClosingTag(text, openEnd, end, name)
		if !found {
			// Malformed or missing closing tag: redact the content to the end
			// of the line recall-first so the value cannot survive raw.
			fallbackEnd := lineEndIndex(text, openEnd)
			if fallbackEnd > end {
				fallbackEnd = end
			}
			emitXMLContentSpans(text, openEnd, fallbackEnd, typ, out)
			i = openEnd
			continue
		}
		emitXMLContentSpans(text, openEnd, closeStart, typ, out)
		i = openEnd
	}
}

// collectXMLTagAttributes redacts values of sensitive XML attributes. For a
// self-closing sensitive element every attribute value is redacted
// recall-first (e.g. <password value="..."/>); on an opening sensitive tag the
// "value" attribute is redacted too, while unrelated attributes such as
// type="text" remain review signal.
func collectXMLTagAttributes(text string, nameEnd, gt int, selfClosing bool, elementTyp Type, elementSensitive bool, out *[]span) {
	limit := gt
	if selfClosing && limit > nameEnd && text[limit-1] == '/' {
		limit--
	}
	i := nameEnd
	for i < limit {
		for i < limit && isXMLSpace(text[i]) {
			i++
		}
		if i >= limit {
			break
		}
		if text[i] == '/' {
			i++
			continue
		}
		if !isXMLNameStart(text[i]) {
			i++
			continue
		}
		ns := i
		for i < limit && isXMLNameChar(text[i]) {
			i++
		}
		attr := text[ns:i]
		for i < limit && isXMLSpace(text[i]) {
			i++
		}
		if i >= limit || text[i] != '=' {
			continue
		}
		i++
		for i < limit && isXMLSpace(text[i]) {
			i++
		}
		if i >= limit {
			break
		}
		var vstart, vend int
		if text[i] == '"' || text[i] == '\'' {
			quote := text[i]
			vstart = i + 1
			vend = vstart
			for vend < limit && text[vend] != quote {
				vend++
			}
			if vend < limit {
				i = vend + 1
			} else {
				i = limit
			}
		} else {
			vstart = i
			for i < limit && !isXMLSpace(text[i]) && text[i] != '/' {
				i++
			}
			vend = i
		}
		if vend <= vstart {
			continue
		}
		attrTyp, attrSensitive := classifyKey(attr, isEnvStyleKey(attr))
		if !attrSensitive && elementSensitive && (selfClosing || strings.EqualFold(attr, "value")) {
			attrTyp, attrSensitive = elementTyp, true
		}
		if !attrSensitive {
			continue
		}
		emitPlaceholderAwareSegments(text, vstart, vend, attrTyp, prioXML, out, nil)
	}
}

func emitXMLContentSpans(text string, openEnd, closeStart int, typ Type, out *[]span) {
	cs := openEnd
	for cs < closeStart && isXMLSpace(text[cs]) {
		cs++
	}
	ce := closeStart
	for ce > cs && isXMLSpace(text[ce-1]) {
		ce--
	}
	if ce <= cs {
		return
	}
	content := text[cs:ce]
	if strings.HasPrefix(content, "<![CDATA[") && strings.HasSuffix(content, "]]>") && len(content) >= 12 {
		emitPlaceholderAwareSegments(text, cs+9, ce-3, typ, prioXML, out, nil)
		return
	}
	if strings.Contains(content, "[REDACTED:") {
		emitPlaceholderAwareSegments(text, cs, ce, typ, prioXML, out, nil)
		return
	}
	*out = append(*out, span{cs, ce, typ, tierContext, prioXML})
}

func findXMLClosingTag(text string, from, end int, name string) (closeStart, closeEnd int, ok bool) {
	i := from
	for i < end {
		rel := strings.IndexByte(text[i:end], '<')
		if rel < 0 {
			return 0, 0, false
		}
		lt := i + rel
		rest := text[lt:end]
		switch {
		case strings.HasPrefix(rest, "<![CDATA["):
			e := strings.Index(text[lt+9:end], "]]>")
			if e < 0 {
				return 0, 0, false
			}
			i = lt + 9 + e + 3
			continue
		case strings.HasPrefix(rest, "<!--"):
			e := strings.Index(text[lt+4:end], "-->")
			if e < 0 {
				return 0, 0, false
			}
			i = lt + 4 + e + 3
			continue
		}
		if lt+1 < end && text[lt+1] == '/' {
			j := lt + 2
			for j < end && isXMLSpace(text[j]) {
				j++
			}
			k := j
			for k < end && isXMLNameChar(text[k]) {
				k++
			}
			if k > j && strings.EqualFold(text[j:k], name) {
				m := k
				for m < end && isXMLSpace(text[m]) {
					m++
				}
				if m < end && text[m] == '>' {
					return lt, m + 1, true
				}
			}
			gt := strings.IndexByte(text[lt:end], '>')
			if gt < 0 {
				return 0, 0, false
			}
			i = lt + gt + 1
			continue
		}
		if lt+1 >= end || !(isXMLNameStart(text[lt+1]) || text[lt+1] == '!' || text[lt+1] == '?') {
			i = lt + 1
			continue
		}
		gt := strings.IndexByte(text[lt:end], '>')
		if gt < 0 {
			return 0, 0, false
		}
		i = lt + gt + 1
	}
	return 0, 0, false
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
// directory. Concatenated uppercase names (PGPASSWORD, DBPASSWORD, DBHOST,
// SECRETKEY, CLIENTSECRET, PGUSER) are classified too.
func classifyKey(key string, skipBarePWD bool) (Type, bool) {
	tokens := splitKeyTokens(key)
	if len(tokens) == 0 {
		return "", false
	}
	joined := strings.Join(tokens, "")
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
	hasJoined := func(want ...string) bool {
		for _, w := range want {
			if strings.Contains(joined, w) {
				return true
			}
		}
		return false
	}

	barePWD := skipBarePWD && len(tokens) == 1 && joined == "pwd"
	hasPWShorthand := has("pw") ||
		(!barePWD && joined != "pwd" && (strings.HasPrefix(joined, "pw") || strings.HasSuffix(joined, "pw")))
	hasPassword := has("password", "passwd", "passphrase", "passcode", "pass") ||
		(has("pwd") && !barePWD) ||
		hasPWShorthand ||
		hasJoined("password", "passwd", "passphrase", "passcode") ||
		(strings.Contains(joined, "pwd") && !barePWD)
	hasAuth := has("token", "tokens", "session", "cookie", "auth", "authorization", "authorisation") ||
		hasPair("auth", "token") ||
		hasJoined("token", "session", "cookie", "authorization", "authorisation") ||
		(strings.Contains(joined, "auth") && !strings.HasPrefix(joined, "author"))

	switch {
	case hasPassword:
		return TypePassword, true
	case has("private", "privatekey") || hasPair("private", "key") || hasJoined("privatekey"):
		return TypePrivateKey, true
	case has("secret", "secrets") || hasJoined("secret"):
		return TypeSecret, true
	case hasPair("api", "key") || hasPair("access", "key") || has("apikey", "accesskey") || hasJoined("apikey", "accesskey"):
		return TypeAPIKey, true
	case has("credential", "credentials") || hasJoined("credential"):
		return TypeCredential, true
	case hasAuth:
		return TypeToken, true
	case has("username", "user", "users", "login", "uid", "userid") || hasPair("user", "name") || hasPair("user", "id") || hasJoined("username", "user", "login", "userid"):
		return TypeUsername, true
	case has("hostname", "host", "hosts") || hasJoined("hostname", "host"):
		return TypeHostname, true
	default:
		return "", false
	}
}
