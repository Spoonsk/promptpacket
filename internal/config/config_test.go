package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/redaction"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

func sha256Pin(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validPolicyPointer(policyBytes []byte) rulelayers.OrgPolicyPointer {
	return rulelayers.OrgPolicyPointer{
		Source: "https://github.com/acme/promptpacket-policy.git",
		Path:   "policy.json",
		Commit: strings.Repeat("a", 40),
		SHA256: sha256Pin(policyBytes),
	}
}

func repoConfigWithPolicy(pointer rulelayers.OrgPolicyPointer, settings string) string {
	p := `{"source":"` + pointer.Source + `","path":"` + pointer.Path + `","commit":"` + pointer.Commit + `","sha256":"` + pointer.SHA256 + `"}`
	if settings == "" {
		return `{"orgPolicy":` + p + `}`
	}
	return `{"settings":` + settings + `,"orgPolicy":` + p + `}`
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func findProblemContaining(problems []string, want ...string) string {
	for _, p := range problems {
		ok := true
		for _, w := range want {
			if !strings.Contains(p, w) {
				ok = false
				break
			}
		}
		if ok {
			return p
		}
	}
	return ""
}

// normalizeConfigDoc makes the canonical doc comparison independent of
// checkout line endings (Windows autocrlf may turn LF into CRLF) and strips a
// possible UTF-8 BOM.
func normalizeConfigDoc(doc string) string {
	doc = strings.TrimPrefix(doc, "\uFEFF")
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	return strings.ReplaceAll(doc, "\r", "\n")
}

func settingsTableFromConfigDoc(doc string) (string, bool) {
	text := normalizeConfigDoc(doc)
	const start = "<!-- promptpacket-settings-table:start -->\n"
	const end = "<!-- promptpacket-settings-table:end -->"
	si := strings.Index(text, start)
	ei := strings.Index(text, end)
	if si < 0 || ei < 0 || ei <= si {
		return "", false
	}
	return strings.TrimSpace(text[si+len(start) : ei]), true
}

func assertSettingsTableMatches(t *testing.T, label, doc string) {
	t.Helper()
	gotTable, ok := settingsTableFromConfigDoc(doc)
	if !ok {
		t.Fatalf("%s missing settings-table markers", label)
	}
	wantTable := strings.TrimSpace(SettingsMarkdownTable())
	if gotTable != wantTable {
		t.Errorf("%s settings table drifted from internal/config definitions\n--- doc ---\n%s\n--- code ---\n%s", label, gotTable, wantTable)
	}
	for _, d := range Definitions() {
		if !strings.Contains(gotTable, "`"+d.Key+"`") {
			t.Errorf("%s settings table missing setting %s", label, d.Key)
		}
	}
}

func TestDefinitionsDefaultsAndDocDrift(t *testing.T) {
	defs := Definitions()
	if len(defs) != 9 {
		t.Fatalf("definitions = %d, want 9 canonical settings", len(defs))
	}
	wantInts := map[string]int{
		SettingAttachStaleWindowDays:         30,
		SettingHookTimeoutSeconds:            5,
		SettingReasoningTailLength:           180,
		SettingOrgRulesFetchTimeoutSeconds:   30,
		SettingVisibilityCheckTimeoutSeconds: 5,
		SettingLocalLogRetentionDays:         30,
		SettingNotesRetentionDays:            0,
	}
	for key, want := range wantInts {
		if got := DefaultInt(key); got != want {
			t.Errorf("DefaultInt(%s) = %d, want %d", key, got, want)
		}
	}
	if !DefaultBool(SettingReviewSkill) {
		t.Errorf("DefaultBool(reviewSkill) = false, want true")
	}
	if DefaultBool(SettingOrchestratorPromptCapture) {
		t.Errorf("DefaultBool(orchestratorPromptCapture) = true, want false (human-first default)")
	}
	notesDef, ok := Lookup(SettingNotesRetentionDays)
	if !ok {
		t.Fatalf("Lookup(%s) missing", SettingNotesRetentionDays)
	}
	if notesDef.Kind != KindInt || notesDef.DefaultInt != 0 || notesDef.Min != 0 || notesDef.Max != 36500 || notesDef.Unit != "days" || notesDef.Layers != "default, repo, machine, org-policy" {
		t.Errorf("notesRetentionDays definition = %+v, want int default 0 range 0..36500 days in all layers", notesDef)
	}
	if !strings.Contains(notesDef.Effect, "no pruning is implemented in v1") || !strings.Contains(notesDef.Effect, "0 keeps notes forever") || !strings.Contains(notesDef.Effect, "Reserved") {
		t.Errorf("notesRetentionDays effect is not honest/reserved: %q", notesDef.Effect)
	}

	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "configuration.md"))
	if err != nil {
		t.Fatalf("read docs/configuration.md: %v", err)
	}
	assertSettingsTableMatches(t, "docs/configuration.md", string(doc))

	// Simulated Windows checkout: CRLF line endings and a UTF-8 BOM must not
	// break marker lookup or the table comparison.
	crlf := "\uFEFF" + strings.ReplaceAll(normalizeConfigDoc(string(doc)), "\n", "\r\n")
	assertSettingsTableMatches(t, "docs/configuration.md (simulated CRLF checkout)", crlf)

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	if !strings.Contains(string(readme), "docs/configuration.md") {
		t.Errorf("README.md does not link docs/configuration.md")
	}
}

