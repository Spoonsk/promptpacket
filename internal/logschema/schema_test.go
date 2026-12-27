package logschema

import (
	"encoding/json"
	"strings"
	"testing"
)

func sampleEntry() Entry {
	return Entry{
		SchemaVersion: SchemaVersion,
		EntryID:       "entry-1",
		Conversation:  Conversation{Source: "opencode", ID: "ses_abc"},
		Sequence:      1,
		Timestamp:     "2026-12-26T12:34:56.789Z",
		Prompt:        "Fix the login test using [REDACTED:api-key]",
		Model: Model{
			Name:    "Claude Sonnet",
			Version: "4.5",
			RawID:   "claude-sonnet-4-5-20250929",
		},
	}
}

func TestValidateEntryAcceptsValidEntry(t *testing.T) {
	if err := ValidateEntry(sampleEntry()); err != nil {
		t.Fatalf("valid entry rejected: %v", err)
	}
	unresolved := sampleEntry()
	unresolved.Model = Model{Name: "copilot/auto", RawID: "copilot/auto", Unresolved: true}
	if err := ValidateEntry(unresolved); err != nil {
		t.Fatalf("valid unresolved model rejected: %v", err)
	}
	known := sampleEntry()
	known.Branch = "feature/login"
	known.BranchBasis = BranchBasisReflog
	if err := ValidateEntry(known); err != nil {
		t.Fatalf("valid known branch attribution rejected: %v", err)
	}
	capture := sampleEntry()
	capture.Branch = "feature/capture"
	capture.BranchBasis = BranchBasisCapture
	if err := ValidateEntry(capture); err != nil {
		t.Fatalf("valid capture branch attribution rejected: %v", err)
	}
	explicitUnknown := sampleEntry()
	explicitUnknown.BranchBasis = BranchBasisUnknown
	if err := ValidateEntry(explicitUnknown); err != nil {
		t.Fatalf("explicit unknown branch attribution rejected: %v", err)
	}
	legacy := sampleEntry()
	legacy.SchemaVersion = LegacySchemaVersion
	if err := ValidateEntry(legacy); err != nil {
		t.Fatalf("legacy 0.1 entry rejected: %v", err)
	}
}

func TestValidateEntryRejectsInvalidBranchAttributionWithoutEchoingValues(t *testing.T) {
	const branchSentinel = "SYNTHETIC-BRANCH-VALUE"
	const basisSentinel = "SYNTHETIC-BASIS-VALUE"
	tests := []struct {
		name   string
		branch string
		basis  string
	}{
		{"branch-without-basis", branchSentinel + "/x", ""},
		{"unknown-with-branch", branchSentinel + "/x", BranchBasisUnknown},
		{"reflog-without-branch", "", BranchBasisReflog},
		{"capture-without-branch", "", BranchBasisCapture},
		{"invalid-basis", branchSentinel + "/x", basisSentinel},
		{"branch-leading-whitespace", " " + branchSentinel, BranchBasisReflog},
		{"branch-trailing-whitespace", branchSentinel + " ", BranchBasisReflog},
		{"branch-internal-space", branchSentinel + " x", BranchBasisReflog},
		{"branch-control-char", branchSentinel + "\x7f", BranchBasisReflog},
		{"branch-dotdot", "feature/../x", BranchBasisReflog},
		{"branch-double-slash", "feature//x", BranchBasisReflog},
		{"branch-leading-dash", "-feature", BranchBasisReflog},
		{"branch-trailing-dot", "feature/.", BranchBasisReflog},
		{"branch-lock-component", "feature/x.lock", BranchBasisReflog},
		{"branch-head", "HEAD", BranchBasisReflog},
		{"branch-at-brace", "feature@{1}", BranchBasisReflog},
		{"branch-tilde", "feature~1", BranchBasisReflog},
		{"branch-colon", "feature:1", BranchBasisReflog},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := sampleEntry()
			e.Branch = tt.branch
			e.BranchBasis = tt.basis
			err := ValidateEntry(e)
			if err == nil {
				t.Fatalf("invalid branch attribution accepted")
			}
			if strings.Contains(err.Error(), branchSentinel) || strings.Contains(err.Error(), basisSentinel) {
				t.Errorf("validation error echoes arbitrary branch value: %v", err)
			}
		})
	}
}

