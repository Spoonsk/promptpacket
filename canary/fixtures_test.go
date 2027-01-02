package canary_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// canonicalTestPath resolves a path to a canonical absolute form so Windows
// 8.3 short names/symlinks (for example RUNNER~1) compare equal to the long
// path the fixture builder and capture providers use.
func canonicalTestPath(t *testing.T, path string) string {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("absolute path %q: %v", path, err)
	}
	if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
		abs = resolved
	}
	return filepath.Clean(abs)
}

func sameTestPath(t *testing.T, a, b string) bool {
	t.Helper()
	ca := canonicalTestPath(t, a)
	cb := canonicalTestPath(t, b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

const (
	fixtureHumanLineOne     = "CANARY-FIXTURE-MULTILINE-HUMAN-LINE-1"
	fixtureHumanLineTwo     = "CANARY-FIXTURE-MULTILINE-HUMAN-LINE-2"
	fixtureHumanLineThree   = "CANARY-FIXTURE-MULTILINE-HUMAN-LINE-3"
	fixtureLiteralBRMarker  = "CANARY-FIXTURE-LITERAL-BR"
	fixtureOrchestratorMark = "CANARY-FIXTURE-ORCHESTRATOR"
	fixtureSecondCommitMark = "CANARY-FIXTURE-SECOND-COMMIT"
	fixtureLongStartMark    = "CANARY-FIXTURE-LONG-REASONING-START"
	fixtureLongEndMark      = "CANARY-FIXTURE-LONG-REASONING-END"
	fixtureLongPromptMark   = "CANARY-FIXTURE-LONG-REASONING-PROMPT"
	fixtureCaptureFakeKey   = "sk-CORPUSfakeCORPUSfake"
)

var canonicalFixtureFiles = []string{
	"README.md",
	"notes/pr-present.json",
	"notes/second-commit.json",
	"notes/long-reasoning.json",
	"config/orchestrator-opt-in.promptpacket.json",
	"config/orchestrator-local-session.txt",
	"rules/repo-rules.json",
	"rules/rules-samples.txt",
	"rules/corpus-pass.json",
	"rules/corpus-fail.json",
	"rules/org-policy.json",
	"capture/build_capture_fixtures.py",
	"capture/opencode/seed.json",
	"capture/opencode/malformed.txt",
	"capture/copilot-cli/seed.json",
	"capture/copilot-cli/malformed-events.jsonl",
	"capture/claudecode/session.jsonl",
	"capture/claudecode/malformed.jsonl",
	"adversarial/adversarial-packet.json",
}

func fixtureAbsPath(t *testing.T, rel string) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "canary", "fixtures", filepath.FromSlash(rel))
}

func readFixtureBytes(t *testing.T, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(fixtureAbsPath(t, rel))
	if err != nil {
		t.Fatalf("read canary fixture %s: %v", rel, err)
	}
	return data
}

func decodeFixtureJSON(t *testing.T, rel string, out any) {
	t.Helper()
	data := readFixtureBytes(t, rel)
	if !json.Valid(data) {
		t.Fatalf("canary fixture %s is not valid JSON", rel)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode canary fixture %s: %v", rel, err)
	}
}

func fixtureNoteEntries(t *testing.T, rel string) []logschema.Entry {
	t.Helper()
	entries, err := logschema.ParseStream(readFixtureBytes(t, rel))
	if err != nil {
		t.Fatalf("canary note fixture %s is not a valid note container: %v", rel, err)
	}
	if len(entries) == 0 {
		t.Fatalf("canary note fixture %s has no entries", rel)
	}
	for _, entry := range entries {
		if err := logschema.ValidateEntry(entry); err != nil {
			t.Fatalf("canary note fixture %s entry %q is invalid: %v", rel, entry.EntryID, err)
		}
	}
	return entries
}

