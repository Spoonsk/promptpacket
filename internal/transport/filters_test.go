package transport

import (
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
)

func TestHookOptionsReasoningTailLengthDefault2000AndExplicit(t *testing.T) {
	if got := (HookOptions{}).reasoningTailLength(); got != 2000 {
		t.Errorf("default hook reasoningTailLength = %d, want capture default 2000", got)
	}
	eff := config.DefaultEffective()
	if got := (HookOptions{effective: &eff}).reasoningTailLength(); got != 2000 {
		t.Errorf("default effective hook reasoningTailLength = %d, want 2000", got)
	}
	custom := config.DefaultEffective()
	sv := custom.ByKey[config.SettingReasoningTailLength]
	sv.IntValue = 180
	custom.ByKey[config.SettingReasoningTailLength] = sv
	if got := (HookOptions{effective: &custom}).reasoningTailLength(); got != 180 {
		t.Errorf("explicit 180 hook reasoningTailLength = %d, want 180", got)
	}
}

func auditEntry(id, source, session, ts string) logschema.Entry {
	return auditEntryAt(id, source, session, ts, 1)
}

func auditEntryAt(id, source, session, ts string, seq int) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: source, ID: session},
		Sequence:      seq,
		Timestamp:     ts,
		Prompt:        "Synthetic pollution audit prompt SENTINEL-DO-NOT-ECHO",
		Model:         logschema.Model{Name: "GPT-4o", RawID: "gpt-4o"},
	}
}

func TestParseExcludedConversationValues(t *testing.T) {
	valid := []struct {
		raw    string
		source string
		id     string
	}{
		{"opencode/ses_1", "opencode", "ses_1"},
		{" copilot/session-2 ", "copilot", "session-2"},
		{"copilot/session-a/b", "copilot", "session-a/b"},
	}
	for _, tt := range valid {
		got, ok := parseExcludedConversation(tt.raw)
		if !ok {
			t.Errorf("parseExcludedConversation(%q) rejected valid value", tt.raw)
			continue
		}
		if got.Source != tt.source || got.ID != tt.id {
			t.Errorf("parseExcludedConversation(%q) = %q/%q, want %q/%q", tt.raw, got.Source, got.ID, tt.source, tt.id)
		}
	}
	invalid := []string{"", "   ", "/id", "source/", "no-slash", "open code/ses_1", "opencode/ses 1", "opencode/ses\n1", "opencode/\x00"}
	for _, raw := range invalid {
		if _, ok := parseExcludedConversation(raw); ok {
			t.Errorf("parseExcludedConversation(%q) accepted malformed value", raw)
		}
	}
}

func TestFilterPendingEntriesClassifiesAllPollutionCategories(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	staleCutoff := now.Add(-DefaultStaleWindow)
	excluded := map[ConversationKey]bool{
		{Source: "opencode", ID: "ses_excluded"}: true,
	}
	oldTS := staleCutoff.Add(-time.Hour).Format(time.RFC3339Nano)
	staleTS := staleCutoff.Add(-time.Second).Format(time.RFC3339Nano)
	boundaryTS := staleCutoff.Format(time.RFC3339Nano)
	futureTS := now.Add(time.Hour).Format(time.RFC3339Nano)
	freshTS := now.Add(-time.Hour).Format(time.RFC3339Nano)

	excludedOld := auditEntry("excluded-old", "opencode", "ses_excluded", oldTS)
	excludedDup := auditEntryAt("excluded-dup", "opencode", "ses_excluded", freshTS, 2)
	orchestrator := auditEntry("orchestrator", "opencode", "ses_orch", freshTS)
	orchestrator.PromptOrigin = "orchestrator"
	stale := auditEntry("stale", "opencode", "ses_stale", staleTS)
	boundary := auditEntry("boundary", "opencode", "ses_boundary", boundaryTS)
	future := auditEntry("future", "opencode", "ses_future", futureTS)
	fresh := auditEntry("fresh", "opencode", "ses_fresh", freshTS)
	human := auditEntry("human", "copilot", "session-human", freshTS)
	human.PromptOrigin = "human"

	raw := []logschema.Entry{excludedOld, excludedDup, orchestrator, stale, boundary, future, fresh, human}
	kept, report := filterPendingEntries(raw, excluded, now)
	if report.RawEntries != len(raw) || report.KeptEntries != len(kept) {
		t.Fatalf("report raw/kept = %d/%d, want %d/%d", report.RawEntries, report.KeptEntries, len(raw), len(kept))
	}
	if report.ExcludedEntries != 2 || len(report.ExcludedConversations) != 1 || report.ExcludedConversations[0] != (ConversationKey{Source: "opencode", ID: "ses_excluded"}) {
		t.Errorf("excluded report = %+v, want 2 entries and 1 distinct conversation", report)
	}
	if report.OrchestratorEntries != 1 || len(report.OrchestratorConversations) != 1 || report.OrchestratorConversations[0] != (ConversationKey{Source: "opencode", ID: "ses_orch"}) {
		t.Errorf("orchestrator report = %+v", report)
	}
	if report.StaleEntries != 1 {
		t.Errorf("stale count = %d, want 1 (boundary at exact cutoff stays eligible)", report.StaleEntries)
	}
	if report.FutureSkewEntries != 1 {
		t.Errorf("future skew count = %d, want 1", report.FutureSkewEntries)
	}
	if report.DroppedEntries() != 4 {
		t.Errorf("dropped entries = %d, want 4", report.DroppedEntries())
	}
	ids := make([]string, 0, len(kept))
	for _, e := range kept {
		ids = append(ids, e.EntryID)
	}
	if strings.Join(ids, ",") != "boundary,future,fresh,human" {
		t.Errorf("kept entry order = %v, want boundary,future,fresh,human", ids)
	}
}