func TestBranchAttributionEncodingNeverNullAndLegacyRoundTrips(t *testing.T) {
	known := sampleEntry()
	known.Branch = "feature/x"
	known.BranchBasis = BranchBasisReflog
	knownBody, err := json.Marshal(known)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(knownBody), `"branch":"feature/x"`) || !strings.Contains(string(knownBody), `"branchBasis":"reflog"`) {
		t.Errorf("known branch attribution not encoded: %s", knownBody)
	}
	unknown := sampleEntry()
	unknown.BranchBasis = BranchBasisUnknown
	unknownBody, err := json.Marshal(unknown)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(unknownBody), `"branch":`) {
		t.Errorf("unknown attribution emitted branch key: %s", unknownBody)
	}
	if !strings.Contains(string(unknownBody), `"branchBasis":"unknown"`) {
		t.Errorf("unknown attribution basis missing: %s", unknownBody)
	}
	if strings.Contains(string(unknownBody), "null") || strings.Contains(string(knownBody), "null") {
		t.Errorf("branch attribution emitted null: known=%s unknown=%s", knownBody, unknownBody)
	}
	if len(unknown.Extra) != 0 {
		t.Errorf("known branch fields leaked into Extra: %+v", unknown.Extra)
	}
	// Legacy 0.1 entry without branch fields parses and round-trips unchanged.
	legacyRaw := `{"schemaVersion":"promptreceipts-log/0.1","entryId":"legacy-1","conversation":{"source":"opencode","id":"ses_legacy"},"sequence":1,"timestamp":"2026-12-26T00:00:00Z","prompt":"legacy synthetic prompt","model":{"name":"GPT-4o","rawId":"gpt-4o"}}`
	var legacy Entry
	if err := json.Unmarshal([]byte(legacyRaw), &legacy); err != nil {
		t.Fatalf("legacy 0.1 raw entry: %v", err)
	}
	if legacy.SchemaVersion != LegacySchemaVersion || legacy.Branch != "" || legacy.BranchBasis != "" {
		t.Errorf("legacy entry decode = %+v", legacy)
	}
	if err := ValidateEntry(legacy); err != nil {
		t.Errorf("legacy entry rejected: %v", err)
	}
	legacyOut, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyOut), `"branch`) || strings.Contains(string(legacyOut), "null") {
		t.Errorf("legacy entry roundtrip emitted branch fields or null: %s", legacyOut)
	}
}

func TestSchemaVersionCompatibility(t *testing.T) {
	if SchemaVersion != "promptreceipts-log/0.2" {
		t.Errorf("SchemaVersion = %q, want promptreceipts-log/0.2", SchemaVersion)
	}
	if LegacySchemaVersion != "promptreceipts-log/0.1" {
		t.Errorf("LegacySchemaVersion = %q, want promptreceipts-log/0.1", LegacySchemaVersion)
	}
	if !IsSupportedSchemaVersion(SchemaVersion) || !IsSupportedSchemaVersion(LegacySchemaVersion) {
		t.Errorf("supported schema versions rejected")
	}
	for _, bad := range []string{"", "promptreceipts-log/0.3", "promptreceipts-log/9.9", "other/0.1"} {
		if IsSupportedSchemaVersion(bad) {
			t.Errorf("unsupported schema version %q accepted", bad)
		}
	}
	for _, name := range []string{"@", "cafe", "deadbeef", "refs/heads/foo", "feature/a.b-c"} {
		if !IsValidBranchName(name) {
			t.Errorf("valid git branch name %q rejected", name)
		}
	}
	if IsValidBranchName("HEAD") {
		t.Errorf("reserved HEAD accepted as branch name")
	}
}

func TestValidateEntryRejectsInvalidEntriesWithoutQuotingPrompt(t *testing.T) {
	const sentinel = "SYNTHETIC-PROMPT-VALUE"
	tests := []struct {
		name   string
		mutate func(*Entry)
	}{
		{"schema-version", func(e *Entry) { e.SchemaVersion = "promptreceipts-log/9.9" }},
		{"entry-id", func(e *Entry) { e.EntryID = "" }},
		{"conversation-source", func(e *Entry) { e.Conversation.Source = "" }},
		{"conversation-id", func(e *Entry) { e.Conversation.ID = "" }},
		{"sequence-zero", func(e *Entry) { e.Sequence = 0 }},
		{"timestamp-empty", func(e *Entry) { e.Timestamp = "" }},
		{"timestamp-format", func(e *Entry) { e.Timestamp = "2026-12-26 12:34:56" }},
		{"timestamp-local-offset", func(e *Entry) { e.Timestamp = "2026-12-26T12:34:56+02:00" }},
		{"prompt-empty", func(e *Entry) { e.Prompt = "  " }},
		{"model-name", func(e *Entry) { e.Model.Name = "" }},
		{"model-raw-id", func(e *Entry) { e.Model.RawID = "" }},
		{"unresolved-with-version", func(e *Entry) {
			e.Model.Unresolved = true
			e.Model.Version = "4.5"
		}},
		{"prompt-origin", func(e *Entry) { e.PromptOrigin = "robot" }},
		{"timestamp-basis", func(e *Entry) { e.TimestampBasis = "commit" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := sampleEntry()
			e.Prompt = sentinel
			tt.mutate(&e)
			err := ValidateEntry(e)
			if err == nil {
				t.Fatalf("invalid entry accepted")
			}
			if strings.Contains(err.Error(), sentinel) {
				t.Errorf("validation error quotes prompt text: %v", err)
			}
		})
	}
}