func TestCanaryFixtureTreePresentUTF8AndSynthetic(t *testing.T) {
	root := filepath.Join(repoRoot(t), "canary", "fixtures")
	expected := map[string]bool{}
	for _, rel := range canonicalFixtureFiles {
		expected[rel] = true
		full := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			t.Errorf("canonical canary fixture %s is missing: %v", rel, err)
			continue
		}
		data, err := os.ReadFile(full)
		if err != nil {
			t.Errorf("read canonical canary fixture %s: %v", rel, err)
			continue
		}
		if !utf8.Valid(data) {
			t.Errorf("canonical canary fixture %s is not valid UTF-8", rel)
		}
		lower := strings.ToLower(string(data))
		if !strings.Contains(lower, "synthetic") && !strings.Contains(lower, "fake") && !strings.Contains(lower, "canary") {
			t.Errorf("canonical canary fixture %s lacks a synthetic/fake/canary marker", rel)
		}
	}
	var actual []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		actual = append(actual, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk canary fixtures: %v", err)
	}
	for _, rel := range actual {
		if !expected[rel] {
			t.Errorf("unexpected file under canary/fixtures (update the fixture README/test list): %s", rel)
		}
	}

	// Every *.json fixture must parse as JSON (jsonl templates are checked line-wise).
	for _, rel := range canonicalFixtureFiles {
		if !strings.HasSuffix(rel, ".json") {
			continue
		}
		data := readFixtureBytes(t, rel)
		if !json.Valid(data) {
			t.Errorf("canary fixture %s is not valid JSON", rel)
		}
	}

	// Note fixtures: required synthetic markers, fields and synthetic secret hygiene.
	present := fixtureNoteEntries(t, "notes/pr-present.json")
	if len(present) != 2 {
		t.Fatalf("notes/pr-present.json entries = %d, want 2 (human multi-line + orchestrator)", len(present))
	}
	human, orch := present[0], present[1]
	for _, marker := range []string{fixtureHumanLineOne, fixtureHumanLineTwo, fixtureHumanLineThree, fixtureLiteralBRMarker, "<br>"} {
		if !strings.Contains(human.Prompt, marker) {
			t.Errorf("pr-present human prompt missing marker %q", marker)
		}
	}
	if !strings.Contains(human.Prompt, "\n") {
		t.Errorf("pr-present human prompt must be multi-line (contain a newline)")
	}
	if human.PromptOrigin != "human" {
		t.Errorf("pr-present human promptOrigin = %q, want human", human.PromptOrigin)
	}
	if human.Conversation.Source != "opencode" || human.Conversation.ID != "ses_canary1" {
		t.Errorf("pr-present human conversation = %+v, want opencode/ses_canary1", human.Conversation)
	}
	if orch.PromptOrigin != "orchestrator" {
		t.Errorf("pr-present orchestrator promptOrigin = %q, want orchestrator", orch.PromptOrigin)
	}
	if orch.Conversation.ParentID != "ses_canary1" || orch.Conversation.ID != "ses_canary2" || orch.Conversation.Source != "opencode" {
		t.Errorf("pr-present orchestrator conversation = %+v, want opencode/ses_canary2 with parentId ses_canary1", orch.Conversation)
	}
	if !strings.Contains(orch.Prompt, fixtureOrchestratorMark) {
		t.Errorf("pr-present orchestrator prompt missing marker %q", fixtureOrchestratorMark)
	}

	second := fixtureNoteEntries(t, "notes/second-commit.json")
	if len(second) != 1 {
		t.Fatalf("notes/second-commit.json entries = %d, want 1", len(second))
	}
	if !strings.Contains(second[0].Prompt, fixtureSecondCommitMark) {
		t.Errorf("second-commit prompt missing marker %q", fixtureSecondCommitMark)
	}
	if second[0].Conversation.ID != human.Conversation.ID || second[0].Conversation.Source != human.Conversation.Source {
		t.Errorf("second-commit conversation = %+v, want same synthetic conversation as pr-present human entry", second[0].Conversation)
	}
	if second[0].Sequence <= human.Sequence {
		t.Errorf("second-commit sequence = %d, want > %d", second[0].Sequence, human.Sequence)
	}

	longReasoning := fixtureNoteEntries(t, "notes/long-reasoning.json")
	if len(longReasoning) != 1 {
		t.Fatalf("notes/long-reasoning.json entries = %d, want 1", len(longReasoning))
	}
	tail := longReasoning[0].ReasoningTail
	for _, want := range []string{fixtureLongStartMark, fixtureLongEndMark, "\n"} {
		if !strings.Contains(tail, want) {
			t.Errorf("long-reasoning tail missing %q", want)
		}
	}
	if !strings.Contains(longReasoning[0].Prompt, fixtureLongPromptMark) {
		t.Errorf("long-reasoning prompt missing marker %q", fixtureLongPromptMark)
	}
	if len([]rune(tail)) <= 1000 {
		t.Errorf("long-reasoning tail runes = %d, want > 1000 so table(<=1000) and list(500) display limits truncate it", len([]rune(tail)))
	}

	// Config fixture: repo config shape + local exact-session note.
	var repoConfig struct {
		ReviewSkill *bool `json:"reviewSkill"`
		Settings    struct {
			OrchestratorPromptCapture *bool `json:"orchestratorPromptCapture"`
		} `json:"settings"`
		OrchestratorCaptureRules []struct {
			Source    string `json:"source"`
			SessionID string `json:"sessionId"`
		} `json:"orchestratorCaptureRules"`
	}
	decodeFixtureJSON(t, "config/orchestrator-opt-in.promptpacket.json", &repoConfig)
	if repoConfig.Settings.OrchestratorPromptCapture == nil || !*repoConfig.Settings.OrchestratorPromptCapture {
		t.Errorf("config fixture must set settings.orchestratorPromptCapture true")
	}
	if len(repoConfig.OrchestratorCaptureRules) != 1 ||
		repoConfig.OrchestratorCaptureRules[0].Source != "opencode" ||
		repoConfig.OrchestratorCaptureRules[0].SessionID != "ses_canary_orch_child" {
		t.Errorf("config fixture orchestratorCaptureRules = %+v, want one opencode/ses_canary_orch_child rule", repoConfig.OrchestratorCaptureRules)
	}
	localNote := string(readFixtureBytes(t, "config/orchestrator-local-session.txt"))
	for _, want := range []string{"promptpacket.captureOrchestratorSession", "opencode/ses_canary_orch_child"} {
		if !strings.Contains(localNote, want) {
			t.Errorf("local session note missing %q", want)
		}
	}

	// Rules / corpus / policy fixtures.
	var rulesFile struct {
		SchemaVersion string `json:"schemaVersion"`
		Rules         []struct {
			ID      string `json:"id"`
			Pattern string `json:"pattern"`
			Type    string `json:"type"`
		} `json:"rules"`
	}
	decodeFixtureJSON(t, "rules/repo-rules.json", &rulesFile)
	if rulesFile.SchemaVersion != "promptpacket-rules/0.1" || len(rulesFile.Rules) != 1 {
		t.Errorf("repo-rules fixture schema/rules = %q/%d, want promptpacket-rules/0.1 with 1 rule", rulesFile.SchemaVersion, len(rulesFile.Rules))
	} else {
		rule := rulesFile.Rules[0]
		if rule.Type != "token" || !strings.Contains(rule.Pattern, "CANARYRULE_") {
			t.Errorf("repo-rules fixture rule = %+v, want a CANARYRULE_ token rule", rule)
		}
	}
	samples := string(readFixtureBytes(t, "rules/rules-samples.txt"))
	for _, want := range []string{"CANARYRULE_FAKEAAAAAAAA", "Synthetic fake"} {
		if !strings.Contains(samples, want) {
			t.Errorf("rules-samples fixture missing %q", want)
		}
	}
	var corpusPass, corpusFail struct {
		Cases []struct {
			ID                   string         `json:"id"`
			Category             string         `json:"category"`
			Prompt               string         `json:"prompt"`
			ExpectedPlaceholders map[string]int `json:"expectedPlaceholders"`
			SyntheticSecrets     []string       `json:"syntheticSecrets"`
		} `json:"cases"`
	}
	decodeFixtureJSON(t, "rules/corpus-pass.json", &corpusPass)
	decodeFixtureJSON(t, "rules/corpus-fail.json", &corpusFail)
	if len(corpusPass.Cases) < 2 {
		t.Errorf("corpus-pass fixture cases = %d, want at least a rule-only and a built-in case", len(corpusPass.Cases))
	}
	for _, c := range corpusPass.Cases {
		if c.ID == "" || !strings.Contains(strings.ToLower(c.Category), "near-misses") && len(c.ExpectedPlaceholders) == 0 {
			t.Errorf("corpus-pass case %q lacks required expectation fields", c.ID)
		}
	}
	if len(corpusFail.Cases) != 1 || corpusFail.Cases[0].ID == "" || len(corpusFail.Cases[0].ExpectedPlaceholders) == 0 {
		t.Errorf("corpus-fail fixture must carry exactly one valid secret-bearing case with expectations: %+v", corpusFail.Cases)
	}
	var policy struct {
		SchemaVersion string                    `json:"schemaVersion"`
		Settings      map[string]map[string]any `json:"settings"`
	}
	decodeFixtureJSON(t, "rules/org-policy.json", &policy)
	if policy.SchemaVersion != "promptpacket-policy/0.1" {
		t.Errorf("org-policy fixture schemaVersion = %q, want promptpacket-policy/0.1", policy.SchemaVersion)
	}
	if _, ok := policy.Settings["orchestratorPromptCapture"]; !ok {
		t.Errorf("org-policy fixture missing orchestratorPromptCapture bound")
	}
	if _, ok := policy.Settings["reasoningTailLength"]; !ok {
		t.Errorf("org-policy fixture missing reasoningTailLength bound")
	}

	// Capture fixtures: seeds carry runtime placeholders and synthetic markers.
	opencodeSeed := string(readFixtureBytes(t, "capture/opencode/seed.json"))
	for _, want := range []string{"ses_canary_orch_child", "CANARY-CAPTURE-OPENCODE", "CANARY-CAPTURE-OPENCODE-ORCH", "@REPO_ROOT@", "@NOW_MS@", fixtureCaptureFakeKey, "ghp_CORPUSfakeCORPUSfakeCORPUSfake"} {
		if !strings.Contains(opencodeSeed, want) {
			t.Errorf("opencode capture seed missing %q", want)
		}
	}
	copilotSeed := string(readFixtureBytes(t, "capture/copilot-cli/seed.json"))
	for _, want := range []string{"canary-copilot-session", "CANARY-CAPTURE-COPILOTCLI", "CANARY-CAPTURE-COPILOTCLI-SECOND", "CANARY-CAPTURE-COPILOTCLI-REASONING", "@REPO_ROOT@", "@NOW_ISO@", fixtureCaptureFakeKey} {
		if !strings.Contains(copilotSeed, want) {
			t.Errorf("copilot-cli capture seed missing %q", want)
		}
	}
	claudeTemplate := string(readFixtureBytes(t, "capture/claudecode/session.jsonl"))
	for _, want := range []string{"ses_canary_claude_001", "CANARY-CAPTURE-CLAUDECODE", "CANARY-CAPTURE-CLAUDECODE-REASONING", "@REPO_ROOT@", "@NOW_ISO@", fixtureCaptureFakeKey} {
		if !strings.Contains(claudeTemplate, want) {
			t.Errorf("claudecode capture template missing %q", want)
		}
	}
	for _, rel := range []string{"capture/claudecode/session.jsonl", "capture/claudecode/malformed.jsonl", "capture/copilot-cli/malformed-events.jsonl"} {
		lines := strings.Split(strings.TrimRight(string(readFixtureBytes(t, rel)), "\n"), "\n")
		if len(lines) < 2 {
			t.Errorf("capture fixture %s has %d lines, want at least 2", rel, len(lines))
		}
	}
	validClaudeLines := strings.Split(strings.TrimRight(claudeTemplate, "\n"), "\n")
	for i, line := range validClaudeLines {
		if !json.Valid([]byte(line)) {
			t.Errorf("claudecode session.jsonl line %d is not valid JSON", i+1)
		}
	}
	malformedClaude := strings.Split(strings.TrimRight(string(readFixtureBytes(t, "capture/claudecode/malformed.jsonl")), "\n"), "\n")
	if len(malformedClaude) < 2 || !json.Valid([]byte(malformedClaude[0])) || json.Valid([]byte(malformedClaude[len(malformedClaude)-1])) {
		t.Errorf("claudecode malformed fixture must start with a valid line and end with a malformed JSONL line")
	}
	malformedEvents := strings.Split(strings.TrimRight(string(readFixtureBytes(t, "capture/copilot-cli/malformed-events.jsonl")), "\n"), "\n")
	if len(malformedEvents) < 2 || !json.Valid([]byte(malformedEvents[0])) || json.Valid([]byte(malformedEvents[len(malformedEvents)-1])) {
		t.Errorf("copilot-cli malformed-events fixture must have valid leading events and a malformed line")
	}

	// Adversarial fixture is an exact mirror of the canonical synthetic packet.
	canonical := readRepoText(t, "internal/reviewtable/testdata/adversarial-packet.json")
	mirrored := readRepoText(t, "canary/fixtures/adversarial/adversarial-packet.json")
	if canonical != mirrored {
		t.Errorf("canary/fixtures/adversarial/adversarial-packet.json must be an exact copy of internal/reviewtable/testdata/adversarial-packet.json")
	}
}