func TestFilterEntriesGoldenFixtureWithInjectedClockNotTimeBomb(t *testing.T) {
	fixture := goldenRead(t, "internal/transport/testdata/golden/capture-fixture.json")
	entries, err := logschema.ParseStream(fixture)
	if err != nil {
		t.Fatalf("parse golden fixture: %v", err)
	}
	// Fixed clock relative to the static fixture timestamps (2026-12-27T00:00Z
	// / 00:01Z) so the golden fixture never ages into the stale window.
	fixedNow := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	kept, report := filterPendingEntries(entries, nil, fixedNow)
	if len(kept) != len(entries) || report.StaleEntries != 0 || report.FutureSkewEntries != 0 || report.DroppedEntries() != 0 {
		t.Errorf("golden fixture under injected clock: kept=%d report=%+v", len(kept), report)
	}
	// Demonstrate the injectable clock: a clock far later makes the same static
	// fixture stale instead of depending on the wall clock.
	laterNow := fixedNow.Add(31 * 24 * time.Hour)
	keptLater, reportLater := filterPendingEntries(entries, nil, laterNow)
	if len(keptLater) != 0 || reportLater.StaleEntries != len(entries) {
		t.Errorf("golden fixture far-future clock: kept=%d report=%+v", len(keptLater), reportLater)
	}
}

func TestFilterWarningsAreValueFreeCountOnlyWhereRequired(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	raw := []logschema.Entry{
		auditEntry("excluded", "opencode", "ses_excluded", now.Add(-time.Hour).Format(time.RFC3339Nano)),
		auditEntry("orch", "opencode", "ses_orch", now.Add(-time.Hour).Format(time.RFC3339Nano)),
		auditEntry("stale", "opencode", "ses_stale", now.Add(-31*24*time.Hour).Format(time.RFC3339Nano)),
		auditEntry("future", "opencode", "ses_future", now.Add(time.Hour).Format(time.RFC3339Nano)),
		auditEntry("kept", "opencode", "ses_kept", now.Add(-time.Hour).Format(time.RFC3339Nano)),
	}
	raw[1].PromptOrigin = "orchestrator"
	excluded := map[ConversationKey]bool{{Source: "opencode", ID: "ses_excluded"}: true}
	_, report := filterPendingEntries(raw, excluded, now)
	cfg := FilterConfig{Malformed: 2}
	warnings := strings.Join(filterWarnings(report, cfg), "\n")
	for _, want := range []string{
		ExcludeConversationConfigKey,
		"malformed or empty value(s)",
		"skipped 1 pending entries",
		"opencode/ses_excluded",
		"promptOrigin orchestrator",
		"opencode/ses_orch",
		"1 stale pending entries",
		"1 pending entries are timestamped after the current time",
	} {
		if !strings.Contains(warnings, want) {
			t.Errorf("filter warnings missing %q:\n%s", want, warnings)
		}
	}
	// Prompt text is never echoed, and stale/future warnings are count-only
	// (their source/id labels do not appear).
	if strings.Contains(warnings, "SENTINEL-DO-NOT-ECHO") {
		t.Errorf("filter warnings leaked prompt text:\n%s", warnings)
	}
	for _, forbidden := range []string{"ses_stale", "ses_future", "ses_kept"} {
		if strings.Contains(warnings, forbidden) {
			t.Errorf("count-only warning leaked %q:\n%s", forbidden, warnings)
		}
	}
}

func TestFilterWarningSanitizesEntryLabelsAndConfigErrorsFailOpen(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	weird := auditEntry("weird", "open\ncode", "ses\tweird", now.Add(-time.Hour).Format(time.RFC3339Nano))
	weird.PromptOrigin = "orchestrator"
	_, report := filterPendingEntries([]logschema.Entry{weird}, nil, now)
	cfg := FilterConfig{ReadErr: errSentinelForTest{}}
	warnings := strings.Join(filterWarnings(report, cfg), "\n")
	for _, bad := range []string{"\ncode", "\tses", "SENTINEL-DO-NOT-ECHO"} {
		if strings.Contains(warnings, bad) {
			t.Errorf("warning contains un-sanitized or prompt-injected value %q:\n%s", bad, warnings)
		}
	}
	if !strings.Contains(warnings, "open?code/ses?weird") {
		t.Errorf("sanitized conversation label missing:\n%s", warnings)
	}
	if !strings.Contains(warnings, "could not read "+ExcludeConversationConfigKey) {
		t.Errorf("config read error warning missing setting name:\n%s", warnings)
	}
}

