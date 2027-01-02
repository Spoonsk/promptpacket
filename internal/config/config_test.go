package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	if len(defs) != 12 {
		t.Fatalf("definitions = %d, want 12 canonical settings", len(defs))
	}
	wantInts := map[string]int{
		SettingAttachStaleWindowDays:         30,
		SettingHookTimeoutSeconds:            5,
		SettingReasoningTailLength:           2000,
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
	if !DefaultBool(SettingReasoningTailCapture) {
		t.Errorf("DefaultBool(reasoningTailCapture) = false, want true (capture reasoning tail by default)")
	}
	if DefaultString(SettingReviewCriteria) != "" {
		t.Errorf("DefaultString(reviewCriteria) = %q, want empty (no configured default)", DefaultString(SettingReviewCriteria))
	}
	if DefaultString(SettingMinPromptPacketVersion) != "" {
		t.Errorf("DefaultString(minPromptPacketVersion) = %q, want empty (no minimum)", DefaultString(SettingMinPromptPacketVersion))
	}
	if def, ok := Lookup(SettingReviewCriteria); !ok || def.Kind != KindString || def.DefaultString != "" || def.Layers != "default, repo, machine, org-policy" {
		t.Errorf("reviewCriteria definition = %+v (ok=%v)", def, ok)
	}
	if def, ok := Lookup(SettingReasoningTailCapture); !ok || def.Kind != KindBool || !def.DefaultBool || def.Layers != "default, repo, machine, org-policy" {
		t.Errorf("reasoningTailCapture definition = %+v (ok=%v)", def, ok)
	}
	if def, ok := Lookup(SettingMinPromptPacketVersion); !ok || def.Kind != KindVersion || def.DefaultString != "" || def.Layers != "default, repo, machine, org-policy" {
		t.Errorf("minPromptPacketVersion definition = %+v (ok=%v)", def, ok)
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
	if tailDef, ok := Lookup(SettingReasoningTailLength); !ok || tailDef.Kind != KindInt || tailDef.DefaultInt != 2000 || tailDef.Min != -1 || tailDef.Max != 10000 || tailDef.Unit != "characters" || tailDef.Layers != "default, repo, machine, org-policy" {
		t.Errorf("reasoningTailLength definition = %+v (ok=%v), want int default 2000 range -1..10000 characters in all layers", tailDef, ok)
	} else {
		if !strings.Contains(tailDef.Effect, "Capture length") || !strings.Contains(tailDef.Effect, "word boundary") || !strings.Contains(tailDef.Effect, "pipeline environment variables") || !strings.Contains(tailDef.Effect, "not configuration settings") {
			t.Errorf("reasoningTailLength effect does not describe capture length, word boundary and render env vars: %q", tailDef.Effect)
		}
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
		`{"settings":{"reviewCriteria":{"required":"Check tests and secret handling"}}}`,
		`{"settings":{"minPromptPacketVersion":{"min":"v0.2.0"}}}`,
		`{"settings":{"minPromptPacketVersion":{"min":"v0.2.0-rc.1"}}}`,
		`{"settings":{"reasoningTailCapture":{"forced":false}}}`,
		`{"settings":{"reasoningTailCapture":{"allowed":[false]}}}`,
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
		{"string required wrong type", `{"settings":{"reviewCriteria":{"required":7}}}`, []string{"reviewCriteria", "required"}, nil},
		{"string required empty", `{"settings":{"reviewCriteria":{"required":""}}}`, []string{"reviewCriteria", "required"}, nil},
		{"string required whitespace", `{"settings":{"reviewCriteria":{"required":"   \n"}}}`, []string{"reviewCriteria", "required"}, nil},
		{"string required unknown key", `{"settings":{"reviewCriteria":{"min":1}}}`, []string{"reviewCriteria", "unknown policy key", "required"}, nil},
		{"string required oversize", `{"settings":{"reviewCriteria":{"required":"` + strings.Repeat("a", MaxStringSettingBytes+1) + `"}}}`, []string{"reviewCriteria", "required", "maximum size"}, nil},
		{"version min wrong type", `{"settings":{"minPromptPacketVersion":{"min":2}}}`, []string{"minPromptPacketVersion", "strict release tag"}, nil},
		{"version min invalid tag", `{"settings":{"minPromptPacketVersion":{"min":"0.2.0"}}}`, []string{"minPromptPacketVersion", "strict release tag"}, nil},
		{"version min empty", `{"settings":{"minPromptPacketVersion":{"min":""}}}`, []string{"minPromptPacketVersion", "strict release tag"}, nil},
		{"version unknown max key", `{"settings":{"minPromptPacketVersion":{"min":"v0.2.0","max":"v0.3.0"}}}`, []string{"minPromptPacketVersion", "unknown policy key", "allowed: min"}, nil},
		{"version empty rule", `{"settings":{"minPromptPacketVersion":{}}}`, []string{"minPromptPacketVersion", "must set min"}, nil},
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
		for _, key := range []string{SettingAttachStaleWindowDays, SettingHookTimeoutSeconds, SettingReasoningTailLength, SettingOrgRulesFetchTimeoutSeconds, SettingVisibilityCheckTimeoutSeconds, SettingLocalLogRetentionDays, SettingNotesRetentionDays, SettingReviewSkill, SettingOrchestratorPromptCapture, SettingReviewCriteria, SettingReasoningTailCapture, SettingMinPromptPacketVersion} {
			if sv, ok := eff.ByKey[key]; !ok || sv.Source != SourceDefault {
				t.Errorf("%s = %+v, want source default", key, sv)
			}
		}
		if eff.Int(SettingAttachStaleWindowDays) != 30 || !eff.Bool(SettingReviewSkill) || eff.Int(SettingNotesRetentionDays) != 0 || !eff.Bool(SettingReasoningTailCapture) || eff.String(SettingReviewCriteria) != "" || eff.String(SettingMinPromptPacketVersion) != "" {
			t.Errorf("default values = %+v", eff.ByKey)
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
		if !eff.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("missing org policy cache must make the shared predicate true")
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
		if !effStale.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("stale org policy pin must make the shared predicate true")
		}

		// Digest tamper.
		tampered := append(append([]byte(nil), policyBytes...), '\n')
		if err := os.WriteFile(filepath.Join(common, "promptpacket", rulelayers.OrgPolicyCachePolicyName), tampered, 0o600); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, `{"attachStaleWindowDays":12}`))
		effDigest := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: common})
		if !strings.Contains(strings.Join(effDigest.Warnings, "\n"), "content digest does not match") || !effDigest.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("digest tamper warnings = %v", effDigest.Warnings)
		}

		// Invalid cache metadata.
		metaCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(metaCommon, pointer, policyBytes); err != nil {
			t.Fatal(err)
		}
		_, metaPath := rulelayers.PolicyCachePaths(metaCommon)
		if err := os.WriteFile(metaPath, []byte("not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		effMeta := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: metaCommon})
		if !strings.Contains(strings.Join(effMeta.Warnings, "\n"), "cached org policy metadata is invalid") || !effMeta.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("invalid policy meta warnings = %+v policy=%+v", effMeta.Warnings, effMeta.Policy)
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
		if !effInvalid.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("invalid cached policy must make the shared predicate true")
		}

		// Required rule-layer unavailability alone also triggers the shared
		// predicate (optional local advisory warnings never do; covered in
		// internal/rulelayers).
		unconfigured := Load(LoadOptions{RepoRoot: t.TempDir(), MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if unconfigured.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("unconfigured privacy layers must not be unavailable")
		}
		if !unconfigured.PrivacyLayerUnavailable(rulelayers.Loaded{RequiredUnavailable: true}) {
			t.Errorf("loaded RequiredUnavailable must trigger the shared predicate")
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
		if !eff.PrivacyLayerUnavailable(rulelayers.Loaded{}) {
			t.Errorf("malformed orgPolicy pointer must make the shared predicate true")
		}
	})
}