func TestEncodeContainerDeterministic(t *testing.T) {
	entries := []Entry{sampleEntry()}
	entries[0].Prompt = "Compare a < b & c > d"
	body, err := EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	body2, err := EncodeContainer(entries)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(body2) {
		t.Fatalf("encoding not deterministic:\n%s\n%s", body, body2)
	}
	if !strings.HasSuffix(string(body), "\n") {
		t.Errorf("encoded body missing trailing newline: %q", body)
	}
	if !strings.Contains(string(body), "Compare a < b & c > d") {
		t.Errorf("HTML characters escaped: %s", body)
	}
	if !strings.HasPrefix(string(body), `{"entries":[`) {
		t.Errorf("unexpected container shape: %s", body)
	}
	empty, err := EncodeContainer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(empty) != "{\"entries\":[]}\n" {
		t.Errorf("empty container = %q, want {\"entries\":[]}\\n", empty)
	}
	if !strings.HasPrefix(HashNoteBody(body), "sha256:") {
		t.Errorf("hash missing sha256 prefix: %s", HashNoteBody(body))
	}
}

func TestParseStreamSingleAndConcatenatedContainers(t *testing.T) {
	e1 := sampleEntry()
	e2 := sampleEntry()
	e2.EntryID = "entry-2"
	e2.Sequence = 2
	e2.Conversation.ID = "ses_other"
	body1, err := EncodeContainer([]Entry{e1})
	if err != nil {
		t.Fatal(err)
	}
	body2, err := EncodeContainer([]Entry{e2})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseStream(body1)
	if err != nil || len(got) != 1 || got[0].EntryID != "entry-1" {
		t.Fatalf("single container parse = %+v, %v", got, err)
	}
	// Native git notes concatenation separates containers with a blank line.
	combined := append(append([]byte{}, body1...), '\n')
	combined = append(combined, body2...)
	got, err = ParseStream(combined)
	if err != nil || len(got) != 2 || got[0].EntryID != "entry-1" || got[1].EntryID != "entry-2" {
		t.Fatalf("concatenated parse = %+v, %v", got, err)
	}
	empty, err := ParseStream([]byte("{\"entries\":[]}\n"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty container parse = %+v, %v", empty, err)
	}
	blank, err := ParseStream(nil)
	if err != nil || len(blank) != 0 {
		t.Fatalf("blank parse = %+v, %v", blank, err)
	}
}

func TestParseStreamRejectsMalformedInput(t *testing.T) {
	const sentinel = "SYNTHETIC-SECRET-LOOKING"
	cases := []string{
		"not json " + sentinel,
		`[{"schemaVersion":"promptreceipts-log/0.1"}]`,
		`{"notEntries":[]}`,
		`{"entries":null}`,
		`{"entries":"nope"}`,
		`{"entries":[]} trailing`,
	}
	for _, in := range cases {
		_, err := ParseStream([]byte(in))
		if err == nil {
			t.Errorf("malformed input accepted: %q", in)
		}
	}
}

func TestEntryPreservesUnknownOptionalFieldsAndUsageZero(t *testing.T) {
	raw := `{
		"schemaVersion":"promptreceipts-log/0.1",
		"entryId":"e1",
		"conversation":{"source":"opencode","id":"ses_1"},
		"sequence":1,
		"timestamp":"2026-12-26T00:00:00Z",
		"prompt":"do the thing",
		"model":{"name":"GPT-4o","rawId":"gpt-4o"},
		"usage":{"inputTokens":0,"outputTokens":12},
		"futureOptionalField":{"kept":true}
	}`
	var e Entry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if e.Usage == nil || e.Usage.InputTokens == nil || *e.Usage.InputTokens != 0 {
		t.Errorf("usage inputTokens zero not preserved: %+v", e.Usage)
	}
	if e.Usage.OutputTokens == nil || *e.Usage.OutputTokens != 12 {
		t.Errorf("usage outputTokens wrong: %+v", e.Usage)
	}
	out, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["futureOptionalField"]; !ok {
		t.Errorf("unknown optional field dropped: %s", out)
	}
	var usage map[string]int
	if err := json.Unmarshal(m["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage["inputTokens"] != 0 || usage["outputTokens"] != 12 {
		t.Errorf("usage roundtrip wrong: %v", usage)
	}
	if _, ok := usage["cacheReadTokens"]; ok {
		t.Errorf("absent usage field emitted: %v", usage)
	}
}

func TestDedupeAndSort(t *testing.T) {
	a := sampleEntry()
	b := sampleEntry()
	b.EntryID = "entry-2"
	b.Sequence = 2
	c := sampleEntry()
	c.Conversation = Conversation{Source: "copilot", ID: "sess-1"}
	c.EntryID = "e"
	c.Sequence = 1
	dup := a
	dup.Prompt = "different text same triple"
	got := Dedupe([]Entry{a, b, dup, c})
	if len(got) != 3 {
		t.Fatalf("dedupe len = %d, want 3", len(got))
	}
	if got[0].Prompt != a.Prompt {
		t.Errorf("dedupe kept later duplicate instead of first: %q", got[0].Prompt)
	}
	sorted := SortEntries([]Entry{b, a, c})
	if sorted[0].Conversation.Source != "copilot" || sorted[1].EntryID != "entry-1" || sorted[2].EntryID != "entry-2" {
		t.Errorf("unexpected sort order: %+v", sorted)
	}
}