func TestParsePolicyBytesValidForms(t *testing.T) {
	valid := []string{
		`{"settings":{}}`,
		`{"schemaVersion":"` + PolicySchemaVersion + `","settings":{"attachStaleWindowDays":{"min":7,"max":30}}}`,
		`{"settings":{"attachStaleWindowDays":{"min":7}, "hookTimeoutSeconds":{"max":10}}}`,
		`{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`,
		`{"settings":{"reviewSkill":{"allowed":[true]}}}`,
		`{"settings":{"reviewSkill":{"allowed":[false]}}}`,
		`{"settings":{"reviewSkill":{"allowed":[true,false]}}}`,
		`{"settings":{"reviewSkill":{"forced":true}}}`,
		`{"settings":{"reviewSkill":{"forced":false}}}`,
		`{"settings":{"reasoningTailLength":{"min":-1,"max":180}}}`,
		`{"settings":{"notesRetentionDays":{"min":0,"max":36500}}}`,
		`{"settings":{"notesRetentionDays":{"min":90,"max":90}}}`,
		`{"settings":{"notesRetentionDays":{"max":365}}}`,
	}
	for _, body := range valid {
		if _, err := ParsePolicyBytes([]byte(body)); err != nil {
			t.Errorf("valid policy rejected: %v\n%s", err, body)
		}
	}
	// forced x and allowed:[x] are equivalent lock representations.
	for _, pair := range [][2]string{
		{`{"settings":{"reviewSkill":{"forced":true}}}`, `{"settings":{"reviewSkill":{"allowed":[true]}}}`},
		{`{"settings":{"reviewSkill":{"forced":false}}}`, `{"settings":{"reviewSkill":{"allowed":[false]}}}`},
	} {
		a, err := ParsePolicyBytes([]byte(pair[0]))
		if err != nil {
			t.Fatalf("parse %s: %v", pair[0], err)
		}
		b, err := ParsePolicyBytes([]byte(pair[1]))
		if err != nil {
			t.Fatalf("parse %s: %v", pair[1], err)
		}
		ra, _ := a.Rule(SettingReviewSkill)
		rb, _ := b.Rule(SettingReviewSkill)
		if len(ra.Allowed) != 1 || len(rb.Allowed) != 1 || ra.Allowed[true] != rb.Allowed[true] || ra.Allowed[false] != rb.Allowed[false] {
			t.Errorf("forced/allowed not equivalent: %+v vs %+v", ra, rb)
		}
	}
}

func TestParsePolicyBytesRejectsInvalid(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		want   []string
		forbid []string
	}{
		{"empty", ``, []string{"empty"}, nil},
		{"non-object", `[]`, []string{"must be a JSON object"}, nil},
		{"missing settings", `{"schemaVersion":"` + PolicySchemaVersion + `"}`, []string{"settings is required"}, nil},
		{"settings not object", `{"settings":[]}`, []string{"settings must be a JSON object"}, nil},
		{"bad schema version", `{"schemaVersion":"promptpacket-policy/9.9","settings":{}}`, []string{"schemaVersion"}, nil},
		{"unknown root key marker", `{"settings":{},"MARKER_POLICY_ROOT":1}`, []string{"unknown key", "MARKER_POLICY_ROOT"}, nil},
		{"unknown setting marker", `{"settings":{"MARKER_POLICY_SETTING":7}}`, []string{"unknown setting", "MARKER_POLICY_SETTING"}, nil},
		{"duplicate root key", `{"settings":{},"settings":{}}`, []string{"duplicate JSON object key"}, nil},
		{"duplicate setting key case variant", `{"settings":{"attachStaleWindowDays":{"min":1},"ATTACHSTALEWINDOWDAYS":{"max":2}}}`, []string{"duplicate JSON object key"}, nil},
		{"numeric wrong type", `{"settings":{"attachStaleWindowDays":"7"}}`, []string{"attachStaleWindowDays", "must be a JSON object"}, nil},
		{"numeric float min", `{"settings":{"attachStaleWindowDays":{"min":7.5}}}`, []string{"attachStaleWindowDays", "min must be an integer"}, nil},
		{"numeric string min", `{"settings":{"attachStaleWindowDays":{"min":"7"}}}`, []string{"attachStaleWindowDays", "min must be an integer"}, nil},
		{"numeric unknown key", `{"settings":{"attachStaleWindowDays":{"minimum":7}}}`, []string{"attachStaleWindowDays", "unknown policy key"}, nil},
		{"numeric empty rule", `{"settings":{"attachStaleWindowDays":{}}}`, []string{"attachStaleWindowDays", "min and/or max"}, nil},
		{"numeric min exceeds max", `{"settings":{"attachStaleWindowDays":{"min":20,"max":10}}}`, []string{"attachStaleWindowDays", "must not exceed"}, nil},
		{"numeric min outside built-in range", `{"settings":{"attachStaleWindowDays":{"min":-1}}}`, []string{"attachStaleWindowDays", "outside the built-in allowed range"}, nil},
		{"numeric max outside built-in range", `{"settings":{"hookTimeoutSeconds":{"max":99999}}}`, []string{"hookTimeoutSeconds", "outside the built-in allowed range"}, nil},
		{"notes retention min below built-in range", `{"settings":{"notesRetentionDays":{"min":-1}}}`, []string{"notesRetentionDays", "outside the built-in allowed range"}, nil},
		{"notes retention max above built-in range", `{"settings":{"notesRetentionDays":{"max":36501}}}`, []string{"notesRetentionDays", "outside the built-in allowed range"}, nil},
		{"bool both allowed and forced", `{"settings":{"reviewSkill":{"allowed":[true],"forced":true}}}`, []string{"reviewSkill", "not both"}, nil},
		{"bool neither", `{"settings":{"reviewSkill":{}}}`, []string{"reviewSkill", "allowed or forced"}, nil},
		{"bool allowed not array", `{"settings":{"reviewSkill":{"allowed":true}}}`, []string{"reviewSkill", "array"}, nil},
		{"bool allowed empty", `{"settings":{"reviewSkill":{"allowed":[]}}}`, []string{"reviewSkill", "one or two"}, nil},
		{"bool allowed too many", `{"settings":{"reviewSkill":{"allowed":[true,false,true]}}}`, []string{"reviewSkill", "one or two"}, nil},
		{"bool allowed duplicate", `{"settings":{"reviewSkill":{"allowed":[true,true]}}}`, []string{"reviewSkill", "duplicate"}, nil},
		{"bool allowed non-bool", `{"settings":{"reviewSkill":{"allowed":["true"]}}}`, []string{"reviewSkill", "true/false"}, nil},
		{"bool forced wrong type", `{"settings":{"reviewSkill":{"forced":"false"}}}`, []string{"reviewSkill", "forced must be true or false"}, nil},
		{"bool unknown key", `{"settings":{"reviewSkill":{"value":true}}}`, []string{"reviewSkill", "unknown policy key"}, nil},
		{"numeric rule on bool setting", `{"settings":{"reviewSkill":{"min":1}}}`, []string{"reviewSkill", "unknown policy key"}, nil},
		{"redaction floor root", `{"settings":{},"disableBuiltInRedaction":false}`, []string{"built-in redaction is an immutable security floor", "disableBuiltInRedaction"}, nil},
		{"redaction floor setting", `{"settings":{"disableBuiltInRedaction":false}}`, []string{"built-in redaction is an immutable security floor", "disableBuiltInRedaction"}, nil},
		{"redaction floor generic redaction", `{"settings":{"redaction":{"enabled":false}}}`, []string{"built-in redaction is an immutable security floor", "redaction"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePolicyBytes([]byte(tc.body))
			if err == nil {
				t.Fatalf("invalid policy accepted: %s", tc.body)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err.Error(), want)
				}
			}
			for _, forbid := range tc.forbid {
				if strings.Contains(err.Error(), forbid) {
					t.Errorf("error echoed forbidden %q: %q", forbid, err.Error())
				}
			}
		})
	}
}

