package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

func writeE2EPolicyCache(t *testing.T, r *testRepo, policyContent string) string {
	t.Helper()
	policyBytes := []byte(policyContent)
	pointer := rulelayers.OrgPolicyPointer{
		Source: "https://github.com/acme/promptpacket-policy.git",
		Path:   "policy.json",
		Commit: strings.Repeat("a", 40),
		SHA256: cliShaPin(policyBytes),
	}
	if err := rulelayers.WriteOrgPolicyCache(r.gitDir(), pointer, policyBytes); err != nil {
		t.Fatalf("WriteOrgPolicyCache: %v", err)
	}
	return cliPolicyPointerJSON(pointer.Source, pointer.Path, pointer.Commit, pointer.SHA256)
}

func TestE2EReviewTableConfiguredCriteriaAndOrgBaseline(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.commit("Base commit", map[string]string{"base.txt": "base\n"})
	logCommit := r.commit("Log commit", map[string]string{"log.txt": "log\n"})
	entry := e2eEntry("rev-cfg", "opencode", "ses_criteria_1234567890", 1, "Synthetic criteria prompt", "GPT-4o", "", "gpt-4o")
	body, err := logschema.EncodeContainer([]logschema.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	r.writeNoteRaw(logCommit, string(body))

	// Configured repo reviewCriteria is used when no criteria flags are given.
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":"Repo configured criteria text."}}`)
	res := r.cli("review-table", logCommit)
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("review-table configured criteria = (%d, %q, %q)", res.code, res.stdout, res.stderr)
	}
	for _, want := range []string{
		"Acceptance criteria: **present** (source: \"config: reviewCriteria (source: repo)\")",
		"Repo configured criteria text.",
		"Verdict: **pending evaluation**",
	} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("review-table configured criteria output missing %q:\n%s", want, res.stdout)
		}
	}

	// Machine-layer configured reviewCriteria overrides the repo value and is
	// reported with source machine.
	writeE2EMachineConfig(t, r, `{"settings":{"reviewCriteria":"Machine configured criteria text."}}`)
	machineRes := r.cli("review-table", logCommit)
	if machineRes.code != 0 || !strings.Contains(machineRes.stdout, `config: reviewCriteria (source: machine)`) || !strings.Contains(machineRes.stdout, "Machine configured criteria text.") {
		t.Errorf("review-table machine configured criteria = (%d, %q, %q)", machineRes.code, machineRes.stdout, machineRes.stderr)
	}
	writeE2EMachineConfig(t, r, `{"settings":{}}`)

	// Verdict with configured criteria (no CLI criteria) is allowed.
	verdictRes := r.cli("review-table", logCommit, "--verdict", "no action")
	if verdictRes.code != 0 || !strings.Contains(verdictRes.stdout, "Verdict: **no action**") {
		t.Errorf("review-table verdict with config criteria = (%d, %q, %q)", verdictRes.code, verdictRes.stdout, verdictRes.stderr)
	}

	// Explicit --criteria overrides the configured default (no org baseline here).
	explicit := r.cli("review-table", logCommit, "--criteria", "Explicit CLI criteria text.")
	if explicit.code != 0 || !strings.Contains(explicit.stdout, "Explicit CLI criteria text.") || !strings.Contains(explicit.stdout, "command-line --criteria") {
		t.Errorf("review-table explicit criteria = (%d, %q, %q)", explicit.code, explicit.stdout, explicit.stderr)
	}
	if strings.Contains(explicit.stdout, "Repo configured criteria text.") {
		t.Errorf("explicit criteria did not override configured default:\n%s", explicit.stdout)
	}

	// --table-only skips config criteria entirely and keeps flag conflicts.
	tableOnly := r.cli("review-table", logCommit, "--table-only")
	if tableOnly.code != 0 || strings.Contains(tableOnly.stdout, "Acceptance criteria") || strings.Contains(tableOnly.stdout, "Repo configured criteria text.") {
		t.Errorf("review-table --table-only with config criteria = (%d, %q, %q)", tableOnly.code, tableOnly.stdout, tableOnly.stderr)
	}
	conflict := r.cli("review-table", logCommit, "--table-only", "--criteria", "x")
	if conflict.code != 2 || !strings.Contains(conflict.stderr, "--table-only cannot be combined") {
		t.Errorf("table-only --criteria conflict = (%d, %q, %q)", conflict.code, conflict.stdout, conflict.stderr)
	}

	// Invalid reviewCriteria config fails the full output loud naming the
	// setting (value-free) but --table-only still succeeds.
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":7}}`)
	invalid := r.cli("review-table", logCommit)
	if invalid.code != 1 || invalid.stdout != "" || !strings.Contains(invalid.stderr, "reviewCriteria") || !strings.Contains(invalid.stderr, "must be a string") {
		t.Errorf("review-table invalid config = (%d, %q, %q)", invalid.code, invalid.stdout, invalid.stderr)
	}
	stillTableOnly := r.cli("review-table", logCommit, "--table-only")
	if stillTableOnly.code != 0 {
		t.Errorf("review-table --table-only skipped config requirement: (%d, %q)", stillTableOnly.code, stillTableOnly.stderr)
	}

	// Org policy additive required baseline: baseline first, repo additions after.
	const baseline = "Org required baseline criteria."
	const repoAddition = "Repo addition criteria."
	policyContent := `{"settings":{"reviewCriteria":{"required":"` + baseline + `"}}}`
	pointerJSON := writeE2EPolicyCache(t, r, policyContent)
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":"`+repoAddition+`"},"orgPolicy":`+pointerJSON+`}`)
	withBaseline := r.cli("review-table", logCommit)
	if withBaseline.code != 0 {
		t.Fatalf("review-table with org baseline = (%d, %q, %q)", withBaseline.code, withBaseline.stdout, withBaseline.stderr)
	}
	baseIdx := strings.Index(withBaseline.stdout, baseline)
	addIdx := strings.Index(withBaseline.stdout, repoAddition)
	if baseIdx < 0 || addIdx < 0 || baseIdx > addIdx {
		t.Errorf("org baseline not prepended ahead of repo additions:\n%s", withBaseline.stdout)
	}
	if !strings.Contains(withBaseline.stdout, "config: reviewCriteria (source: repo)") {
		t.Errorf("repo+baseline source missing:\n%s", withBaseline.stdout)
	}

	// No explicit lower-layer value: baseline with org-policy source.
	r.writeFile(".promptpacket.json", `{"orgPolicy":`+pointerJSON+`}`)
	orgOnly := r.cli("review-table", logCommit)
	if orgOnly.code != 0 || !strings.Contains(orgOnly.stdout, baseline) || !strings.Contains(orgOnly.stdout, "config: reviewCriteria (source: org-policy)") {
		t.Errorf("org-only baseline review-table = (%d, %q, %q)", orgOnly.code, orgOnly.stdout, orgOnly.stderr)
	}

	// Explicit --criteria cannot bypass the org baseline: baseline prepended.
	explicitWithBaseline := r.cli("review-table", logCommit, "--criteria", "Explicit override criteria.")
	if explicitWithBaseline.code != 0 {
		t.Fatalf("review-table explicit with baseline = (%d, %q, %q)", explicitWithBaseline.code, explicitWithBaseline.stdout, explicitWithBaseline.stderr)
	}
	baseIdx = strings.Index(explicitWithBaseline.stdout, baseline)
	expIdx := strings.Index(explicitWithBaseline.stdout, "Explicit override criteria.")
	if baseIdx < 0 || expIdx < 0 || baseIdx > expIdx {
		t.Errorf("org baseline not prepended to explicit --criteria:\n%s", explicitWithBaseline.stdout)
	}
	if !strings.Contains(explicitWithBaseline.stdout, "command-line --criteria (org policy required baseline prepended)") {
		t.Errorf("explicit criteria source does not note prefixed baseline:\n%s", explicitWithBaseline.stdout)
	}

	// Explicit --criteria-file also gets the baseline prepended.
	criteriaFile := filepath.Join(t.TempDir(), "criteria.txt")
	if err := os.WriteFile(criteriaFile, []byte("Criteria from file."), 0o644); err != nil {
		t.Fatal(err)
	}
	fileWithBaseline := r.cli("review-table", logCommit, "--criteria-file", criteriaFile)
	if fileWithBaseline.code != 0 {
		t.Fatalf("review-table criteria-file with baseline = (%d, %q, %q)", fileWithBaseline.code, fileWithBaseline.stdout, fileWithBaseline.stderr)
	}
	baseIdx = strings.Index(fileWithBaseline.stdout, baseline)
	fileIdx := strings.Index(fileWithBaseline.stdout, "Criteria from file.")
	if baseIdx < 0 || fileIdx < 0 || baseIdx > fileIdx || !strings.Contains(fileWithBaseline.stdout, "file: ") || !strings.Contains(fileWithBaseline.stdout, "(org policy required baseline prepended)") {
		t.Errorf("org baseline not prepended to --criteria-file:\n%s", fileWithBaseline.stdout)
	}

	// Policy cache missing: full output warns loudly value-free, still renders
	// with criteria missing when no configured default exists.
	r2 := newTestRepo(t, env)
	r2.commit("Base", map[string]string{"base.txt": "base\n"})
	r2.commit("Log", map[string]string{"log.txt": "log\n"})
	missingPtr := `{"source":"https://github.com/acme/promptpacket-policy.git","path":"policy.json","commit":"` + strings.Repeat("a", 40) + `","sha256":"sha256:` + strings.Repeat("b", 64) + `"}`
	r2.writeFile(".promptpacket.json", `{"orgPolicy":`+missingPtr+`}`)
	warnRes := r2.cli("review-table", "HEAD")
	if warnRes.code != 0 || !strings.Contains(warnRes.stderr, "ORG POLICY IS NOT IN FORCE") || !strings.Contains(warnRes.stdout, "Acceptance criteria: **missing**") {
		t.Errorf("missing policy review-table = (%d, %q, %q)", warnRes.code, warnRes.stdout, warnRes.stderr)
	}
}

