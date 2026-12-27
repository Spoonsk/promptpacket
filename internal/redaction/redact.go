package redaction

import (
	"errors"
	"sort"
	"strings"
)

// errRedactionFailed is returned when redaction cannot run. It deliberately
// carries no input text and no panic value (either could contain a secret).
var errRedactionFailed = errors.New("redaction failed: internal error; raw input was not returned")

const (
	tierKnownFormat = 1
	tierContext     = 2
	tierEntropy     = 3
)

// span is one candidate redaction: replace input[start:end] with the
// placeholder for typ. tier orders tiers (known formats beat context keywords
// beat entropy-only strings); priority orders overlapping candidates inside a
// tier; higher priority wins.
type span struct {
	start, end int
	typ        Type
	tier       int
	priority   int
}

// Redact replaces every sensitive span in input with a typed placeholder and
// returns the redacted text with value-free type counts. It never returns raw
// input alongside an error: on error Result is zero (empty Text) and the
// caller must not store input (warn loudly, attach nothing).
//
// Redact is deterministic and stateless. It is idempotent:
// Redact(Redact(x)) == Redact(x), with a second pass inserting zero
// placeholders. Recall-first applies at the placeholder boundary: a
// high-entropy opaque token immediately before an existing placeholder is
// always redacted, and an ambiguous opaque assignment-key prefix is redacted
// in the same first pass as its value so the output is stable rather than
// exempted; clean structured sensitive keys remain no-op on later passes.
func Redact(input string) (Result, error) {
	return safeRedact(redactText, input)
}

func safeRedact(fn func(string) Result, input string) (res Result, err error) {
	defer func() {
		if recover() != nil {
			// Never include the panic value or input in the error: either
			// could be a credential.
			res = Result{}
			err = errRedactionFailed
		}
	}()
	return fn(input), nil
}

func redactText(input string) Result {
	counts := map[Type]int{}
	if input == "" {
		return Result{Text: "", Counts: counts}
	}

	var candidates []span
	collectKnownFormats(input, &candidates)
	collectContextKeywords(input, &candidates)
	collectEntropy(input, &candidates)

	// Order candidates: tier first (all known formats before all context
	// keywords before all entropy-only strings), then priority, then longest,
	// then leftmost, with the placeholder type as a final deterministic
	// tie-break.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		if la, lb := a.end-a.start, b.end-b.start; la != lb {
			return la > lb
		}
		if a.start != b.start {
			return a.start < b.start
		}
		return a.typ < b.typ
	})

	selected := make([]span, 0, len(candidates))
	for _, cand := range candidates {
		if cand.start < 0 || cand.end > len(input) || cand.end <= cand.start {
			continue
		}
		overlaps := false
		for _, acc := range selected {
			if cand.start < acc.end && acc.start < cand.end {
				overlaps = true
				break
			}
		}
		if overlaps {
			continue
		}
		selected = append(selected, cand)
	}

	sort.SliceStable(selected, func(i, j int) bool { return selected[i].start < selected[j].start })

	var b strings.Builder
	b.Grow(len(input))
	pos := 0
	for _, s := range selected {
		b.WriteString(input[pos:s.start])
		b.WriteString(Placeholder(s.typ))
		counts[s.typ]++
		pos = s.end
	}
	b.WriteString(input[pos:])
	return Result{Text: b.String(), Counts: counts}
}

// containsPlaceholder reports whether text already carries one of our
// placeholders. Context rules use it to leave already-redacted text alone so
// Redact is idempotent.
func containsPlaceholder(text string) bool {
	return strings.Contains(text, "[REDACTED:")
}

// trimTrailingURLPunctuation shrinks an end index past sentence punctuation
// that commonly trails a URL or token in prose.
func trimTrailingURLPunctuation(text string, end int) int {
	for end > 0 {
		switch text[end-1] {
		case '.', ',', ';':
			end--
			continue
		}
		break
	}
	return end
}