func runReviewTable(t *testing.T, env []string, dir string, args ...string) procResult {
	t.Helper()
	return runProcess(canaryBinary, dir, env, append([]string{"review-table"}, args...)...)
}

func TestCanaryFixtureNotesRenderWithCurrentBinary(t *testing.T) {
	_, env := newRunEnv(t)
	dir := newSeedRepo(t, env)
	base := commitFiles(t, dir, env, "Canary fixture base", map[string]string{"base.txt": "synthetic base\n"})
	first := commitFiles(t, dir, env, "Canary fixture first commit", map[string]string{"first.txt": "synthetic first\n"})
	second := commitFiles(t, dir, env, "Canary fixture second commit", map[string]string{"second.txt": "synthetic second\n"})
	presentPath := fixtureAbsPath(t, "notes/pr-present.json")
	secondPath := fixtureAbsPath(t, "notes/second-commit.json")
	gitOK(t, dir, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", presentPath, first)
	gitOK(t, dir, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", secondPath, second)

	firstOnly := runReviewTable(t, env, dir, "--table-only", base+".."+first)
	if firstOnly.code != 0 {
		t.Fatalf("review-table present fixture first commit exit = %d; stderr:\n%s", firstOnly.code, firstOnly.stderr)
	}
	mdFirst := firstOnly.stdout
	containsAll(t, "present fixture first-commit markdown", mdFirst, []string{
		"# promptpacket review table",
		"Log state: **present**",
		"2 entries across 2 conversation(s)",
		"| Conversation (short) | Origin | Prompt (redacted, quoted data) | Model |",
		"| opencode/ses_canary1 | human |",
		"| opencode/ses_canary2 | orchestrator |",
		fixtureHumanLineOne + " synthetic fake line one (never real data)<br>" + fixtureHumanLineTwo,
		fixtureLiteralBRMarker + " (never real data)<br>" + fixtureHumanLineThree,
		"&lt;br&gt;",
		fixtureOrchestratorMark,
	})
	containsNone(t, "present fixture first-commit markdown", mdFirst, []string{
		"literal <br>",
		"## Acceptance criteria",
		"## Findings",
		"## Verdict",
	})
	if strings.Contains(mdFirst, "line one (never real data)\nCANARY-FIXTURE-MULTILINE-HUMAN-LINE-2") {
		t.Errorf("present fixture rendered a raw newline inside a table cell instead of <br>:\n%s", mdFirst)
	}

	combined := runReviewTable(t, env, dir, "--table-only", base+".."+second)
	if combined.code != 0 {
		t.Fatalf("review-table present+second-commit fixture exit = %d; stderr:\n%s", combined.code, combined.stderr)
	}
	mdCombined := combined.stdout
	containsAll(t, "present+second commit markdown", mdCombined, []string{
		"Log state: **present**",
		"3 entries across 2 conversation(s)",
		"| Conversation (short) | Origin | Prompt (redacted, quoted data) | Model |",
		"| opencode/ses_canary1 | human |",
		"| opencode/ses_canary2 | orchestrator |",
		fixtureHumanLineOne,
		fixtureOrchestratorMark,
		fixtureSecondCommitMark,
		"&lt;br&gt;",
	})
	containsNone(t, "present+second commit markdown", mdCombined, []string{
		"literal <br>",
		"## Acceptance criteria",
		"## Findings",
		"## Verdict",
	})

	// Long reasoning tail: default table/list display truncation hides the START
	// marker, keeps the tail END marker, emits <br> line breaks for the tail
	// newlines, and --json keeps the full stored tail.
	longDir := newSeedRepo(t, env)
	longBase := commitFiles(t, longDir, env, "Canary long reasoning base", map[string]string{"base.txt": "synthetic base\n"})
	longHead := commitFiles(t, longDir, env, "Canary long reasoning commit", map[string]string{"long.txt": "synthetic long\n"})
	gitOK(t, longDir, env, "notes", "--ref", "refs/notes/promptpacket", "add", "-F", fixtureAbsPath(t, "notes/long-reasoning.json"), longHead)
	table := runReviewTable(t, env, longDir, "--table-only", longBase+".."+longHead)
	if table.code != 0 {
		t.Fatalf("review-table long-reasoning fixture exit = %d; stderr:\n%s", table.code, table.stderr)
	}
	containsAll(t, "long-reasoning table markdown", table.stdout, []string{
		"| Conversation (short) | Prompt (redacted, quoted data) | Model | Reasoning tail |",
		fixtureLongPromptMark,
		fixtureLongEndMark,
		"<br>",
	})
	containsNone(t, "long-reasoning table markdown", table.stdout, []string{fixtureLongStartMark})
	list := runReviewTable(t, env, longDir, "--table-only", "--view", "list", longBase+".."+longHead)
	if list.code != 0 {
		t.Fatalf("review-table --view list long-reasoning fixture exit = %d; stderr:\n%s", list.code, list.stderr)
	}
	containsAll(t, "long-reasoning list markdown", list.stdout, []string{"**Reasoning tail:**", fixtureLongEndMark, "<br>"})
	containsNone(t, "long-reasoning list markdown", list.stdout, []string{fixtureLongStartMark})
	jsonRes := runReviewTable(t, env, longDir, "--json", longBase+".."+longHead)
	if jsonRes.code != 0 {
		t.Fatalf("review-table --json long-reasoning fixture exit = %d; stderr:\n%s", jsonRes.code, jsonRes.stderr)
	}
	var report struct {
		Rows []struct {
			ReasoningTail string `json:"reasoningTail"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(jsonRes.stdout), &report); err != nil {
		t.Fatalf("review-table --json output not JSON: %v\n%s", err, jsonRes.stdout)
	}
	if len(report.Rows) != 1 || !strings.Contains(report.Rows[0].ReasoningTail, fixtureLongStartMark) || !strings.Contains(report.Rows[0].ReasoningTail, fixtureLongEndMark) {
		t.Errorf("review-table --json must keep the full stored reasoning tail with start+end markers; rows=%+v", report.Rows)
	}
}

func TestCanaryFixtureConfigLoadsWithBinary(t *testing.T) {
	_, env := newRunEnv(t)
	dir := newSeedRepo(t, env)
	config := string(readFixtureBytes(t, "config/orchestrator-opt-in.promptpacket.json"))
	commitFiles(t, dir, env, "Canary orchestrator opt-in fixture", map[string]string{".promptpacket.json": config})
	res := runProcess(canaryBinary, dir, env, "config", "--json")
	if res.code != 0 {
		t.Fatalf("promptpacket config --json rejected the orchestrator opt-in fixture (exit %d):\n%s", res.code, res.stderr)
	}
	var report struct {
		Settings []struct {
			Key    string `json:"key"`
			Value  any    `json:"value"`
			Source string `json:"source"`
		} `json:"settings"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
		t.Fatalf("promptpacket config --json output not JSON: %v\n%s", err, res.stdout)
	}
	found := false
	for _, setting := range report.Settings {
		if setting.Key != "orchestratorPromptCapture" {
			continue
		}
		found = true
		value, ok := setting.Value.(bool)
		if !ok || !value || setting.Source != "repo" {
			t.Errorf("orchestratorPromptCapture effective value/source = %v/%q, want true/repo", setting.Value, setting.Source)
		}
	}
	if !found {
		t.Errorf("promptpacket config --json did not report orchestratorPromptCapture")
	}
}

func TestCanaryFixtureRulesAndCorpusThroughBinary(t *testing.T) {
	_, env := newRunEnv(t)
	dir := newSeedRepo(t, env)
	rules := string(readFixtureBytes(t, "rules/repo-rules.json"))
	commitFiles(t, dir, env, "Canary repo rules fixture", map[string]string{".promptpacket-rules.json": rules})

	rulesTest := runProcess(canaryBinary, dir, env, "rules", "test",
		fixtureAbsPath(t, "rules/repo-rules.json"), fixtureAbsPath(t, "rules/rules-samples.txt"), "--json")
	if rulesTest.code != 0 {
		t.Fatalf("rules test rejected the canary rules/samples fixtures (exit %d):\n%s", rulesTest.code, rulesTest.stderr)
	}
	containsAll(t, "rules test fixture report", rulesTest.stdout, []string{
		"promptpacket-rules-test/0.1",
		"canary-rule-low-entropy-token",
		`"token": 1`,
	})
	containsNone(t, "rules test fixture report", rulesTest.stdout, []string{"CANARYRULE_FAKEAAAAAAAA"})

	pass := runProcess(canaryBinary, dir, env, "rules", "test", "--corpus", fixtureAbsPath(t, "rules/corpus-pass.json"), "--json")
	if pass.code != 0 {
		t.Fatalf("rules test --corpus corpus-pass.json exit = %d, want 0:\nstdout:\n%s\nstderr:\n%s", pass.code, pass.stdout, pass.stderr)
	}
	containsAll(t, "corpus-pass report", pass.stdout, []string{
		"promptpacket-rules-test-corpus/0.1",
		`"passed": true`,
		"canary-rules/low-entropy-token",
	})
	containsNone(t, "corpus-pass report", pass.stdout, []string{"CANARYRULE_FAKEAAAAAAAA", fixtureCaptureFakeKey})

	fail := runProcess(canaryBinary, dir, env, "rules", "test", "--corpus", fixtureAbsPath(t, "rules/corpus-fail.json"))
	if fail.code != 1 {
		t.Fatalf("rules test --corpus corpus-fail.json exit = %d, want 1 (the fixture is intentionally unsatisfiable):\nstdout:\n%s\nstderr:\n%s", fail.code, fail.stdout, fail.stderr)
	}
	containsAll(t, "corpus-fail output", fail.stdout, []string{
		"canary-rules/intentional-fail-case",
		"canary-rules/fail-intentional",
	})
	containsNone(t, "corpus-fail output", fail.stdout+fail.stderr, []string{"CANARYRULEMISS_FAKEAAAAAAAA"})
}

func TestCanaryFixtureCaptureSeedsBuildAndStaySynthetic(t *testing.T) {
	python := findPython(t)
	_, env := newRunEnv(t)
	outDir := t.TempDir()
	repoDir := t.TempDir()
	builder := fixtureAbsPath(t, "capture/build_capture_fixtures.py")
	res := runProcess(python, "", env, builder, "--out", outDir, "--repo-root", repoDir, "--now", "2027-01-02T00:00:00Z")
	if res.code != 0 {
		t.Fatalf("build_capture_fixtures.py exit = %d:\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
	}
	containsAll(t, "capture builder output", res.stdout, []string{
		"opencode.db",
		"session-store.db",
		"ses_canary_claude_001.jsonl",
	})

	opencodeDB := filepath.Join(outDir, "opencode", "opencode.db")
	copilotDB := filepath.Join(outDir, "copilot-cli", "session-store.db")
	events := filepath.Join(outDir, "copilot-cli", "session-state", "canary-copilot-session", "events.jsonl")
	for _, path := range []string{opencodeDB, copilotDB, events} {
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			t.Errorf("built capture fixture %s is missing or empty: %v", path, err)
		}
	}

	// Claude Code JSONL: placeholders rewritten, cwd matches the temp repo root,
	// timestamp is a valid runtime RFC 3339 timestamp and no placeholder leaks.
	var claudePaths []string
	walkErr := filepath.Walk(outDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && filepath.Base(path) == "ses_canary_claude_001.jsonl" {
			claudePaths = append(claudePaths, path)
		}
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk built capture fixtures: %v", walkErr)
	}
	if len(claudePaths) != 1 {
		t.Fatalf("built claudecode project transcript count = %d, want 1 under %s", len(claudePaths), outDir)
	}
	claudeText := strings.ReplaceAll(string(mustReadFile(t, claudePaths[0])), "\r\n", "\n")
	containsNone(t, "built claudecode transcript", claudeText, []string{"@REPO_ROOT@", "@NOW_ISO@", "@NOW_MS@"})
	containsAll(t, "built claudecode transcript", claudeText, []string{"CANARY-CAPTURE-CLAUDECODE", "CANARY-CAPTURE-CLAUDECODE-REASONING", fixtureCaptureFakeKey})
	for i, line := range strings.Split(strings.TrimRight(claudeText, "\n"), "\n") {
		var record struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Cwd       string `json:"cwd"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("built claudecode line %d not JSON: %v", i+1, err)
		}
		if record.Type == "" || !sameTestPath(t, record.Cwd, repoDir) {
			t.Errorf("built claudecode line %d type/cwd = %q/%q, want non-empty type and cwd matching %q (canonical %q)",
				i+1, record.Type, record.Cwd, repoDir, canonicalTestPath(t, repoDir))
		}
		if _, err := time.Parse(time.RFC3339Nano, record.Timestamp); err != nil {
			t.Errorf("built claudecode line %d timestamp %q is not RFC 3339: %v", i+1, record.Timestamp, err)
		}
	}

	// SQLite databases: run a small stdlib sqlite3 assertion script. Paths are
	// compared canonically so Windows short names/symlinks match the long path
	// resolved by the builder while keeping the same-root assertion.
	script := `import json, os, sqlite3, sys
opencode_db, copilot_db, events_path, repo_root = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
def same_path(a, b):
    return os.path.normcase(os.path.realpath(a)) == os.path.normcase(os.path.realpath(b))
db = sqlite3.connect(opencode_db)
sessions = db.execute("SELECT id, IFNULL(parent_id, ''), directory, title FROM session_v2 ORDER BY id").fetchall()
ids = {row[0]: row for row in sessions}
assert "ses_canary_capture" in ids and "ses_canary_orch_child" in ids, ids
assert ids["ses_canary_orch_child"][1] == "ses_canary_capture", ids["ses_canary_orch_child"]
for row in sessions:
    assert same_path(row[2], repo_root), (row[2], repo_root)
    assert "@" not in row[2], row[2]
messages = db.execute("SELECT data, time_created FROM session_message ORDER BY seq").fetchall()
joined = "\n".join(m[0] for m in messages)
assert "CANARY-CAPTURE-OPENCODE" in joined and "CANARY-CAPTURE-OPENCODE-ORCH" in joined, joined
assert "sk-CORPUSfakeCORPUSfake" in joined, joined
assert "@NOW" not in joined and "@REPO_ROOT@" not in joined, joined
for data, created in messages:
    json.loads(data)
    assert int(created) > 0, created
db.close()
db = sqlite3.connect(copilot_db)
sessions = db.execute("SELECT id, cwd FROM sessions").fetchall()
assert len(sessions) == 1 and sessions[0][0] == "canary-copilot-session" and same_path(sessions[0][1], repo_root), sessions
turns = db.execute("SELECT turn_index, user_message, timestamp FROM turns ORDER BY turn_index").fetchall()
assert len(turns) == 2, turns
joined = "\n".join(t[1] for t in turns)
assert "CANARY-CAPTURE-COPILOTCLI" in joined and "CANARY-CAPTURE-COPILOTCLI-SECOND" in joined, joined
assert "sk-CORPUSfakeCORPUSfake" in joined, joined
assert "@NOW" not in joined and "@REPO_ROOT@" not in joined, joined
files = db.execute("SELECT file_path, tool_name FROM session_files").fetchall()
assert files and files[0][0] == "src/canary_synthetic_example.go", files
usage = db.execute("SELECT turn_index, model, reasoning_effort FROM assistant_usage_events ORDER BY turn_index").fetchall()
assert len(usage) == 2 and usage[0][1] == "synthetic/canary-model", usage
db.close()
with open(events_path, "r", encoding="utf-8") as handle:
    lines = [json.loads(line) for line in handle if line.strip()]
assert len(lines) == 4, lines
assert lines[0]["type"] == "user.message" and lines[1]["type"] == "assistant.message", lines
assert "CANARY-CAPTURE-COPILOTCLI-REASONING" in lines[1]["data"]["reasoningText"], lines[1]
print("capture fixtures verified")
`
	scriptFile := writeFile(t, t.TempDir(), "verify_capture_fixtures.py", script)
	verify := runProcess(python, "", env, scriptFile, opencodeDB, copilotDB, events, repoDir)
	if verify.code != 0 || !strings.Contains(verify.stdout, "capture fixtures verified") {
		t.Fatalf("capture fixture verification failed (exit %d):\nstdout:\n%s\nstderr:\n%s", verify.code, verify.stdout, verify.stderr)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func readCapturePendingEntries(t *testing.T, repoDir string) []logschema.Entry {
	t.Helper()
	data := mustReadFile(t, filepath.Join(repoDir, ".git", "promptpacket", "pending.json"))
	entries, err := logschema.ParseStream(data)
	if err != nil {
		t.Fatalf("parse capture pending spool: %v", err)
	}
	return entries
}

func TestCanaryCaptureFixturesConsumedByBinary(t *testing.T) {
	python := findPython(t)
	runTemp, baseEnv := newRunEnv(t)
	defer assertTempClean(t, runTemp)
	builder := fixtureAbsPath(t, "capture/build_capture_fixtures.py")

	start := func(t *testing.T) (repoDir, outDir string, env []string) {
		t.Helper()
		fakeHome := t.TempDir()
		env = withEnv(baseEnv, map[string]string{
			"HOME":            fakeHome,
			"USERPROFILE":     fakeHome,
			"XDG_CONFIG_HOME": filepath.Join(fakeHome, ".config"),
		})
		repoDir = newSeedRepo(t, env)
		outDir = t.TempDir()
		built := runProcess(python, "", env, builder, "--out", outDir, "--repo-root", repoDir, "--now", "2027-01-02T00:00:00Z")
		if built.code != 0 {
			t.Fatalf("capture fixture builder exit = %d:\n%s\n%s", built.code, built.stdout, built.stderr)
		}
		inited := runProcess(canaryBinary, repoDir, env, "init", "--no-review-skill", "--accept-public-repo", filepath.Base(repoDir))
		if inited.code != 0 {
			t.Fatalf("promptpacket init in capture fixture repo exit = %d:\n%s\n%s", inited.code, inited.stdout, inited.stderr)
		}
		return repoDir, outDir, env
	}
	captureJSON := func(t *testing.T, repoDir string, env []string, args ...string) procResult {
		t.Helper()
		return runProcess(canaryBinary, repoDir, env, append([]string{"capture"}, args...)...)
	}
	decodeCaptured := func(t *testing.T, res procResult) int {
		t.Helper()
		if res.code != 0 {
			t.Fatalf("capture exit = %d:\nstdout: %s\nstderr: %s", res.code, res.stdout, res.stderr)
		}
		var rep struct {
			CapturedEntries int `json:"capturedEntries"`
		}
		if err := json.Unmarshal([]byte(res.stdout), &rep); err != nil {
			t.Fatalf("capture --json output not JSON: %v\n%s", err, res.stdout)
		}
		return rep.CapturedEntries
	}

	t.Run("opencode seed capture redacts and preserves synthetic marker", func(t *testing.T) {
		repoDir, outDir, env := start(t)
		capEnv := withEnv(env, map[string]string{"OPENCODE_DB": filepath.Join(outDir, "opencode", "opencode.db")})
		dry := captureJSON(t, repoDir, capEnv, "--dry-run", "--json")
		if got := decodeCaptured(t, dry); got != 1 {
			t.Errorf("opencode dry-run capturedEntries = %d, want 1", got)
		}
		containsNone(t, "opencode dry-run output", dry.stdout+dry.stderr, []string{fixtureCaptureFakeKey, "CANARY-CAPTURE-OPENCODE synthetic fake human prompt"})
		real := captureJSON(t, repoDir, capEnv, "--json")
		if got := decodeCaptured(t, real); got != 1 {
			t.Errorf("opencode capture capturedEntries = %d, want 1", got)
		}
		entries := readCapturePendingEntries(t, repoDir)
		if len(entries) != 1 || entries[0].Conversation.ID != "ses_canary_capture" {
			t.Fatalf("opencode pending entries = %+v, want one ses_canary_capture entry", entries)
		}
		containsAll(t, "opencode pending entry", entries[0].Prompt, []string{"CANARY-CAPTURE-OPENCODE", "[REDACTED:api-key]"})
		containsNone(t, "opencode pending entry", entries[0].Prompt, []string{fixtureCaptureFakeKey})
	})

	t.Run("claude code transcript capture redacts and preserves synthetic marker", func(t *testing.T) {
		repoDir, outDir, env := start(t)
		gitOK(t, repoDir, env, "config", "--local", "--add", "promptpacket.claudecodeUserDataDir", filepath.Join(outDir, "claudecode"))
		dry := captureJSON(t, repoDir, env, "--dry-run", "--json")
		if got := decodeCaptured(t, dry); got != 1 {
			t.Errorf("claudecode dry-run capturedEntries = %d, want 1", got)
		}
		containsNone(t, "claudecode dry-run output", dry.stdout+dry.stderr, []string{fixtureCaptureFakeKey, "CANARY-CAPTURE-CLAUDECODE synthetic fake Claude Code prompt"})
		real := captureJSON(t, repoDir, env, "--json")
		if got := decodeCaptured(t, real); got != 1 {
			t.Errorf("claudecode capture capturedEntries = %d, want 1", got)
		}
		entries := readCapturePendingEntries(t, repoDir)
		if len(entries) != 1 || entries[0].Conversation.ID != "ses_canary_claude_001" || entries[0].Conversation.Source != "claudecode" {
			t.Fatalf("claudecode pending entries = %+v, want one claudecode ses_canary_claude_001 entry", entries)
		}
		containsAll(t, "claudecode pending entry", entries[0].Prompt, []string{"CANARY-CAPTURE-CLAUDECODE", "[REDACTED:api-key]"})
		containsNone(t, "claudecode pending entry", entries[0].Prompt, []string{fixtureCaptureFakeKey})
		containsAll(t, "claudecode pending reasoning tail", entries[0].ReasoningTail, []string{"CANARY-CAPTURE-CLAUDECODE-REASONING"})
	})

	t.Run("copilot cli store capture redacts and preserves synthetic markers", func(t *testing.T) {
		repoDir, outDir, env := start(t)
		gitOK(t, repoDir, env, "config", "--local", "--add", "promptpacket.copilotcliUserDataDir", filepath.Join(outDir, "copilot-cli"))
		dry := captureJSON(t, repoDir, env, "--dry-run", "--json")
		if got := decodeCaptured(t, dry); got != 2 {
			t.Errorf("copilot-cli dry-run capturedEntries = %d, want 2", got)
		}
		containsNone(t, "copilot-cli dry-run output", dry.stdout+dry.stderr, []string{fixtureCaptureFakeKey, "CANARY-CAPTURE-COPILOTCLI synthetic fake Copilot CLI prompt"})
		real := captureJSON(t, repoDir, env, "--json")
		if got := decodeCaptured(t, real); got != 2 {
			t.Errorf("copilot-cli capture capturedEntries = %d, want 2", got)
		}
		entries := readCapturePendingEntries(t, repoDir)
		if len(entries) != 2 {
			t.Fatalf("copilot-cli pending entries = %d, want 2: %+v", len(entries), entries)
		}
		var prompts, tails []string
		for _, entry := range entries {
			if entry.Conversation.ID != "canary-copilot-session" || entry.Conversation.Source != "copilot" {
				t.Errorf("copilot-cli pending entry conversation = %+v, want copilot/canary-copilot-session", entry.Conversation)
			}
			prompts = append(prompts, entry.Prompt)
			tails = append(tails, entry.ReasoningTail)
		}
		joinedPrompts := strings.Join(prompts, "\n")
		containsAll(t, "copilot-cli pending prompts", joinedPrompts, []string{
			"CANARY-CAPTURE-COPILOTCLI",
			"CANARY-CAPTURE-COPILOTCLI-SECOND",
			"[REDACTED:api-key]",
		})
		containsNone(t, "copilot-cli pending prompts", joinedPrompts, []string{fixtureCaptureFakeKey})
		joinedTails := strings.Join(tails, "\n")
		containsAll(t, "copilot-cli pending reasoning tails", joinedTails, []string{
			"CANARY-CAPTURE-COPILOTCLI-REASONING",
			"CANARY-CAPTURE-COPILOTCLI-REASONING-SECOND",
		})
	})

	t.Run("malformed claude code transcript fails loud value-free and captures nothing", func(t *testing.T) {
		repoDir, outDir, env := start(t)
		gitOK(t, repoDir, env, "config", "--local", "--add", "promptpacket.claudecodeUserDataDir", filepath.Join(outDir, "claudecode-malformed"))
		dry := captureJSON(t, repoDir, env, "--dry-run", "--json")
		if got := decodeCaptured(t, dry); got != 0 {
			t.Errorf("malformed claudecode dry-run capturedEntries = %d, want 0", got)
		}
		combined := dry.stdout + dry.stderr
		containsAll(t, "malformed claudecode output", combined, []string{"malformed"})
		containsNone(t, "malformed claudecode output", combined, []string{
			fixtureCaptureFakeKey,
			"CANARY-CAPTURE-CLAUDECODE-MALFORMED synthetic fake Claude Code prompt",
		})
	})
}