func TestFilterOrchestratorEntriesIncludeVsExclude(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	orch := auditEntry("orch", "opencode", "ses_orch_child", now.Add(-time.Hour).Format(time.RFC3339Nano))
	orch.PromptOrigin = "orchestrator"
	orch.Conversation.ParentID = "ses_parent"
	human := auditEntry("human", "opencode", "ses_human", now.Add(-time.Hour).Format(time.RFC3339Nano))
	human.PromptOrigin = "human"

	// Default: orchestrator entry excluded with existing count/source warning.
	keptDefault, reportDefault := filterPendingEntriesWithOptions([]logschema.Entry{orch, human}, nil, now, 30, false)
	if len(keptDefault) != 1 || keptDefault[0].EntryID != "human" || reportDefault.OrchestratorEntries != 1 {
		t.Errorf("default filter kept=%+v report=%+v, want only human and 1 orchestrator dropped", keptDefault, reportDefault)
	}
	warns := strings.Join(filterWarnings(reportDefault, FilterConfig{}), "\n")
	if !strings.Contains(warns, "promptOrigin orchestrator") || !strings.Contains(warns, "opencode/ses_orch_child") {
		t.Errorf("default orchestrator warning missing:\n%s", warns)
	}

	// Opt-in include: orchestrator entries survive with no orchestrator warning.
	keptIncluded, reportIncluded := filterPendingEntriesWithOptions([]logschema.Entry{orch, human}, nil, now, 30, true)
	if len(keptIncluded) != 2 || keptIncluded[0].EntryID != "orch" || keptIncluded[1].EntryID != "human" {
		t.Errorf("include filter kept=%+v report=%+v, want both entries", keptIncluded, reportIncluded)
	}
	if reportIncluded.OrchestratorEntries != 0 || reportIncluded.DroppedEntries() != 0 {
		t.Errorf("include report = %+v, want no orchestrator drops", reportIncluded)
	}
	if w := strings.Join(filterWarnings(reportIncluded, FilterConfig{}), "\n"); strings.Contains(w, "promptOrigin orchestrator") {
		t.Errorf("include filter emitted default orchestrator warning:\n%s", w)
	}

	// Local malformed key warning is value-free naming the key only.
	cfg := FilterConfig{OrchestratorLocal: orchestrator.LocalRules{Malformed: 2, ReadErr: errSentinelForTest{}}}
	localWarn := strings.Join(filterWarnings(FilterReport{}, cfg), "\n")
	for _, want := range []string{orchestrator.LocalSessionRuleConfigKey, "could not read", "2 malformed or empty value(s)"} {
		if !strings.Contains(localWarn, want) {
			t.Errorf("local rule warning missing %q:\n%s", want, localWarn)
		}
	}
}

type errSentinelForTest struct{}

func (errSentinelForTest) Error() string { return "synthetic config read failure" }

func TestFutureSkewEntryNeverUsesReflogToGuessBranch(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	sec := now.Unix()
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", sec-300, "commit (initial): init"),
		syntheticReflogLine("1", "2", sec-200, "checkout: moving from main to feature/x"),
	)
	events, ok := parseHeadReflog(raw)
	if !ok {
		t.Fatal("synthetic reflog did not parse")
	}
	entries := []logschema.Entry{
		entryAt("past", now.Add(-50*time.Second).Format(time.RFC3339Nano)),
		entryAt("future", now.Add(10*time.Minute).Format(time.RFC3339Nano)),
	}
	out := attributeEntriesFromReflogAt(entries, events, true, "feature/x", branchSet("main", "feature/x"), now)
	byID := map[string]logschema.Entry{}
	for _, e := range out {
		byID[e.EntryID] = e
	}
	if got := byID["past"]; got.Branch != "feature/x" || got.BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("past entry = %q/%q, want feature/x/reflog", got.Branch, got.BranchBasis)
	}
	if got := byID["future"]; got.Branch != "" || got.BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("future-skew entry = %q/%q, want unknown (no branch guessed)", got.Branch, got.BranchBasis)
	}
	// Without an injected clock the legacy pure helper keeps its old behavior
	// (used only by pre-existing unit tests); production hooks pass now.
	legacy := attributeEntriesFromReflog(entries, events, true, "feature/x", branchSet("main", "feature/x"))
	for _, e := range legacy {
		if e.EntryID == "future" && e.Branch != "feature/x" {
			t.Errorf("legacy no-clock helper future = %q, want existing feature/x behavior", e.Branch)
		}
	}
}