func TestResolutionPrecedenceAndPolicyConstraints(t *testing.T) {
	policyBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":6,"max":10},"reviewSkill":{"forced":false}}}`)
	pointer := validPolicyPointer(policyBytes)

	t.Run("defaults only", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		for _, key := range []string{SettingAttachStaleWindowDays, SettingHookTimeoutSeconds, SettingReasoningTailLength, SettingOrgRulesFetchTimeoutSeconds, SettingVisibilityCheckTimeoutSeconds, SettingLocalLogRetentionDays, SettingNotesRetentionDays, SettingReviewSkill, SettingOrchestratorPromptCapture} {
			if sv, ok := eff.ByKey[key]; !ok || sv.Source != SourceDefault {
				t.Errorf("%s = %+v, want source default", key, sv)
			}
		}
		if eff.Int(SettingAttachStaleWindowDays) != 30 || eff.Bool(SettingReviewSkill) != true || eff.Int(SettingNotesRetentionDays) != 0 {
			t.Errorf("default values = %d/%t/%d", eff.Int(SettingAttachStaleWindowDays), eff.Bool(SettingReviewSkill), eff.Int(SettingNotesRetentionDays))
		}
	})

	t.Run("repo then machine precedence", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"attachStaleWindowDays":14,"hookTimeoutSeconds":8}}`)
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"attachStaleWindowDays":7}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("precedence hard error: %v", err)
		}
		if eff.Int(SettingAttachStaleWindowDays) != 7 || eff.ByKey[SettingAttachStaleWindowDays].Source != SourceMachine {
			t.Errorf("attachStaleWindowDays = %+v, want 7 machine", eff.ByKey[SettingAttachStaleWindowDays])
		}
		if eff.Int(SettingHookTimeoutSeconds) != 8 || eff.ByKey[SettingHookTimeoutSeconds].Source != SourceRepo {
			t.Errorf("hookTimeoutSeconds = %+v, want 8 repo", eff.ByKey[SettingHookTimeoutSeconds])
		}
	})

	t.Run("policy clamps and locks built-in default with org-policy source", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, ""))
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := eff.HardError(); err != nil {
			t.Fatalf("hard error: %v", err)
		}
		if !eff.Policy.InForce {
			t.Fatalf("policy not in force: %+v", eff.Policy)
		}
		stale := eff.ByKey[SettingAttachStaleWindowDays]
		if stale.IntValue != 10 || stale.Source != SourceOrgPolicy || !strings.Contains(stale.PolicyConstraint, "clamped to org policy maximum 10") {
			t.Errorf("stale window = %+v, want 10 clamped org-policy", stale)
		}
		rs := eff.ByKey[SettingReviewSkill]
		if rs.BoolValue != false || rs.Source != SourceOrgPolicy || !rs.PolicyLocked || !strings.Contains(rs.PolicyConstraint, "forced to false") {
			t.Errorf("reviewSkill = %+v, want false forced org-policy", rs)
		}

		// Min-only policy clamps the default upward to the policy minimum.
		minBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":40}}}`)
		minPointer := validPolicyPointer(minBytes)
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(minPointer, ""))
		if err := rulelayers.WriteOrgPolicyCache(common, minPointer, minBytes); err != nil {
			t.Fatal(err)
		}
		effMin := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := effMin.HardError(); err != nil {
			t.Fatalf("min clamp hard error: %v", err)
		}
		svMin := effMin.ByKey[SettingAttachStaleWindowDays]
		if svMin.IntValue != 40 || svMin.Source != SourceOrgPolicy || !strings.Contains(svMin.PolicyConstraint, "clamped to org policy minimum 40") {
			t.Errorf("min-clamped stale window = %+v, want 40 org-policy", svMin)
		}

		// Locked min==max default enforcement.
		lockBytes := []byte(`{"settings":{"attachStaleWindowDays":{"min":7,"max":7}}}`)
		lockPointer := validPolicyPointer(lockBytes)
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(lockPointer, ""))
		if err := rulelayers.WriteOrgPolicyCache(common, lockPointer, lockBytes); err != nil {
			t.Fatal(err)
		}
		effLock := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := effLock.HardError(); err != nil {
			t.Fatalf("lock hard error: %v", err)
		}
		sv := effLock.ByKey[SettingAttachStaleWindowDays]
		if sv.IntValue != 7 || sv.Source != SourceOrgPolicy || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "locked to 7") {
			t.Errorf("locked stale window = %+v, want 7 org-policy locked", sv)
		}
	})

	t.Run("explicit override within policy keeps source and shows constraint", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"reviewSkill":false,"settings":{"attachStaleWindowDays":8},"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := eff.HardError(); err != nil {
			t.Fatalf("hard error: %v", err)
		}
		stale := eff.ByKey[SettingAttachStaleWindowDays]
		if stale.IntValue != 8 || stale.Source != SourceRepo || !strings.Contains(stale.PolicyConstraint, "within org policy bounds") {
			t.Errorf("stale window = %+v, want 8 repo within bounds", stale)
		}
		rs := eff.ByKey[SettingReviewSkill]
		if rs.BoolValue != false || rs.Source != SourceRepo || !rs.PolicyLocked || !strings.Contains(rs.PolicyConstraint, "locked to false") {
			t.Errorf("reviewSkill = %+v, want false repo locked", rs)
		}
	})

	t.Run("out-of-policy explicit repo and machine overrides fail loud never clamped", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"reviewSkill":true,"settings":{"attachStaleWindowDays":3},"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if eff.HardError() == nil {
			t.Fatal("out-of-policy repo override did not fail")
		}
		msg := findProblemContaining(eff.Problems, "attachStaleWindowDays", "below the org policy minimum 6", "refused, never clamped")
		if msg == "" {
			t.Errorf("missing policy violation naming setting/constraint: %v", eff.Problems)
		}
		if p := findProblemContaining(eff.Problems, "reviewSkill", "not allowed by org policy", "forced to false"); p == "" {
			t.Errorf("missing reviewSkill policy violation: %v", eff.Problems)
		}
		// Safe fallback uses the default (policy-bounded), never the rejected explicit value.
		stale := eff.ByKey[SettingAttachStaleWindowDays]
		if stale.IntValue == 3 {
			t.Errorf("rejected explicit value used in fallback: %+v", stale)
		}
		if stale.IntValue != 10 || stale.Source != SourceOrgPolicy {
			t.Errorf("fallback stale window = %+v, want default 30 clamped to policy max 10 org-policy", stale)
		}

		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"attachStaleWindowDays":5}}`)
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, `{"attachStaleWindowDays":8}`))
		effM := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: common})
		if effM.HardError() == nil || findProblemContaining(effM.Problems, "machine config", "attachStaleWindowDays", "below the org policy minimum 6") == "" {
			t.Errorf("out-of-policy machine override not reported: %v", effM.Problems)
		}
		if effM.Int(SettingAttachStaleWindowDays) == 5 {
			t.Errorf("rejected machine value used: %d", effM.Int(SettingAttachStaleWindowDays))
		}
	})

	t.Run("policy unrestricted bool and non-applicable settings", func(t *testing.T) {
		bytes := []byte(`{"settings":{"reviewSkill":{"allowed":[true,false]}}}`)
		ptr := validPolicyPointer(bytes)
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(ptr, `{"hookTimeoutSeconds":9}`))
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, ptr, bytes); err != nil {
			t.Fatal(err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := eff.HardError(); err != nil {
			t.Fatalf("hard error: %v", err)
		}
		rs := eff.ByKey[SettingReviewSkill]
		if rs.BoolValue != true || rs.Source != SourceDefault || rs.PolicyLocked || rs.PolicyConstraint != "" {
			t.Errorf("unrestricted bool = %+v, want default true no constraint", rs)
		}
		if eff.Int(SettingHookTimeoutSeconds) != 9 || eff.ByKey[SettingHookTimeoutSeconds].Source != SourceRepo {
			t.Errorf("hookTimeout = %+v", eff.ByKey[SettingHookTimeoutSeconds])
		}
	})

	t.Run("org policy not in force warns loudly and cache failures are value-free", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, `{"attachStaleWindowDays":12}`))
		// Missing cache.
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("missing cache is warning not hard error: %v", err)
		}
		if eff.Policy.InForce || len(eff.Warnings) == 0 || !strings.Contains(strings.Join(eff.Warnings, "\n"), "ORG POLICY IS NOT IN FORCE") || !strings.Contains(strings.Join(eff.Warnings, "\n"), "cached org policy is missing") {
			t.Errorf("missing cache warnings = %+v policy=%+v", eff.Warnings, eff.Policy)
		}
		if eff.Int(SettingAttachStaleWindowDays) != 12 || eff.ByKey[SettingAttachStaleWindowDays].Source != SourceRepo {
			t.Errorf("explicit repo value not applied without policy: %+v", eff.ByKey[SettingAttachStaleWindowDays])
		}

		// Stale cache (pointer commit changed after cache written).
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		stalePointer := pointer
		stalePointer.Commit = strings.Repeat("b", 40)
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(stalePointer, `{"attachStaleWindowDays":12}`))
		effStale := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		joined := strings.Join(effStale.Warnings, "\n")
		if effStale.Policy.InForce || !strings.Contains(joined, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(joined, "stale pin") {
			t.Errorf("stale cache warnings = %+v policy=%+v", effStale.Warnings, effStale.Policy)
		}
		if strings.Contains(joined, "user:pass") {
			t.Errorf("warning leaked credential: %s", joined)
		}

		// Digest tamper.
		tampered := append(append([]byte(nil), policyBytes...), '\n')
		if err := os.WriteFile(filepath.Join(common, "promptpacket", rulelayers.OrgPolicyCachePolicyName), tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, `{"attachStaleWindowDays":12}`))
		effDigest := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if !strings.Contains(strings.Join(effDigest.Warnings, "\n"), "content digest does not match") {
			t.Errorf("digest tamper warnings = %v", effDigest.Warnings)
		}

		// Invalid cached policy content with matching meta/digest.
		invalidPolicy := []byte(`{"settings":{"MARKER_POLICY_INVALID":1}}`)
		invalidPointer := validPolicyPointer(invalidPolicy)
		invalidCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(invalidCommon, invalidPointer, invalidPolicy); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(invalidPointer, ""))
		effInvalid := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: invalidCommon})
		invalidWarn := strings.Join(effInvalid.Warnings, "\n")
		if effInvalid.Policy.InForce || !strings.Contains(invalidWarn, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(invalidWarn, "unknown setting") {
			t.Errorf("invalid cached policy warning = %q policy=%+v", invalidWarn, effInvalid.Policy)
		}
	})

	t.Run("malformed committed pointer is loud and value-free", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"orgPolicy":{"source":"https://user:pass@github.com/acme/policy.git","path":"policy.json","commit":"`+strings.Repeat("a", 40)+`","sha256":"sha256:`+strings.Repeat("b", 64)+`"}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if eff.HardError() == nil {
			t.Fatal("malformed pointer did not fail")
		}
		joined := strings.Join(eff.Problems, "\n")
		if !strings.Contains(joined, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(joined, "orgPolicy pointer is malformed") {
			t.Errorf("malformed pointer problems = %q", joined)
		}
		if strings.Contains(joined, "user:pass") {
			t.Errorf("malformed pointer error leaked credential: %q", joined)
		}
	})
}

func TestSettingsAndMachineValidationFailLoudNamingSetting(t *testing.T) {
	cases := []struct {
		name     string
		repoBody string
		machine  string
		want     []string
		key      string
	}{
		{"repo unknown setting", `{"settings":{"attachStaleWindowDay":14}}`, "", []string{"unknown setting", "attachStaleWindowDay"}, ""},
		{"repo wrong type int", `{"settings":{"attachStaleWindowDays":"14"}}`, "", []string{"must be an integer", "attachStaleWindowDays"}, SettingAttachStaleWindowDays},
		{"repo float int", `{"settings":{"hookTimeoutSeconds":5.5}}`, "", []string{"must be an integer", "hookTimeoutSeconds"}, SettingHookTimeoutSeconds},
		{"repo bool string top-level", `{"reviewSkill":"yes"}`, "", []string{"reviewSkill", "must be true or false"}, SettingReviewSkill},
		{"repo out of range", `{"settings":{"attachStaleWindowDays":0}}`, "", []string{"out of range", "attachStaleWindowDays", "1..3650"}, SettingAttachStaleWindowDays},
		{"repo reasoning tail out of range", `{"settings":{"reasoningTailLength":-2}}`, "", []string{"out of range", "reasoningTailLength", "-1..10000"}, SettingReasoningTailLength},
		{"repo notes retention out of range low", `{"settings":{"notesRetentionDays":-1}}`, "", []string{"out of range", "notesRetentionDays", "0..36500"}, SettingNotesRetentionDays},
		{"repo notes retention out of range high", `{"settings":{"notesRetentionDays":36501}}`, "", []string{"out of range", "notesRetentionDays", "0..36500"}, SettingNotesRetentionDays},
		{"repo notes retention wrong type", `{"settings":{"notesRetentionDays":"90"}}`, "", []string{"must be an integer", "notesRetentionDays"}, SettingNotesRetentionDays},
		{"machine notes retention out of range", "", `{"settings":{"notesRetentionDays":-5}}`, []string{"machine config", "out of range", "notesRetentionDays"}, SettingNotesRetentionDays},
		{"repo top-level misplaced setting", `{"attachStaleWindowDays":14}`, "", []string{"settings", "attachStaleWindowDays"}, SettingAttachStaleWindowDays},
		{"repo reviewSkill under settings", `{"settings":{"reviewSkill":false}}`, "", []string{"reviewSkill", "top-level"}, SettingReviewSkill},
		{"repo malformed JSON", `{not json`, "", []string{".promptpacket.json", "not valid JSON"}, ""},
		{"repo duplicate key", `{"settings":{"hookTimeoutSeconds":5,"hookTimeoutSeconds":6}}`, "", []string{"duplicate JSON object key"}, ""},
		{"machine unknown setting", "", `{"settings":{"hookTimeoutSecond":5}}`, []string{"machine config", "unknown setting", "hookTimeoutSecond"}, ""},
		{"machine wrong type", "", `{"settings":{"attachStaleWindowDays":true}}`, []string{"machine config", "must be an integer", "attachStaleWindowDays"}, SettingAttachStaleWindowDays},
		{"machine out of range", "", `{"settings":{"visibilityCheckTimeoutSeconds":99999}}`, []string{"machine config", "out of range", "visibilityCheckTimeoutSeconds"}, SettingVisibilityCheckTimeoutSeconds},
		{"machine unknown root key", "", `{"setting":{"attachStaleWindowDays":7}}`, []string{"machine config", "unknown key", "setting"}, ""},
		{"machine malformed JSON", "", `[1,2]`, []string{"machine config", "must be a JSON object"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.repoBody != "" {
				writeTestFile(t, filepath.Join(root, RepoConfigFile), tc.repoBody)
			}
			machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
			if tc.machine != "" {
				writeTestFile(t, machinePath, tc.machine)
			}
			eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
			if eff.HardError() == nil {
				t.Fatalf("invalid config accepted")
			}
			joined := strings.Join(eff.Problems, "\n")
			for _, want := range tc.want {
				if !strings.Contains(joined, want) {
					t.Errorf("problems = %q, want %q", joined, want)
				}
			}
			if tc.key != "" && !strings.Contains(joined, tc.key) {
				t.Errorf("problems do not name setting %q: %q", tc.key, joined)
			}
			// Hook fallback: invalid setting value uses the built-in default.
			if tc.key != "" {
				if sv, ok := eff.ByKey[tc.key]; ok && (sv.Source != SourceDefault || (sv.Kind == KindInt && sv.IntValue != DefaultInt(tc.key))) {
					t.Errorf("fallback for %s = %+v, want built-in default", tc.key, sv)
				}
			}
		})
	}
}

func TestRedactionFloorAttemptsRefusedLoudlyAcrossLayers(t *testing.T) {
	// Built-in redaction still redacts synthetic secrets regardless of attempts.
	const syntheticKey = "sk-CORPUSfakekey000000000000000000000000"
	res, err := redaction.Redact("Use " + syntheticKey + " for the call")
	if err != nil {
		t.Fatalf("built-in redact failed: %v", err)
	}
	if strings.Contains(res.Text, syntheticKey) || !strings.Contains(res.Text, "[REDACTED:api-key]") {
		t.Fatalf("built-in redaction not active: %q", res.Text)
	}

	t.Run("repo settings", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"disableBuiltInRedaction":true}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		msg := findProblemContaining(eff.Problems, "built-in redaction is an immutable security floor", "disableBuiltInRedaction")
		if msg == "" {
			t.Errorf("repo floor attempt not refused loudly: %v", eff.Problems)
		}
		if eff.Int(SettingAttachStaleWindowDays) != DefaultInt(SettingAttachStaleWindowDays) {
			t.Errorf("floor attempt disturbed other defaults")
		}
	})

	t.Run("repo top-level", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"redaction":{"builtIn":false}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if findProblemContaining(eff.Problems, "built-in redaction is an immutable security floor", "redaction") == "" {
			t.Errorf("repo top-level floor attempt not refused: %v", eff.Problems)
		}
	})

	t.Run("machine settings", func(t *testing.T) {
		root := t.TempDir()
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"rawPrompts":true,"redactionThreshold":0}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if findProblemContaining(eff.Problems, "machine config", "built-in redaction is an immutable security floor", "rawPrompts") == "" {
			t.Errorf("machine rawPrompts attempt not refused: %v", eff.Problems)
		}
		if findProblemContaining(eff.Problems, "built-in redaction is an immutable security floor", "redactionThreshold") == "" {
			t.Errorf("machine redactionThreshold attempt not refused: %v", eff.Problems)
		}
	})

	t.Run("org policy", func(t *testing.T) {
		for _, body := range []string{
			`{"settings":{"disableBuiltInRedaction":false}}`,
			`{"settings":{"redaction":{"min":0}}}`,
			`{"disableRedaction":true,"settings":{}}`,
		} {
			if _, err := ParsePolicyBytes([]byte(body)); err == nil || !strings.Contains(err.Error(), "built-in redaction is an immutable security floor") {
				t.Errorf("policy floor attempt accepted or not loud (%s): %v", body, err)
			}
		}
	})

	// Built-in redaction remains active after every refusal path above.
	again, err := redaction.Redact("Use " + syntheticKey + " for the call")
	if err != nil || strings.Contains(again.Text, syntheticKey) || !strings.Contains(again.Text, "[REDACTED:api-key]") {
		t.Errorf("built-in redaction weakened after floor refusals: %q err=%v", again.Text, err)
	}
}

func TestReasoningTailLengthHelperAndValidation(t *testing.T) {
	cases := []struct {
		name string
		text string
		n    int
		want string
	}{
		{"default shorter than 180 keeps whole", "short reasoning", 180, "short reasoning"},
		{"positive keeps last N", "abcdef", 3, "def"},
		{"positive equal length keeps whole", "abc", 3, "abc"},
		{"zero keeps whole", "abcdef", 0, "abcdef"},
		{"minus one keeps whole", "abcdef", -1, "abcdef"},
		{"unicode runes", "αβγδεζ", 2, "εζ"},
		{"positive one", "abcdef", 1, "f"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TruncateReasoningTail(tc.text, tc.n); got != tc.want {
				t.Errorf("TruncateReasoningTail(%q, %d) = %q, want %q", tc.text, tc.n, got, tc.want)
			}
		})
	}
	// Config validation accepts 0/-1 semantics and default 180; rejects -2.
	for _, body := range []string{
		`{"settings":{"reasoningTailLength":180}}`,
		`{"settings":{"reasoningTailLength":0}}`,
		`{"settings":{"reasoningTailLength":-1}}`,
	} {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), body)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Errorf("valid reasoningTailLength rejected (%s): %v", body, err)
		}
	}
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"reasoningTailLength":-2}}`)
	eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
	if eff.HardError() == nil || !strings.Contains(eff.HardError().Error(), "reasoningTailLength") {
		t.Errorf("reasoningTailLength -2 not rejected naming setting: %v", eff.HardError())
	}
}