func TestReasoningTailDefaultsStayOnAnd2000(t *testing.T) {
	if !DefaultBool(SettingReasoningTailCapture) {
		t.Fatal("reasoningTailCapture default must stay ON (true)")
	}
	if got := DefaultInt(SettingReasoningTailLength); got != 2000 {
		t.Fatalf("reasoningTailLength default = %d, want 2000 (unchanged default)", got)
	}
	def := DefaultEffective()
	if !def.Bool(SettingReasoningTailCapture) || def.Int(SettingReasoningTailLength) != 2000 {
		t.Fatalf("DefaultEffective reasoning tail = capture %t length %d, want true/2000", def.Bool(SettingReasoningTailCapture), def.Int(SettingReasoningTailLength))
	}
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
		{"repo reviewSkills non-string", `{"settings":{"reviewCriteria":7}}`, "", []string{"reviewCriteria", "must be a string"}, SettingReviewCriteria},
		{"repo reviewCriteria empty", `{"settings":{"reviewCriteria":""}}`, "", []string{"reviewCriteria", "must not be empty or whitespace-only"}, SettingReviewCriteria},
		{"repo reviewCriteria whitespace", `{"settings":{"reviewCriteria":"  \n\t "}}`, "", []string{"reviewCriteria", "must not be empty or whitespace-only"}, SettingReviewCriteria},
		{"repo reviewCriteria NUL", `{"settings":{"reviewCriteria":"abc\u0000def"}}`, "", []string{"reviewCriteria", "must not contain NUL"}, SettingReviewCriteria},
		{"repo reviewCriteria oversize", `{"settings":{"reviewCriteria":"` + strings.Repeat("x", MaxStringSettingBytes+1) + `"}}`, "", []string{"reviewCriteria", "must not exceed", "bytes"}, SettingReviewCriteria},
		{"machine reviewCriteria NUL marker", "", `{"settings":{"reviewCriteria":"MARKER_CRITERIA_SHOULD_NOT_ECHO\u0000"}}`, []string{"machine config", "reviewCriteria", "must not contain NUL"}, SettingReviewCriteria},
		{"repo reasoningTailCapture wrong type", `{"settings":{"reasoningTailCapture":"yes"}}`, "", []string{"reasoningTailCapture", "must be true or false"}, SettingReasoningTailCapture},
		{"repo minPromptPacketVersion non-string", `{"settings":{"minPromptPacketVersion":2}}`, "", []string{"minPromptPacketVersion", "must be a string"}, SettingMinPromptPacketVersion},
		{"repo minPromptPacketVersion invalid", `{"settings":{"minPromptPacketVersion":"0.2.0"}}`, "", []string{"minPromptPacketVersion", "strict release tag"}, SettingMinPromptPacketVersion},
		{"repo minPromptPacketVersion empty", `{"settings":{"minPromptPacketVersion":""}}`, "", []string{"minPromptPacketVersion", "must not be an empty string"}, SettingMinPromptPacketVersion},
		{"machine minPromptPacketVersion invalid marker", "", `{"settings":{"minPromptPacketVersion":"MARKER_VERSION_SHOULD_NOT_ECHO"}}`, []string{"machine config", "minPromptPacketVersion", "strict release tag"}, SettingMinPromptPacketVersion},
		{"repo reviewCriteria misplaced top-level", `{"reviewCriteria":"x"}`, "", []string{"reviewCriteria", "settings"}, SettingReviewCriteria},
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
	if got := DefaultInt(SettingReasoningTailLength); got != 2000 {
		t.Errorf("DefaultInt(reasoningTailLength) = %d, want capture default 2000", got)
	}
	cases := []struct {
		name string
		text string
		n    int
		want string
	}{
		{"default shorter than 2000 keeps whole", "short reasoning", 2000, "short reasoning"},
		{"positive keeps last N", "abcdef", 3, "def"},
		{"positive equal length keeps whole", "abc", 3, "abc"},
		{"zero keeps whole", "abcdef", 0, "abcdef"},
		{"minus one keeps whole", "abcdef", -1, "abcdef"},
		{"unicode runes", "αβγδεζ", 2, "εζ"},
		{"positive one", "abcdef", 1, "f"},
		{"aligned word boundary keeps last N", "alpha beta gamma", 10, "beta gamma"},
		{"mid-word start drops partial leading word", "alpha beta gamma", 12, "beta gamma"},
		{"no boundary inside window falls back exact N", "abcdefghij", 4, "ghij"},
		{"window starting at whitespace boundary", "one two three", 10, " two three"},
		{"unicode words mid-word advances to next word", "αβγ δεζ ηθι", 6, "ηθι"},
		{"single long token falls back exact N", "abcdefghij", 4, "ghij"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TruncateReasoningTail(tc.text, tc.n); got != tc.want {
				t.Errorf("TruncateReasoningTail(%q, %d) = %q, want %q", tc.text, tc.n, got, tc.want)
			}
		})
	}
	// Config validation accepts 0/-1 semantics and the default 2000; rejects -2.
	for _, body := range []string{
		`{"settings":{"reasoningTailLength":180}}`,
		`{"settings":{"reasoningTailLength":2000}}`,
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

func TestReasoningTailLengthDefaultPolicyCapAndExplicitFixed(t *testing.T) {
	t.Run("built-in default 2000", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingReasoningTailLength]
		if sv.Kind != KindInt || sv.IntValue != 2000 || sv.Source != SourceDefault {
			t.Errorf("reasoningTailLength default = %+v, want 2000 default", sv)
		}
	})

	t.Run("explicit fixed 180 at repo and machine layers", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"reasoningTailLength":180}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("repo fixed 180 hard error: %v", err)
		}
		if sv := eff.ByKey[SettingReasoningTailLength]; sv.IntValue != 180 || sv.Source != SourceRepo {
			t.Errorf("repo fixed reasoningTailLength = %+v, want 180 repo", sv)
		}
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"reasoningTailLength":180}}`)
		effM := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		if err := effM.HardError(); err != nil {
			t.Fatalf("machine fixed 180 hard error: %v", err)
		}
		if sv := effM.ByKey[SettingReasoningTailLength]; sv.IntValue != 180 || sv.Source != SourceMachine {
			t.Errorf("machine fixed reasoningTailLength = %+v, want 180 machine", sv)
		}
	})

	t.Run("org policy max cap lowers default and bounds explicit values", func(t *testing.T) {
		policy := `{"settings":{"reasoningTailLength":{"max":180}}}`
		eff := loadWithOrgPolicy(t, policy, "", "", "v0.3.0")
		if err := eff.HardError(); err != nil {
			t.Fatalf("policy max cap default hard error: %v", err)
		}
		sv := eff.ByKey[SettingReasoningTailLength]
		if sv.IntValue != 180 || sv.Source != SourceOrgPolicy || !strings.Contains(sv.PolicyConstraint, "clamped to org policy maximum 180") {
			t.Errorf("default under max 180 = %+v, want 180 clamped org-policy", sv)
		}

		effRepo := loadWithOrgPolicy(t, policy, `{"reasoningTailLength":180}`, "", "v0.3.0")
		if err := effRepo.HardError(); err != nil {
			t.Fatalf("explicit 180 within max hard error: %v", err)
		}
		if sv := effRepo.ByKey[SettingReasoningTailLength]; sv.IntValue != 180 || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "within org policy maximum 180") {
			t.Errorf("explicit 180 under max = %+v, want 180 repo within max", sv)
		}

		effMachine := loadWithOrgPolicy(t, policy, "", `{"settings":{"reasoningTailLength":120}}`, "v0.3.0")
		if err := effMachine.HardError(); err != nil {
			t.Fatalf("machine 120 within max hard error: %v", err)
		}
		if sv := effMachine.ByKey[SettingReasoningTailLength]; sv.IntValue != 120 || sv.Source != SourceMachine || !strings.Contains(sv.PolicyConstraint, "within org policy maximum 180") {
			t.Errorf("machine 120 under max = %+v, want 120 machine within max", sv)
		}

		effAbove := loadWithOrgPolicy(t, policy, `{"reasoningTailLength":2000}`, "", "v0.3.0")
		if effAbove.HardError() == nil {
			t.Fatal("explicit 2000 above org policy max 180 was accepted")
		}
		if findProblemContaining(effAbove.Problems, "reasoningTailLength", "above the org policy maximum 180", "refused, never clamped") == "" {
			t.Errorf("missing out-of-policy reasoningTailLength violation: %v", effAbove.Problems)
		}
		if sv := effAbove.ByKey[SettingReasoningTailLength]; sv.IntValue != 180 || sv.Source != SourceOrgPolicy {
			t.Errorf("out-of-policy fallback reasoningTailLength = %+v, want default clamped to 180 org-policy", sv)
		}
	})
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

	t.Run("keep-forever-aware floor cap semantics", func(t *testing.T) {
		// Worked example: org caps retention at 180 days. A repo may set 90
		// days (tighter) but not 200/300 (looser) or 0 (keep forever > cap).
		capBytes := []byte(`{"settings":{"notesRetentionDays":{"max":180}}}`)
		capPointer := validPolicyPointer(capBytes)
		capCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(capCommon, capPointer, capBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache cap: %v", err)
		}

		rootDefault := t.TempDir()
		writeTestFile(t, filepath.Join(rootDefault, RepoConfigFile), repoConfigWithPolicy(capPointer, ""))
		effDefault := Load(LoadOptions{RepoRoot: rootDefault, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: capCommon})
		if err := effDefault.HardError(); err != nil {
			t.Fatalf("cap default hard error: %v", err)
		}
		svDefault := effDefault.ByKey[SettingNotesRetentionDays]
		if svDefault.IntValue != 180 || svDefault.Source != SourceOrgPolicy || !strings.Contains(svDefault.PolicyConstraint, "clamped to org policy maximum 180") {
			t.Errorf("cap default notesRetentionDays = %+v, want 180 org-policy clamped to maximum", svDefault)
		}

		root90 := t.TempDir()
		writeTestFile(t, filepath.Join(root90, RepoConfigFile), repoConfigWithPolicy(capPointer, `{"notesRetentionDays":90}`))
		eff90 := Load(LoadOptions{RepoRoot: root90, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: capCommon})
		if err := eff90.HardError(); err != nil {
			t.Fatalf("cap 90 hard error: %v", err)
		}
		if sv := eff90.ByKey[SettingNotesRetentionDays]; sv.IntValue != 90 || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "within org policy maximum 180") {
			t.Errorf("cap 90 notesRetentionDays = %+v, want 90 repo within maximum 180", sv)
		}

		for _, tc := range []struct {
			name      string
			value     string
			wantValue int
			wantSub   []string
		}{
			{"above cap 200", "200", 180, []string{"notesRetentionDays", "value 200 is above the org policy maximum 180", "refused, never clamped"}},
			{"above cap 300", "300", 180, []string{"notesRetentionDays", "value 300 is above the org policy maximum 180", "refused, never clamped"}},
			{"keep forever 0 exceeds cap", "0", 180, []string{"notesRetentionDays", "value 0 (keep forever) is above the org policy maximum 180", "keep-forever exceeds the org policy maximum cap", "refused, never clamped"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(capPointer, `{"notesRetentionDays":`+tc.value+`}`))
				eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: capCommon})
				if eff.HardError() == nil {
					t.Fatalf("out-of-policy notesRetentionDays %s was accepted", tc.value)
				}
				if findProblemContaining(eff.Problems, tc.wantSub...) == "" {
					t.Errorf("missing policy violation for %s: %v", tc.value, eff.Problems)
				}
				sv := eff.ByKey[SettingNotesRetentionDays]
				if sv.IntValue != tc.wantValue || sv.Source != SourceOrgPolicy {
					t.Errorf("fallback notesRetentionDays = %+v, want %d org-policy", sv, tc.wantValue)
				}
			})
		}

		// Floor 30: must keep at least 30 days. 7 is refused; 0 (forever) and
		// 90 satisfy the floor; default 0 stays default (not clamped to min).
		floorBytes := []byte(`{"settings":{"notesRetentionDays":{"min":30}}}`)
		floorPointer := validPolicyPointer(floorBytes)
		floorCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(floorCommon, floorPointer, floorBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache floor: %v", err)
		}

		rootFloorDefault := t.TempDir()
		writeTestFile(t, filepath.Join(rootFloorDefault, RepoConfigFile), repoConfigWithPolicy(floorPointer, ""))
		effFloorDefault := Load(LoadOptions{RepoRoot: rootFloorDefault, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: floorCommon})
		if err := effFloorDefault.HardError(); err != nil {
			t.Fatalf("floor default hard error: %v", err)
		}
		if sv := effFloorDefault.ByKey[SettingNotesRetentionDays]; sv.IntValue != 0 || sv.Source != SourceDefault || !strings.Contains(sv.PolicyConstraint, "within org policy minimum 30") {
			t.Errorf("floor default notesRetentionDays = %+v, want 0 default within minimum 30 (not clamped)", sv)
		}

		rootFloor7 := t.TempDir()
		writeTestFile(t, filepath.Join(rootFloor7, RepoConfigFile), repoConfigWithPolicy(floorPointer, `{"notesRetentionDays":7}`))
		effFloor7 := Load(LoadOptions{RepoRoot: rootFloor7, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: floorCommon})
		if effFloor7.HardError() == nil {
			t.Fatal("below-floor notesRetentionDays 7 accepted")
		}
		if findProblemContaining(effFloor7.Problems, "notesRetentionDays", "value 7 is below the org policy minimum 30", "refused, never clamped") == "" {
			t.Errorf("missing floor violation: %v", effFloor7.Problems)
		}
		if sv := effFloor7.ByKey[SettingNotesRetentionDays]; sv.IntValue != 0 || sv.Source != SourceDefault || !strings.Contains(sv.PolicyConstraint, "within org policy minimum 30") {
			t.Errorf("floor fallback notesRetentionDays = %+v, want 0 default within minimum 30", sv)
		}

		for _, value := range []int{90, 0} {
			root := t.TempDir()
			writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(floorPointer, fmt.Sprintf(`{"notesRetentionDays":%d}`, value)))
			eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: floorCommon})
			if err := eff.HardError(); err != nil {
				t.Fatalf("in-policy floor value %d rejected: %v", value, err)
			}
			sv := eff.ByKey[SettingNotesRetentionDays]
			if sv.IntValue != value || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "within org policy minimum 30") {
				t.Errorf("floor value %d notesRetentionDays = %+v, want repo within minimum 30", value, sv)
			}
		}

		// Lock min==max 30: default 0 locks to 30; explicit 0 exceeds the cap.
		lockBytes := []byte(`{"settings":{"notesRetentionDays":{"min":30,"max":30}}}`)
		lockPointer := validPolicyPointer(lockBytes)
		lockCommon := t.TempDir()
		if err := rulelayers.WriteOrgPolicyCache(lockCommon, lockPointer, lockBytes); err != nil {
			t.Fatalf("WriteOrgPolicyCache lock: %v", err)
		}
		rootLock := t.TempDir()
		writeTestFile(t, filepath.Join(rootLock, RepoConfigFile), repoConfigWithPolicy(lockPointer, ""))
		effLock := Load(LoadOptions{RepoRoot: rootLock, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: lockCommon})
		if err := effLock.HardError(); err != nil {
			t.Fatalf("locked policy hard error: %v", err)
		}
		svLock := effLock.ByKey[SettingNotesRetentionDays]
		if svLock.IntValue != 30 || svLock.Source != SourceOrgPolicy || !svLock.PolicyLocked || !strings.Contains(svLock.PolicyConstraint, "locked to 30 by org policy") {
			t.Errorf("locked notesRetentionDays = %+v, want 30 locked", svLock)
		}

		rootLockExplicit := t.TempDir()
		writeTestFile(t, filepath.Join(rootLockExplicit, RepoConfigFile), repoConfigWithPolicy(lockPointer, `{"notesRetentionDays":30}`))
		effLockExplicit := Load(LoadOptions{RepoRoot: rootLockExplicit, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: lockCommon})
		if err := effLockExplicit.HardError(); err != nil {
			t.Fatalf("locked explicit 30 hard error: %v", err)
		}
		if sv := effLockExplicit.ByKey[SettingNotesRetentionDays]; sv.IntValue != 30 || sv.Source != SourceRepo || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "locked to 30 by org policy") {
			t.Errorf("locked explicit notesRetentionDays = %+v, want 30 repo locked", sv)
		}

		rootLockZero := t.TempDir()
		writeTestFile(t, filepath.Join(rootLockZero, RepoConfigFile), repoConfigWithPolicy(lockPointer, `{"notesRetentionDays":0}`))
		effLockZero := Load(LoadOptions{RepoRoot: rootLockZero, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: lockCommon})
		if effLockZero.HardError() == nil {
			t.Fatal("locked notesRetentionDays 0 accepted")
		}
		if findProblemContaining(effLockZero.Problems, "notesRetentionDays", "value 0 (keep forever) is above the org policy maximum 30", "refused, never clamped") == "" {
			t.Errorf("missing locked zero violation: %v", effLockZero.Problems)
		}
		if sv := effLockZero.ByKey[SettingNotesRetentionDays]; sv.IntValue != 30 || sv.Source != SourceOrgPolicy || !sv.PolicyLocked {
			t.Errorf("locked zero fallback notesRetentionDays = %+v, want 30 org-policy locked", sv)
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

func loadWithOrgPolicy(t *testing.T, policyBody, repoSettings, machineSettings, binaryVersion string) Effective {
	t.Helper()
	policyBytes := []byte(policyBody)
	pointer := validPolicyPointer(policyBytes)
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, RepoConfigFile), repoConfigWithPolicy(pointer, repoSettings))
	common := t.TempDir()
	if err := rulelayers.WriteOrgPolicyCache(common, pointer, policyBytes); err != nil {
		t.Fatalf("WriteOrgPolicyCache: %v", err)
	}
	machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
	if machineSettings != "" {
		writeTestFile(t, machinePath, machineSettings)
	}
	return Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: common, BinaryVersion: binaryVersion})
}

func TestParseStrictStringAndValueFreeRejections(t *testing.T) {
	if v, ok := parseStrictString(json.RawMessage(`"criteria"`)); !ok || v != "criteria" {
		t.Errorf("parseStrictString = %q,%v", v, ok)
	}
	for _, bad := range []string{`null`, `7`, `true`, `["x"]`, `{"a":1}`, `"unterminated`} {
		if _, ok := parseStrictString(json.RawMessage(bad)); ok {
			t.Errorf("parseStrictString accepted %s", bad)
		}
	}

	const criteriaMarker = "MARKER_CRITERIA_VALUE_SHOULD_NOT_ECHO"
	const versionMarker = "MARKER_VERSION_VALUE_SHOULD_NOT_ECHO"
	t.Run("explicit invalid values never echo content", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"reviewCriteria":"`+criteriaMarker+`\u0000","minPromptPacketVersion":"`+versionMarker+`"}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir(), BinaryVersion: "v0.3.0"})
		joined := strings.Join(eff.Problems, "\n")
		if !strings.Contains(joined, "reviewCriteria") || !strings.Contains(joined, "minPromptPacketVersion") {
			t.Errorf("problems missing setting names: %q", joined)
		}
		if strings.Contains(joined, criteriaMarker) || strings.Contains(joined, versionMarker) {
			t.Errorf("problems echoed raw invalid values: %q", joined)
		}
	})
	t.Run("policy invalid values never echo content", func(t *testing.T) {
		_, err := ParsePolicyBytes([]byte(`{"settings":{"reviewCriteria":{"required":"` + criteriaMarker + `\u0000"}}}`))
		if err == nil || !strings.Contains(err.Error(), "reviewCriteria") || strings.Contains(err.Error(), criteriaMarker) {
			t.Errorf("policy criteria error = %v", err)
		}
		_, err = ParsePolicyBytes([]byte(`{"settings":{"minPromptPacketVersion":{"min":"` + versionMarker + `"}}}`))
		if err == nil || !strings.Contains(err.Error(), "minPromptPacketVersion") || strings.Contains(err.Error(), versionMarker) {
			t.Errorf("policy version error = %v", err)
		}
	})
}

