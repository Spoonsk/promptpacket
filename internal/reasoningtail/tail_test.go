package reasoningtail

import "testing"

func TestTruncateWordBoundaryAndBudgets(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		length int
		want   string
	}{
		{name: "short text unchanged", text: "short reasoning", length: 180, want: "short reasoning"},
		{name: "equal length unchanged", text: "abc", length: 3, want: "abc"},
		{name: "zero keeps whole", text: "abcdef", length: 0, want: "abcdef"},
		{name: "minus one keeps whole", text: "abcdef", length: -1, want: "abcdef"},
		{name: "aligned word boundary keeps last N", text: "alpha beta gamma", length: 10, want: "beta gamma"},
		{name: "window starting at whitespace boundary unchanged", text: "one two three", length: 10, want: " two three"},
		{name: "mid-word start advances past partial leading word", text: "alpha beta gamma", length: 12, want: "beta gamma"},
		{name: "mid-word start in last word has no boundary falls back exact N", text: "foo barbaz", length: 3, want: "baz"},
		{name: "single long token falls back exact N", text: "abcdefghij", length: 4, want: "ghij"},
		{name: "partial word followed by trailing whitespace falls back exact N", text: "foo barbaz   ", length: 5, want: "az   "},
		{name: "long unbroken token with trailing newline falls back exact N", text: "abcdefghij\n", length: 5, want: "ghij\n"},
		{name: "positive one no boundary falls back single rune", text: "abcdef", length: 1, want: "f"},
		{name: "unicode runes", text: "αβγδεζ", length: 2, want: "εζ"},
		{name: "unicode words mid-word", text: "αβγ δεζ ηθι", length: 6, want: "ηθι"},
		{name: "newlines are whitespace boundaries", text: "one\ntwo\nthree", length: 9, want: "two\nthree"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Truncate(tc.text, tc.length)
			if got != tc.want {
				t.Errorf("Truncate(%q, %d) = %q, want %q", tc.text, tc.length, got, tc.want)
			}
			if tc.length > 0 && len([]rune(tc.text)) > tc.length && len([]rune(got)) > tc.length {
				t.Errorf("Truncate(%q, %d) exceeded budget: %d runes", tc.text, tc.length, len([]rune(got)))
			}
		})
	}
}