func TestNotesRetentionDaysDefaultOverrideValidationAndPolicy(t *testing.T) {
	t.Run("default keep-forever and explicit overrides", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingNotesRetentionDays]
		if sv.Kind != KindInt || sv.IntValue != 0 || sv.Source != SourceDefault {
			t.Errorf("notesRetentionDays default = %+v, want 0 default (keep forever)", sv)
		}

		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"notesRetentionDays":90}}`)
		effRepo := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := effRepo.HardError(); err != nil {
			t.Fatalf("repo override hard error: %v", err)
		}
		svRepo := effRepo.ByKey[SettingNotesRetentionDays]
		if svRepo.IntValue != 90 || svRepo.Source != SourceRepo {
			t.Errorf("notesRetentionDays repo override = %+v, want 90 repo", svRepo)
		}

		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"notesRetentionDays":30}}`)
		effMachine := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if err := effMachine.HardError(); err != nil {
			t.Fatalf("machine override hard error: %v", err)
		}
		svMachine := effMachine.ByKey[SettingNotesRetentionDays]
		if svMachine.IntValue != 30 || svMachine.Source != SourceMachine {
			t.Errorf("notesRetentionDays machine override = %+v, want 30 machine", svMachine)
		}

		// Explicit 0 keeps the keep-forever default as a valid value.
		rootZero := t.TempDir()
		writeTestFile(t, filepath.Join(rootZero, RepoConfigFile), `{"settings":{"notesRetentionDays":0}}`)
		effZero := Load(LoadOptions{RepoRoot: rootZero, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := effZero.HardError(); err != nil {
			t.Fatalf("explicit zero rejected: %v", err)
		}
		if sv := effZero.ByKey[SettingNotesRetentionDays]; sv.IntValue != 0 || sv.Source != SourceRepo {
			t.Errorf("notesRetentionDays explicit zero = %+v, want 0 repo", sv)
		}

		// Upper bound of the built-in range is accepted.
		rootMax := t.TempDir()
		writeTestFile(t, filepath.Join(rootMax, RepoConfigFile), `{"settings":{"notesRetentionDays":36500}}`)
		effMax := Load(LoadOptions{RepoRoot: rootMax, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := effMax.HardError(); err != nil {
			t.Fatalf("upper bound 36500 rejected: %v", err)
		}
		if sv := effMax.ByKey[SettingNotesRetentionDays]; sv.IntValue != 36500 || sv.Source != SourceRepo {
			t.Errorf("notesRetentionDays upper bound = %+v, want 36500 repo", sv)
		}
	})

	t.Run("org policy bounds clamp lock and refuse explicit overrides", func(t *testing.T) {
		bounds := []byte(`{"settings":{"notesRetentionDays":{"min":30,"max":365}}}`)
		pointer := validPolicyPointer(bounds)

		// Built-in default 0 falls below policy min 30: policy enforces 30.
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, ""))
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, bounds); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := eff.HardError(); err != nil {
			t.Fatalf("policy-bounded defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingNotesRetentionDays]
		if sv.IntValue != 30 || sv.Source != SourceOrgPolicy || !strings.Contains(sv.PolicyConstraint, "clamped to org policy minimum 30") {
			t.Errorf("policy-clamped notesRetentionDays = %+v, want 30 org-policy minimum clamp", sv)
		}

		// Explicit in-policy override keeps repo source and shows constraint.
		rootIn := t.TempDir()
		writeTestFile(t, filepath.Join(rootIn, RepoConfigFile), repoConfigWithPolicy(pointer, `{"notesRetentionDays":90}`))
		effIn := Load(LoadOptions{RepoRoot: rootIn, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if err := effIn.HardError(); err != nil {
			t.Fatalf("in-policy override hard error: %v", err)
		}
		svIn := effIn.ByKey[SettingNotesRetentionDays]
		if svIn.IntValue != 90 || svIn.Source != SourceRepo || !strings.Contains(svIn.PolicyConstraint, "within org policy bounds (min 30, max 365)") {
			t.Errorf("in-policy notesRetentionDays = %+v, want 90 repo within bounds", svIn)
		}

		// Explicit out-of-policy override fails loud, never clamped, safe fallback.
		rootOut := t.TempDir()
		writeTestFile(t, filepath.Join(rootOut, RepoConfigFile), repoConfigWithPolicy(pointer, `{"notesRetentionDays":7}`))
		effOut := Load(LoadOptions{RepoRoot: rootOut, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if effOut.HardError() == nil {
			t.Fatal("out-of-policy notesRetentionDays override did not fail")
		}
		if findProblemContaining(effOut.Problems, "notesRetentionDays", "below the org policy minimum 30", "refused, never clamped") == "" {
			t.Errorf("missing policy violation naming notesRetentionDays: %v", effOut.Problems)
		}
		svOut := effOut.ByKey[SettingNotesRetentionDays]
		if svOut.IntValue != 30 || svOut.Source != SourceOrgPolicy {
			t.Errorf("out-of-policy fallback notesRetentionDays = %+v, want 30 org-policy", svOut)
		}

		// Locked min==max policy forces the value.
		lockBytes := []byte(`{"settings":{"notesRetentionDays":{"min":30,"max":30}}}`)
		lockPointer := validPolicyPointer(lockBytes)
		rootLock := t.TempDir()
		writeTestFile(t, filepath.Join(rootLock, RepoConfigFile), repoConfigWithPolicy(lockPointer, ""))
		lockCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(lockCommon, lockPointer, lockBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache lock: %v", err)
		}
		effLock := Load(LoadOptions{RepoRoot: rootLock, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: lockCommon})
		if err := effLock.HardError(); err != nil {
			t.Fatalf("locked policy hard error: %v", err)
		}
		svLock := effLock.ByKey[SettingNotesRetentionDays]
		if svLock.IntValue != 30 || svLock.Source != SourceOrgPolicy || !svLock.PolicyLocked || !strings.Contains(svLock.PolicyConstraint, "locked to 30 by org policy") {
			t.Errorf("locked notesRetentionDays = %+v, want 30 locked", svLock)
		}
	})
}

// Orchestrator prompt capture (ADR 0016) config surface: default false,
// layered bool setting with org-policy force-off/locking and strict
// orchestratorCaptureRules parsing (value-free failures).
func TestOrchestratorPromptCaptureSettingAndRules(t *testing.T) {
	t.Run("default human-first false", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingOrchestratorPromptCapture]
		if sv.Kind != KindBool || sv.BoolValue || sv.Source != SourceDefault {
			t.Errorf("orchestratorPromptCapture default = %+v, want false default", sv)
		}
		if len(eff.OrchestratorRules) != 0 {
			t.Errorf("default rules = %+v, want none", eff.OrchestratorRules)
		}
	})

	t.Run("repo opt-in and rules parsed strictly", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{
			"settings":{"orchestratorPromptCapture":true},
			"orchestratorCaptureRules":[
				{"source":"opencode","sessionId":"ses_one"},
				{"source":"opencode","title":"nightly-*"},
				{"source":"opencode","agent":"build"},
				{"matchAll":true}
			]
		}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("valid repo orchestrator config rejected: %v", err)
		}
		sv := eff.ByKey[SettingOrchestratorPromptCapture]
		if !sv.BoolValue || sv.Source != SourceRepo {
			t.Errorf("orchestratorPromptCapture = %+v, want true repo", sv)
		}
		if len(eff.OrchestratorRules) != 4 || eff.OrchestratorRules[0].SessionID != "ses_one" || eff.OrchestratorRules[1].Title != "nightly-*" || eff.OrchestratorRules[2].Agent != "build" || !eff.OrchestratorRules[3].MatchAll {
			t.Errorf("parsed rules = %+v", eff.OrchestratorRules)
		}
	})

	t.Run("machine can opt in locally", func(t *testing.T) {
		root := t.TempDir()
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"orchestratorPromptCapture":true}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("machine opt-in rejected: %v", err)
		}
		sv := eff.ByKey[SettingOrchestratorPromptCapture]
		if !sv.BoolValue || sv.Source != SourceMachine {
			t.Errorf("machine orchestratorPromptCapture = %+v, want true machine", sv)
		}
	})

	t.Run("org policy can force and lock off", func(t *testing.T) {
		for _, policyBody := range []string{
			`{"settings":{"orchestratorPromptCapture":{"forced":false}}}`,
			`{"settings":{"orchestratorPromptCapture":{"allowed":[false]}}}`,
		} {
			policyBytes := []byte(policyBody)
			pointer := validPolicyPointer(policyBytes)
			root := t.TempDir()
			// Add rules alongside the pointer to prove force-off overrides them.
			writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{},"orchestratorCaptureRules":[{"matchAll":true}],"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
			common := t.TempDir()
			if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
				t.Fatalf("WriteOrgPolicyCache: %v", err)
			}
			eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
			if err := eff.HardError(); err != nil {
				t.Fatalf("policy force-off hard error: %v", err)
			}
			sv := eff.ByKey[SettingOrchestratorPromptCapture]
			if sv.BoolValue || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "locked to false") || (sv.Source != SourceDefault && sv.Source != SourceOrgPolicy) {
				t.Errorf("policy force-off (%s) = %+v, want false locked to false by org policy", policyBody, sv)
			}
			if len(eff.OrchestratorRules) != 1 {
				t.Errorf("rules should remain parsed while disabled: %+v", eff.OrchestratorRules)
			}
		}
	})

	t.Run("explicit repo true out of policy fails loud fallback false", func(t *testing.T) {
		policyBytes := []byte(`{"settings":{"orchestratorPromptCapture":{"forced":false}}}`)
		pointer := validPolicyPointer(policyBytes)
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"orchestratorPromptCapture":true},"orchestratorCaptureRules":[{"matchAll":true}],"orgPolicy":{"source":"`+pointer.Source+`","path":"`+pointer.Path+`","commit":"`+pointer.Commit+`","sha256":"`+pointer.SHA256+`"}}`)
		common := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache: %v", err)
		}
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if eff.HardError() == nil {
			t.Fatal("explicit repo true against forced-false policy was accepted")
		}
		if findProblemContaining(eff.Problems, "orchestratorPromptCapture", "not allowed by org policy", "forced to false") == "" {
			t.Errorf("missing out-of-policy problem: %v", eff.Problems)
		}
		sv := eff.ByKey[SettingOrchestratorPromptCapture]
		if sv.BoolValue || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "locked to false") {
			t.Errorf("fallback orchestratorPromptCapture = %+v, want false locked by org policy", sv)
		}
	})

	t.Run("wrong type fails loud naming setting", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"orchestratorPromptCapture":"yes"}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if eff.HardError() == nil || findProblemContaining(eff.Problems, "orchestratorPromptCapture", "must be true or false") == "" {
			t.Errorf("wrong type problems = %v", eff.Problems)
		}
		if eff.Bool(SettingOrchestratorPromptCapture) {
			t.Errorf("rejected explicit value used instead of safe false default")
		}
	})

	t.Run("invalid orchestratorCaptureRules fail loud value-free", func(t *testing.T) {
		const marker = "MARKER_SESSION_VALUE_SHOULD_NOT_ECHO"
		cases := []struct {
			name string
			body string
			want []string
		}{
			{"not array", `{"orchestratorCaptureRules":{"sessionId":"x"}}`, []string{"orchestratorCaptureRules", "JSON array"}},
			{"unknown field", `{"orchestratorCaptureRules":[{"bogus":"` + marker + `"}]}`, []string{"orchestratorCaptureRules", "rule 1", "unknown field"}},
			{"duplicate key", `{"orchestratorCaptureRules":[{"sessionId":"a","SessionId":"b"}]}`, []string{"duplicate JSON object key"}},
			{"empty rule", `{"orchestratorCaptureRules":[{}]}`, []string{"orchestratorCaptureRules", "rule 1", "at least one of"}},
			{"bad type", `{"orchestratorCaptureRules":[{"matchAll":"yes"}]}`, []string{"orchestratorCaptureRules", "rule 1", "matchAll"}},
			{"bad session chars", `{"orchestratorCaptureRules":[{"sessionId":"` + marker + ` bad"}]}`, []string{"orchestratorCaptureRules", "rule 1", "sessionId"}},
			{"matchAll combined", `{"orchestratorCaptureRules":[{"matchAll":true,"title":"x"}]}`, []string{"orchestratorCaptureRules", "rule 1", "cannot be combined"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				writeTestFile(t, filepath.Join(root, RepoConfigFile), tc.body)
				eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
				if eff.HardError() == nil {
					t.Fatalf("invalid rules accepted")
				}
				joined := strings.Join(eff.Problems, "\n")
				for _, want := range tc.want {
					if !strings.Contains(joined, want) {
						t.Errorf("problems = %q, want %q", joined, want)
					}
				}
				if strings.Contains(joined, marker) {
					t.Errorf("problems echoed raw rule value: %q", joined)
				}
				if len(eff.OrchestratorRules) != 0 {
					t.Errorf("invalid rules applied: %+v", eff.OrchestratorRules)
				}
			})
		}
	})

	t.Run("machine config rejects top-level rules key", func(t *testing.T) {
		root := t.TempDir()
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"orchestratorCaptureRules":[{"matchAll":true}]}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if eff.HardError() == nil || findProblemContaining(eff.Problems, "machine config", "unknown key", "orchestratorCaptureRules") == "" {
			t.Errorf("machine rules key problems = %v", eff.Problems)
		}
	})

	t.Run("rules with setting false stay inert (parsed but disabled)", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"orchestratorCaptureRules":[{"matchAll":true}]}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("rules without opt-in should be valid inert config: %v", err)
		}
		if eff.Bool(SettingOrchestratorPromptCapture) || len(eff.OrchestratorRules) != 1 {
			t.Errorf("inert rules state = enabled %v rules %+v", eff.Bool(SettingOrchestratorPromptCapture), eff.OrchestratorRules)
		}
	})
}

func TestParseStrictIntAndBool(t *testing.T) {
	if v, ok := parseStrictInt(json.RawMessage(`14`)); !ok || v != 14 {
		t.Errorf("parseStrictInt(14) = %d,%v", v, ok)
	}
	for _, bad := range []string{`14.0`, `1e2`, `"14"`, `true`, `null`, `[14]`} {
		if _, ok := parseStrictInt(json.RawMessage(bad)); ok {
			t.Errorf("parseStrictInt accepted %s", bad)
		}
	}
	if v, ok := parseStrictBool(json.RawMessage(`false`)); !ok || v {
		t.Errorf("parseStrictBool(false) = %v,%v", v, ok)
	}
	for _, bad := range []string{`"false"`, `0`, `null`, `1`} {
		if _, ok := parseStrictBool(json.RawMessage(bad)); ok {
			t.Errorf("parseStrictBool accepted %s", bad)
		}
	}
}