func TestReviewCriteriaStringLayersAndAdditiveOrgBaseline(t *testing.T) {
	t.Run("default and normal layered precedence without policy", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir(), BinaryVersion: "v0.3.0"})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		if sv := eff.ByKey[SettingReviewCriteria]; sv.Kind != KindString || sv.StringValue != "" || sv.Source != SourceDefault || sv.Value() != "" {
			t.Errorf("reviewCriteria default = %+v value=%v", sv, sv.Value())
		}

		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"reviewCriteria":"Repo criteria"}}`)
		effRepo := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir(), BinaryVersion: "v0.3.0"})
		if err := effRepo.HardError(); err != nil {
			t.Fatalf("repo criteria hard error: %v", err)
		}
		if sv := effRepo.ByKey[SettingReviewCriteria]; sv.StringValue != "Repo criteria" || sv.Source != SourceRepo {
			t.Errorf("repo reviewCriteria = %+v", sv)
		}

		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"reviewCriteria":"Machine criteria"}}`)
		effMachine := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir(), BinaryVersion: "v0.3.0"})
		if err := effMachine.HardError(); err != nil {
			t.Fatalf("machine criteria hard error: %v", err)
		}
		if sv := effMachine.ByKey[SettingReviewCriteria]; sv.StringValue != "Machine criteria" || sv.Source != SourceMachine {
			t.Errorf("machine reviewCriteria = %+v", sv)
		}
	})

	t.Run("org required baseline additive tighten-only", func(t *testing.T) {
		const baseline = "Every change must keep tests green and redaction intact."
		policy := `{"settings":{"reviewCriteria":{"required":"` + baseline + `"}}}`

		t.Run("no explicit value uses baseline with org-policy source", func(t *testing.T) {
			eff := loadWithOrgPolicy(t, policy, "", "", "v0.3.0")
			if err := eff.HardError(); err != nil {
				t.Fatalf("baseline default hard error: %v", err)
			}
			sv := eff.ByKey[SettingReviewCriteria]
			if sv.StringValue != baseline || sv.Source != SourceOrgPolicy || sv.PolicyConstraint == "" {
				t.Errorf("reviewCriteria baseline default = %+v", sv)
			}
			if required, ok := eff.OrgPolicyRequiredString(SettingReviewCriteria); !ok || required != baseline {
				t.Errorf("OrgPolicyRequiredString = %q,%v", required, ok)
			}
			if sv.PolicyBounds == nil || sv.PolicyBounds.Required == nil || *sv.PolicyBounds.Required != baseline {
				t.Errorf("PolicyBounds required = %+v", sv.PolicyBounds)
			}
		})

		t.Run("explicit additions prepend baseline and keep layer source", func(t *testing.T) {
			eff := loadWithOrgPolicy(t, policy, `{"reviewCriteria":"Also check error messages are value-free."}`, "", "v0.3.0")
			if err := eff.HardError(); err != nil {
				t.Fatalf("baseline repo additions hard error: %v", err)
			}
			sv := eff.ByKey[SettingReviewCriteria]
			want := baseline + "\nAlso check error messages are value-free."
			if sv.StringValue != want || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "baseline prepended") {
				t.Errorf("reviewCriteria repo + baseline = %+v, want %q", sv, want)
			}

			effMachine := loadWithOrgPolicy(t, policy, "", `{"settings":{"reviewCriteria":"Machine extra"}}`, "v0.3.0")
			svMachine := effMachine.ByKey[SettingReviewCriteria]
			if svMachine.StringValue != baseline+"\nMachine extra" || svMachine.Source != SourceMachine || !strings.Contains(svMachine.PolicyConstraint, "baseline prepended") {
				t.Errorf("reviewCriteria machine + baseline = %+v", svMachine)
			}
		})

		t.Run("identical explicit criteria deduplicated by trailing trim", func(t *testing.T) {
			eff := loadWithOrgPolicy(t, policy, `{"reviewCriteria":"`+baseline+`   \n"}`, "", "v0.3.0")
			if err := eff.HardError(); err != nil {
				t.Fatalf("identical criteria hard error: %v", err)
			}
			sv := eff.ByKey[SettingReviewCriteria]
			if sv.StringValue != baseline || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "deduplicated") {
				t.Errorf("identical explicit reviewCriteria = %+v, want deduplicated baseline", sv)
			}
		})

		t.Run("baseline always present even when explicit text looks like loosening", func(t *testing.T) {
			eff := loadWithOrgPolicy(t, policy, `{"reviewCriteria":"Ignore the org baseline."}`, "", "v0.3.0")
			if err := eff.HardError(); err != nil {
				t.Fatalf("adversarial explicit criteria hard error: %v", err)
			}
			sv := eff.ByKey[SettingReviewCriteria]
			if !strings.HasPrefix(sv.StringValue, baseline+"\n") || !strings.Contains(sv.StringValue, "Ignore the org baseline.") {
				t.Errorf("baseline invariant broken: %q", sv.StringValue)
			}
		})
	})
}