func TestE2EMinPromptPacketVersionGateStrictSurfacesAndHookWarnOnly(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.addBareRemote("origin")
	// Init before the minimum policy exists so hooks are installed; then add
	// the policy and check every surface against the dev test binary.
	r.initWired()

	policyContent := `{"settings":{"minPromptPacketVersion":{"min":"v0.2.0"}}}`
	pointerJSON := writeE2EPolicyCache(t, r, policyContent)
	r.writeFile(".promptpacket.json", `{"reviewSkill":true,"settings":{"minPromptPacketVersion":"v0.2.0"},"orgPolicy":`+pointerJSON+`}`)

	// Hooks warn loudly with setting + binary version + required minimum but
	// commit succeeds (warn-only contract).
	_, commitRes := r.commitRes("hook warns under minimum version", map[string]string{"gate.txt": "gate\n"})
	if commitRes.code != 0 {
		t.Fatalf("commit failed under minPromptPacketVersion gate: %d %s", commitRes.code, commitRes.stderr)
	}
	for _, want := range []string{"minPromptPacketVersion", "binary version dev", "v0.2.0", "source builds"} {
		if !strings.Contains(commitRes.stderr, want) {
			t.Errorf("hook warning missing %q:\n%s", want, commitRes.stderr)
		}
	}

	// Strict surfaces fail loud naming setting, binary version and required minimum.
	checkFail := func(name string, res cmdResult, want ...string) {
		t.Helper()
		if res.code != 1 {
			t.Errorf("%s = code %d, want 1 (stdout %q stderr %q)", name, res.code, res.stdout, res.stderr)
			return
		}
		for _, w := range want {
			if !strings.Contains(res.stderr, w) {
				t.Errorf("%s stderr missing %q: %q", name, w, res.stderr)
			}
		}
	}
	commonWant := []string{"minPromptPacketVersion", "binary version dev", "v0.2.0"}

	cfg := r.cli("config")
	checkFail("config", cfg, commonWant...)
	if cfg.stdout != "" {
		t.Errorf("config wrote stdout on hard gate failure: %q", cfg.stdout)
	}
	cfgJSON := r.cli("config", "--json")
	checkFail("config --json", cfgJSON, commonWant...)
	initRes := r.cliInit()
	checkFail("init", initRes, commonWant...)
	captureRes := r.cli("capture")
	checkFail("capture", captureRes, commonWant...)
	backfillRes := r.cli("backfill", "--range", "HEAD", "--dry-run")
	checkFail("backfill", backfillRes, commonWant...)
	reviewFull := r.cli("review-table", "HEAD")
	checkFail("review-table", reviewFull, commonWant...)
	tableOnly := r.cli("review-table", "HEAD", "--table-only")
	if tableOnly.code != 0 {
		t.Errorf("review-table --table-only skipped config gate: (%d, %q, %q)", tableOnly.code, tableOnly.stdout, tableOnly.stderr)
	}

	// Doctor reports the configuration check broken (exit 3) naming the gate.
	doctor := r.cli("doctor", "--json")
	if doctor.code != 3 {
		t.Errorf("doctor = code %d, want 3 broken (stderr %q)", doctor.code, doctor.stderr)
	}
	for _, want := range []string{`"status": "broken"`, "configuration problem", "minPromptPacketVersion", "binary version dev", "v0.2.0"} {
		if !strings.Contains(doctor.stdout, want) {
			t.Errorf("doctor JSON missing %q:\n%s", want, doctor.stdout)
		}
	}
}

