package capture

import (
	"strings"
	"unicode"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// DisplayModel maps a source raw model identifier to the schema model object.
// The raw id is always preserved verbatim. Known unresolved values (for example
// VS Code's copilot/auto, or an empty/unknown id) stay literal with
// unresolved=true and no version; every other id gets a deterministic
// human-readable display name. Versions are embedded in the display name rather
// than split into a separate version field (both are schema-legal; keeping the
// display name self-contained avoids inventing version splits for ids whose
// naming differs across providers).
func DisplayModel(rawID string) logschema.Model {
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return logschema.Model{Name: "unknown", RawID: "unknown", Unresolved: true}
	}
	lower := strings.ToLower(rawID)
	if lower == "copilot/auto" || lower == "auto" || strings.HasSuffix(lower, "/auto") ||
		lower == "unknown" || strings.HasSuffix(lower, "/unknown") {
		return logschema.Model{Name: rawID, RawID: rawID, Unresolved: true}
	}
	name := humanModelName(rawID)
	if name == "" {
		return logschema.Model{Name: rawID, RawID: rawID, Unresolved: true}
	}
	return logschema.Model{Name: name, RawID: rawID}
}

func humanModelName(rawID string) string {
	// Drop a provider path prefix (deepseek/deepseek-v4.1-flash,
	// copilot/gpt-5-mini, anthropic/claude-sonnet-4-5) for the display name while
	// keeping rawID verbatim.
	id := rawID
	if i := strings.LastIndex(id, "/"); i >= 0 && i < len(id)-1 {
		id = id[i+1:]
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	lower := strings.ToLower(id)
	tokens := splitModelTokens(id)

	switch {
	case strings.Contains(lower, "claude"):
		family := ""
		for _, t := range tokens {
			switch strings.ToLower(t) {
			case "sonnet", "opus", "haiku":
				family = t
			}
		}
		name := "Claude"
		if family != "" {
			name += " " + titleWord(family)
		}
		if ver := modelVersion(tokens, "sonnet", "opus", "haiku"); ver != "" {
			name += " " + ver
		}
		return name
	case strings.Contains(lower, "gpt"):
		return humanizeGPT(tokens)
	case strings.Contains(lower, "gemini"):
		return namedFamily("Gemini", tokens, "gemini")
	case strings.Contains(lower, "deepseek"):
		return namedFamily("DeepSeek", tokens, "deepseek")
	case strings.Contains(lower, "qwen"):
		return namedFamily("Qwen", tokens, "qwen")
	case strings.Contains(lower, "llama"):
		return namedFamily("Llama", tokens, "llama")
	case strings.Contains(lower, "grok"):
		return namedFamily("Grok", tokens, "grok")
	case strings.Contains(lower, "mistral"):
		return namedFamily("Mistral", tokens, "mistral")
	default:
		return humanizeTokens(tokens)
	}
}

func splitModelTokens(id string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range id {
		if r == '-' || r == '_' || r == ' ' || r == '/' || r == ':' || unicode.IsSpace(r) {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

func titleWord(w string) string {
	if w == "" {
		return ""
	}
	lower := strings.ToLower(w)
	switch lower {
	case "gpt":
		return "GPT"
	case "ai":
		return "AI"
	}
	r := []rune(lower)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

func isVersionToken(t string) bool {
	t = strings.TrimPrefix(strings.TrimSpace(t), "v")
	if t == "" || len(t) > 12 {
		return false
	}
	hasDigit := false
	for _, r := range strings.ToLower(t) {
		if r >= '0' && r <= '9' {
			hasDigit = true
			continue
		}
		if r != '.' {
			return false
		}
	}
	return hasDigit
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// look-alike version tokens include suffixes like 4o and 3b; they consist only
// of digits plus short letters and start with a digit.
func isLooseVersionToken(t string) bool {
	lt := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "v"))
	if lt == "" || len(lt) > 6 {
		return false
	}
	return lt[0] >= '0' && lt[0] <= '9'
}

func modelVersion(tokens []string, familyWords ...string) string {
	skip := map[string]bool{"claude": true, "latest": true, "preview": true}
	for _, f := range familyWords {
		skip[strings.ToLower(f)] = true
	}
	var nums []string
	for _, t := range tokens {
		lt := strings.ToLower(strings.TrimPrefix(t, "v"))
		if skip[lt] || (len(lt) == 8 && allDigits(lt)) {
			continue
		}
		if isVersionToken(t) {
			nums = append(nums, lt)
		}
	}
	if len(nums) == 0 {
		return ""
	}
	if len(nums) == 2 && !strings.Contains(nums[0], ".") && !strings.Contains(nums[1], ".") &&
		len(nums[0]) <= 2 && len(nums[1]) <= 2 {
		return nums[0] + "." + nums[1]
	}
	return strings.Join(nums, ".")
}

func humanizeGPT(tokens []string) string {
	var out strings.Builder
	out.WriteString("GPT")
	rest := tokens
	if len(rest) > 0 && strings.EqualFold(rest[0], "gpt") {
		rest = rest[1:]
	}
	hyphen := false
	if len(rest) > 0 && isLooseVersionToken(rest[0]) {
		out.WriteString("-" + strings.ToLower(rest[0]))
		hyphen = true
		rest = rest[1:]
	}
	_ = hyphen
	for _, t := range rest {
		lt := strings.ToLower(t)
		switch {
		case lt == "mini" || lt == "nano" || lt == "turbo" || lt == "chat" || lt == "codex":
			out.WriteString(" " + lt)
		default:
			out.WriteString(" " + titleWord(t))
		}
	}
	return strings.TrimSpace(out.String())
}

func namedFamily(family string, tokens []string, familyToken string) string {
	parts := []string{family}
	seenFamily := false
	for _, t := range tokens {
		lt := strings.ToLower(t)
		if !seenFamily && (lt == familyToken || lt == strings.ToLower(family)) {
			seenFamily = true
			continue
		}
		base := lt
		if strings.HasPrefix(base, "v") && isVersionToken(base) {
			base = base[1:]
		}
		if len(base) == 8 && allDigits(base) {
			continue
		}
		if isVersionToken(t) {
			parts = append(parts, "v"+strings.TrimPrefix(base, "v"))
			continue
		}
		parts = append(parts, titleWord(t))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func humanizeTokens(tokens []string) string {
	parts := make([]string, 0, len(tokens))
	for _, t := range tokens {
		lt := strings.ToLower(t)
		if lt == "v" {
			continue
		}
		if isVersionToken(t) {
			parts = append(parts, strings.ToLower(strings.TrimPrefix(t, "v")))
			continue
		}
		parts = append(parts, titleWord(t))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func modelList(models []string) []logschema.Model {
	if len(models) == 0 {
		return nil
	}
	var out []logschema.Model
	seen := map[string]bool{}
	for _, raw := range models {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		out = append(out, DisplayModel(raw))
	}
	if len(out) <= 1 {
		return nil // primary model already carries a single-model turn
	}
	return out
}