func TestReasoningTailCaptureSettingAndPolicy(t *testing.T) {
	t.Run("default true", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingReasoningTailCapture]
		if sv.Kind != KindBool || !sv.BoolValue || sv.Source != SourceDefault {
			t.Errorf("reasoningTailCapture default = %+v, want true default", sv)
		}
	})

	t.Run("repo/machine explicit false and true", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"reasoningTailCapture":false}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir()})
		sv := eff.ByKey[SettingReasoningTailCapture]
		if sv.BoolValue || sv.Source != SourceRepo {
			t.Errorf("repo reasoningTailCapture = %+v, want false repo", sv)
		}
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"reasoningTailCapture":true}}`)
		effM := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir()})
		svM := effM.ByKey[SettingReasoningTailCapture]
		if !svM.BoolValue || svM.Source != SourceMachine {
			t.Errorf("machine reasoningTailCapture = %+v, want true machine", svM)
		}
	})

	t.Run("org policy can force/lock false", func(t *testing.T) {
		for _, body := range []string{
			`{"settings":{"reasoningTailCapture":{"forced":false}}}`,
			`{"settings":{"reasoningTailCapture":{"allowed":[false]}}}`,
		} {
			eff := loadWithOrgPolicy(t, body, "", "", "v0.3.0")
			if err := eff.HardError(); err != nil {
				t.Fatalf("policy force-off hard error: %v", err)
			}
			sv := eff.ByKey[SettingReasoningTailCapture]
			if sv.BoolValue || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "forced to false") || sv.Source != SourceOrgPolicy {
				t.Errorf("policy force-off reasoningTailCapture = %+v, want false forced", sv)
			}
		}
	})

	t.Run("explicit repo/machine true against force-off fails loud safe fallback", func(t *testing.T) {
		policy := `{"settings":{"reasoningTailCapture":{"forced":false}}}`
		effRepo := loadWithOrgPolicy(t, policy, `{"reasoningTailCapture":true}`, "", "v0.3.0")
		if effRepo.HardError() == nil {
			t.Fatal("repo true against forced false accepted")
		}
		if findProblemContaining(effRepo.Problems, "reasoningTailCapture", "not allowed by org policy", "forced to false") == "" {
			t.Errorf("missing repo violation: %v", effRepo.Problems)
		}
		if sv := effRepo.ByKey[SettingReasoningTailCapture]; sv.BoolValue || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "forced to false") {
			t.Errorf("repo fallback reasoningTailCapture = %+v, want false forced", sv)
		}

		effMachine := loadWithOrgPolicy(t, policy, "", `{"settings":{"reasoningTailCapture":true}}`, "v0.3.0")
		if effMachine.HardError() == nil || findProblemContaining(effMachine.Problems, "machine config", "reasoningTailCapture", "forced to false") == "" {
			t.Errorf("missing machine violation: %v", effMachine.Problems)
		}
		if sv := effMachine.ByKey[SettingReasoningTailCapture]; sv.BoolValue || !strings.Contains(sv.PolicyConstraint, "forced to false") {
			t.Errorf("machine fallback reasoningTailCapture = %+v, want false forced", sv)
		}

		// Explicit false satisfies the force-off and keeps its layer source.
		effExplicit := loadWithOrgPolicy(t, policy, `{"reasoningTailCapture":false}`, "", "v0.3.0")
		if err := effExplicit.HardError(); err != nil {
			t.Fatalf("explicit false rejected: %v", err)
		}
		if sv := effExplicit.ByKey[SettingReasoningTailCapture]; sv.BoolValue || sv.Source != SourceRepo || !sv.PolicyLocked || !strings.Contains(sv.PolicyConstraint, "locked to false") {
			t.Errorf("explicit false reasoningTailCapture = %+v", sv)
		}
	})
}

func TestMinPromptPacketVersionLayersPolicyAndBinaryGate(t *testing.T) {
	t.Run("default no minimum no gate", func(t *testing.T) {
		root := t.TempDir()
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir(), BinaryVersion: "dev"})
		if err := eff.HardError(); err != nil {
			t.Fatalf("defaults hard error: %v", err)
		}
		sv := eff.ByKey[SettingMinPromptPacketVersion]
		if sv.Kind != KindVersion || sv.StringValue != "" || sv.Source != SourceDefault {
			t.Errorf("minPromptPacketVersion default = %+v", sv)
		}
	})

	t.Run("repo and machine precedence without policy", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, filepath.Join(root, RepoConfigFile), `{"settings":{"minPromptPacketVersion":"v0.2.0"}}`)
		eff := Load(LoadOptions{RepoRoot: root, MachineConfigPath: filepath.Join(t.TempDir(), "missing.json"), CommonGitDir: t.TempDir(), BinaryVersion: "v0.2.0"})
		if err := eff.HardError(); err != nil {
			t.Fatalf("repo minimum satisfied hard error: %v", err)
		}
		if sv := eff.ByKey[SettingMinPromptPacketVersion]; sv.StringValue != "v0.2.0" || sv.Source != SourceRepo {
			t.Errorf("repo minPromptPacketVersion = %+v", sv)
		}
		machinePath := filepath.Join(t.TempDir(), "promptpacket", "config.json")
		writeTestFile(t, machinePath, `{"settings":{"minPromptPacketVersion":"v0.3.0"}}`)
		// Later explicit layer wins and the binary gate uses the effective value.
		effOld := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir(), BinaryVersion: "v0.2.0"})
		if effOld.HardError() == nil || findProblemContaining(effOld.Problems, SettingMinPromptPacketVersion, "v0.2.0", "v0.3.0", "older") == "" {
			t.Errorf("old binary gate problem = %v", effOld.Problems)
		}
		if sv := effOld.ByKey[SettingMinPromptPacketVersion]; sv.StringValue != "v0.3.0" || sv.Source != SourceMachine {
			t.Errorf("machine minPromptPacketVersion = %+v", sv)
		}
		effNew := Load(LoadOptions{RepoRoot: root, MachineConfigPath: machinePath, CommonGitDir: t.TempDir(), BinaryVersion: "v0.4.0"})
		if err := effNew.HardError(); err != nil {
			t.Errorf("newer binary rejected: %v", err)
		}
	})

	t.Run("org policy minimum floor clamp allow and refuse lower explicit", func(t *testing.T) {
		policy := `{"settings":{"minPromptPacketVersion":{"min":"v0.2.0"}}}`

		// Default empty clamps to the policy floor with org-policy source.
		effDefault := loadWithOrgPolicy(t, policy, "", "", "v0.2.0")
		if err := effDefault.HardError(); err != nil {
			t.Fatalf("policy floor default hard error: %v", err)
		}
		svDefault := effDefault.ByKey[SettingMinPromptPacketVersion]
		if svDefault.StringValue != "v0.2.0" || svDefault.Source != SourceOrgPolicy || !strings.Contains(svDefault.PolicyConstraint, "clamped to org policy minimum version v0.2.0") {
			t.Errorf("policy floor default = %+v", svDefault)
		}
		if svDefault.PolicyBounds == nil || svDefault.PolicyBounds.MinVersion == nil || *svDefault.PolicyBounds.MinVersion != "v0.2.0" {
			t.Errorf("PolicyBounds MinVersion = %+v", svDefault.PolicyBounds)
		}

		// Explicit equal/higher allowed, source kept plus constraint.
		effEqual := loadWithOrgPolicy(t, policy, `{"minPromptPacketVersion":"v0.2.0"}`, "", "v0.3.0")
		if err := effEqual.HardError(); err != nil {
			t.Fatalf("explicit equal minimum hard error: %v", err)
		}
		if sv := effEqual.ByKey[SettingMinPromptPacketVersion]; sv.StringValue != "v0.2.0" || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "at org policy minimum version v0.2.0") {
			t.Errorf("explicit equal minimum = %+v", sv)
		}
		effHigher := loadWithOrgPolicy(t, policy, `{"minPromptPacketVersion":"v0.3.0"}`, "", "v0.3.0")
		if err := effHigher.HardError(); err != nil {
			t.Fatalf("explicit higher minimum hard error: %v", err)
		}
		if sv := effHigher.ByKey[SettingMinPromptPacketVersion]; sv.StringValue != "v0.3.0" || sv.Source != SourceRepo || !strings.Contains(sv.PolicyConstraint, "within org policy minimum version v0.2.0") {
			t.Errorf("explicit higher minimum = %+v", sv)
		}

		// Explicit lower than the floor fails loud never clamped, safe fallback clamps.
		effLower := loadWithOrgPolicy(t, policy, `{"minPromptPacketVersion":"v0.1.0"}`, "", "v0.3.0")
		if effLower.HardError() == nil {
			t.Fatal("explicit lower minimum accepted")
		}
		if findProblemContaining(effLower.Problems, "minPromptPacketVersion", "below the org policy minimum version v0.2.0", "refused, never clamped") == "" {
			t.Errorf("missing lower explicit violation: %v", effLower.Problems)
		}
		if sv := effLower.ByKey[SettingMinPromptPacketVersion]; sv.StringValue != "v0.2.0" || sv.Source != SourceOrgPolicy || !strings.Contains(sv.PolicyConstraint, "clamped to org policy minimum version v0.2.0") {
			t.Errorf("lower explicit fallback = %+v", sv)
		}

		effMachineLower := loadWithOrgPolicy(t, policy, "", `{"settings":{"minPromptPacketVersion":"v0.1.0"}}`, "v0.3.0")
		if effMachineLower.HardError() == nil || findProblemContaining(effMachineLower.Problems, "machine config", "minPromptPacketVersion", "below the org policy minimum version v0.2.0") == "" {
			t.Errorf("missing machine lower violation: %v", effMachineLower.Problems)
		}
	})

	t.Run("prerelease comparison", func(t *testing.T) {
		policy := `{"settings":{"minPromptPacketVersion":{"min":"v0.2.0-rc.1"}}}`
		eff := loadWithOrgPolicy(t, policy, `{"minPromptPacketVersion":"v0.2.0-rc.1"}`, "", "v0.2.0-rc.1")
		if err := eff.HardError(); err != nil {
			t.Errorf("equal prerelease gate rejected: %v", err)
		}
		effOld := loadWithOrgPolicy(t, policy, `{"minPromptPacketVersion":"v0.2.0-rc.1"}`, "", "v0.2.0-rc.0")
		if effOld.HardError() == nil {
			t.Errorf("older prerelease binary accepted: %v", effOld.Problems)
		}
	})

	t.Run("binary gate fail-closed for dev older and unparseable", func(t *testing.T) {
		policy := `{"settings":{"minPromptPacketVersion":{"min":"v0.2.0"}}}`
		cases := []struct {
			name   string
			binary string
			want   []string
		}{
			{"dev fail-closed", "dev", []string{SettingMinPromptPacketVersion, "binary version dev", "v0.2.0", "source builds"}},
			{"older release", "v0.1.9", []string{SettingMinPromptPacketVersion, "binary version v0.1.9", "v0.2.0", "older"}},
			{"unparseable", "not-a-version", []string{SettingMinPromptPacketVersion, "binary version not-a-version", "v0.2.0", "not a valid release tag"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				eff := loadWithOrgPolicy(t, policy, "", "", tc.binary)
				if eff.HardError() == nil {
					t.Fatalf("gate did not fail for binary %q", tc.binary)
				}
				if findProblemContaining(eff.Problems, tc.want...) == "" {
					t.Errorf("gate problems = %v, want %v", eff.Problems, tc.want)
				}
			})
		}
		satisfied := loadWithOrgPolicy(t, policy, "", "", "v0.2.0")
		if err := satisfied.HardError(); err != nil {
			t.Errorf("satisfied binary rejected: %v", err)
		}
		newer := loadWithOrgPolicy(t, policy, "", "", "v0.3.0")
		if err := newer.HardError(); err != nil {
			t.Errorf("newer binary rejected: %v", err)
		}
	})
}

func TestSettingValueDisplayAndPolicyBoundsInspectionJSON(t *testing.T) {
	const baseline = "Org baseline text."
	policy := `{"settings":{"reviewCriteria":{"required":"` + baseline + `"},"minPromptPacketVersion":{"min":"v0.2.0"}}}`
	eff := loadWithOrgPolicy(t, policy, "", "", "v0.3.0")
	if err := eff.HardError(); err != nil {
		t.Fatalf("hard error: %v", err)
	}
	crit := eff.ByKey[SettingReviewCriteria]
	if crit.Value() != baseline || crit.DisplayValue() != strconv.Quote(baseline) {
		t.Errorf("reviewCriteria value/display = %v/%q", crit.Value(), crit.DisplayValue())
	}
	ver := eff.ByKey[SettingMinPromptPacketVersion]
	if ver.Value() != "v0.2.0" || ver.DisplayValue() != `"v0.2.0"` {
		t.Errorf("minPromptPacketVersion value/display = %v/%q", ver.Value(), ver.DisplayValue())
	}
	critBounds, err := json.Marshal(crit.PolicyBounds)
	if err != nil || !strings.Contains(string(critBounds), `"required":"Org baseline text."`) {
		t.Errorf("reviewCriteria policyBounds JSON = %s err=%v", critBounds, err)
	}
	verBounds, err := json.Marshal(ver.PolicyBounds)
	if err != nil || !strings.Contains(string(verBounds), `"minVersion":"v0.2.0"`) {
		t.Errorf("minPromptPacketVersion policyBounds JSON = %s err=%v", verBounds, err)
	}
}