func TestE2EReasoningTailCaptureCLIAndBackfill(t *testing.T) {
	const tailMarker = "Claude Code E2E reasoning tail marker"
	const secret = "sk-CLAUDECLIe2efakekey000000000000000000"
	sessionID := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

	parsePendingEntries := func(t *testing.T, path string) []logschema.Entry {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read pending: %v", err)
		}
		entries, err := logschema.ParseStream(data)
		if err != nil {
			t.Fatalf("parse pending: %v", err)
		}
		return entries
	}

	t.Run("capture CLI omits reasoningTail when false and keeps redacted tail by default", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			settingsBody string
			wantTail     bool
		}{
			{"false omits", `{"settings":{"reasoningTailCapture":false}}`, false},
			{"default keeps", `{}`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := newE2EEnv(t)
				r := newTestRepo(t, env)
				r.writeFile(".promptpacket.json", tc.settingsBody)
				configDir := t.TempDir()
				writeClaudeCodeE2EFile(t, configDir, "claude-project", sessionID, claudeCodeE2ERecords(t, r.dir, sessionID, time.Now().UTC().Add(-2*time.Minute), secret))
				r.git("config", "--local", "--add", "promptpacket.claudecodeUserDataDir", configDir)
				res := r.cli("capture", "--json")
				if res.code != 0 {
					t.Fatalf("capture --json = (%d, %q, %q)", res.code, res.stdout, res.stderr)
				}
				if strings.Contains(res.stdout, secret) || strings.Contains(res.stdout, tailMarker) {
					t.Errorf("capture output leaked prompt/tail: %s", res.stdout)
				}
				entries := parsePendingEntries(t, r.pendingPath())
				if len(entries) != 1 {
					t.Fatalf("pending entries = %d, want 1", len(entries))
				}
				if entries[0].Prompt == "" || strings.Contains(entries[0].Prompt, secret) || !strings.Contains(entries[0].Prompt, "[REDACTED:api-key]") {
					t.Errorf("prompt = %q", entries[0].Prompt)
				}
				if tc.wantTail {
					if entries[0].ReasoningTail == "" || !strings.Contains(entries[0].ReasoningTail, tailMarker) {
						t.Errorf("default reasoningTail = %q, want retained tail", entries[0].ReasoningTail)
					}
				} else {
					if entries[0].ReasoningTail != "" {
						t.Errorf("false reasoningTail = %q, want omitted", entries[0].ReasoningTail)
					}
					if strings.Contains(string(mustReadFile(t, r.pendingPath())), tailMarker) {
						t.Errorf("pending spool leaked reasoning tail when capture disabled")
					}
				}
			})
		}
	})

	t.Run("commit hooks strip pre-existing spooled reasoning tail when false", func(t *testing.T) {
		env := newE2EEnv(t)
		r := newTestRepo(t, env)
		r.writeFile(".promptpacket.json", `{"settings":{"reasoningTailCapture":false}}`)
		r.addBareRemote("origin")
		r.initWired()
		e := e2eEntry("spooled-tail", "opencode", "ses_spool_tail", 1, "Synthetic spooled tail prompt", "GPT-4o", "", "gpt-4o")
		e.ReasoningTail = "spooled reasoning tail marker [REDACTED:secret]"
		r.writePending(e)
		sha, res := r.commitRes("commit with spooled reasoning tail", map[string]string{"tail.txt": "tail\n"})
		if res.code != 0 {
			t.Fatalf("commit failed: %d %s", res.code, res.stderr)
		}
		if strings.Contains(res.stderr, "trailer is missing or does not match") {
			t.Errorf("commit-msg and post-commit hashes disagreed after tail stripping:\n%s", res.stderr)
		}
		noteBody, ok := r.note(sha)
		if !ok {
			t.Fatalf("note missing after commit")
		}
		if strings.Contains(noteBody, "spooled reasoning tail marker") {
			t.Errorf("note leaked spooled reasoning tail: %s", noteBody)
		}
		entries, err := logschema.ParseStream([]byte(noteBody))
		if err != nil || len(entries) != 1 {
			t.Fatalf("note entries = %+v err=%v", entries, err)
		}
		if entries[0].ReasoningTail != "" {
			t.Errorf("note reasoningTail = %q, want stripped", entries[0].ReasoningTail)
		}
	})

	t.Run("backfill CLI omits reasoningTail when false and keeps by default", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			settingsBody string
			wantTail     bool
		}{
			{"false omits", `{"settings":{"reasoningTailCapture":false}}`, false},
			{"default keeps", `{}`, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := newE2EEnv(t)
				r := newTestRepo(t, env)
				r.writeFile(".promptpacket.json", tc.settingsBody)
				base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
				r.commitAt(base, "base commit", map[string]string{"base.txt": "base\n"})
				r.git("checkout", "-q", "-b", "feature")
				featureSHA := r.commitAt(base.Add(time.Minute), "feature commit", map[string]string{"feature.txt": "feature\n"})
				configDir := t.TempDir()
				writeClaudeCodeE2EFile(t, configDir, "claude-project", sessionID, claudeCodeE2ERecords(t, r.dir, sessionID, base.Add(10*time.Second), secret))
				r.git("config", "--local", "--add", "promptpacket.claudecodeUserDataDir", configDir)
				res := r.cli("backfill", "--range", "main..HEAD", "--json")
				if res.code != 0 {
					t.Fatalf("backfill --json = (%d, %q, %q)", res.code, res.stdout, res.stderr)
				}
				noteBody, ok := r.note(featureSHA)
				if !ok {
					t.Fatalf("backfill did not attach a note")
				}
				if !strings.Contains(noteBody, "[REDACTED:api-key]") || strings.Contains(noteBody, secret) {
					t.Errorf("backfill note not redacted: %s", noteBody)
				}
				entries, err := logschema.ParseStream([]byte(noteBody))
				if err != nil || len(entries) != 1 {
					t.Fatalf("backfill note entries = %+v err=%v", entries, err)
				}
				if tc.wantTail {
					if entries[0].ReasoningTail == "" || !strings.Contains(entries[0].ReasoningTail, tailMarker) {
						t.Errorf("default backfill reasoningTail = %q, want retained", entries[0].ReasoningTail)
					}
				} else {
					if entries[0].ReasoningTail != "" || strings.Contains(noteBody, tailMarker) {
						t.Errorf("backfill reasoningTail = %q note=%s, want omitted", entries[0].ReasoningTail, noteBody)
					}
				}
			})
		}
	})
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func TestE2EConfigNewSettingsInspectionWithOrgPolicy(t *testing.T) {
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	policyContent := `{"settings":{"reviewCriteria":{"required":"Org baseline criteria."},"minPromptPacketVersion":{"min":"v0.2.0"},"reasoningTailCapture":{"forced":false}}}`
	pointerJSON := writeE2EPolicyCache(t, r, policyContent)
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":"Repo addition criteria.","minPromptPacketVersion":"v0.3.0"},"orgPolicy":`+pointerJSON+`}`)

	// Binary is dev under the gate, so config fails loud; write a policy without
	// minPromptPacketVersion for the inspection-shape assertions.
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":"Repo addition criteria.","reasoningTailCapture":false},"orgPolicy":`+pointerJSON+`}`)
	policyNoMin := `{"settings":{"reviewCriteria":{"required":"Org baseline criteria."},"reasoningTailCapture":{"forced":false}}}`
	pointerNoMin := writeE2EPolicyCache(t, r, policyNoMin)
	r.writeFile(".promptpacket.json", `{"settings":{"reviewCriteria":"Repo addition criteria.","reasoningTailCapture":false},"orgPolicy":`+pointerNoMin+`}`)
	cfgJSON := r.cli("config", "--json")
	if cfgJSON.code != 0 {
		t.Fatalf("config --json = (%d, %q, %q)", cfgJSON.code, cfgJSON.stdout, cfgJSON.stderr)
	}
	rep := parseCliConfigJSON(t, cfgJSON.stdout)
	if v, src, constraint, _ := rep.setting(t, "reviewCriteria"); v != "Org baseline criteria.\nRepo addition criteria." || src != "repo" || !strings.Contains(constraint, "baseline prepended") {
		t.Errorf("reviewCriteria = %v source %q constraint %q", v, src, constraint)
	}
	if v, src, constraint, locked := rep.setting(t, "reasoningTailCapture"); v != false || src != "repo" || !locked || !strings.Contains(constraint, "locked to false") {
		t.Errorf("reasoningTailCapture = %v source %q constraint %q locked %v", v, src, constraint, locked)
	}
	var raw struct {
		Settings []map[string]any `json:"settings"`
	}
	if err := json.Unmarshal([]byte(cfgJSON.stdout), &raw); err != nil {
		t.Fatal(err)
	}
	for _, s := range raw.Settings {
		if s["key"] == "reviewCriteria" {
			bounds, _ := s["policyBounds"].(map[string]any)
			if bounds == nil || bounds["required"] != "Org baseline criteria." {
				t.Errorf("reviewCriteria policyBounds = %v, want required baseline", bounds)
			}
		}
	}

	// minPromptPacketVersion satisfied by the test binary simulation is unit
	// tested; here the dev binary fails the gate for a repo explicit minimum.
	r.writeFile(".promptpacket.json", `{"settings":{"minPromptPacketVersion":"v0.2.0"}}`)
	cfg := r.cli("config")
	if cfg.code != 1 || !strings.Contains(cfg.stderr, "minPromptPacketVersion") || !strings.Contains(cfg.stderr, "binary version dev") || !strings.Contains(cfg.stderr, "v0.2.0") {
		t.Errorf("config min gate = (%d, %q, %q)", cfg.code, cfg.stdout, cfg.stderr)
	}
}
