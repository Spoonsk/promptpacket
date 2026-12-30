package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/skill"
)

func gateTestExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "promptpacket")
	if err := os.WriteFile(exe, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func staticVisibility(v Visibility) func(context.Context, RemoteIdentity) Visibility {
	return func(context.Context, RemoteIdentity) Visibility { return v }
}

func seedConfig(t *testing.T, repo gitutil.Repo, body string) string {
	t.Helper()
	path := filepath.Join(repo.Root, repoConfigFile)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertNoInitChanges(t *testing.T, repo gitutil.Repo) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(repo.Root, repoConfigFile)); !os.IsNotExist(err) {
		t.Errorf("%s was written before gate/validation (err=%v)", repoConfigFile, err)
	}
	hooksDir, err := repo.HooksDir()
	if err != nil {
		t.Fatalf("HooksDir: %v", err)
	}
	for _, hook := range []string{"commit-msg", "post-commit", "pre-push"} {
		if _, err := os.Stat(filepath.Join(hooksDir, hook)); !os.IsNotExist(err) {
			t.Errorf("hook %s was installed before gate/validation (err=%v)", hook, err)
		}
	}
	for _, h := range skill.Targets() {
		if _, err := os.Stat(filepath.Join(repo.Root, filepath.FromSlash(h.RelativePath))); !os.IsNotExist(err) {
			t.Errorf("review skill %s was installed before gate/validation (err=%v)", h.RelativePath, err)
		}
	}
	if refs, err := repo.ConfigGetAll("notes.rewriteRef"); err != nil || len(refs) != 0 {
		t.Errorf("notes.rewriteRef applied before gate/validation: %v (err=%v)", refs, err)
	}
	if mode := repo.ConfigGet("notes.rewriteMode"); mode != "" {
		t.Errorf("notes.rewriteMode applied before gate/validation: %q", mode)
	}
}

func TestInitPublicAndUnknownReposGateWithoutAcknowledgment(t *testing.T) {
	cases := []struct {
		name       string
		visibility Visibility
		detector   func(context.Context, RemoteIdentity) Visibility
	}{
		{name: "public", visibility: VisibilityPublic, detector: staticVisibility(VisibilityPublic)},
		{name: "unknown default detector", visibility: VisibilityUnknown, detector: nil},
		{name: "unknown explicit", visibility: VisibilityUnknown, detector: staticVisibility(VisibilityUnknown)},
		{name: "unexpected detector value normalized", visibility: VisibilityUnknown, detector: staticVisibility(Visibility("weird"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newTempRepo(t)
			exe := gateTestExe(t)
			expected := filepath.Base(repo.Root)
			res, err := Init(repo, Options{
				Executable:         exe,
				Version:            "v0.1.0",
				VisibilityDetector: tc.detector,
			})
			if err == nil {
				t.Fatalf("Init succeeded without acknowledgment on %s visibility", tc.visibility)
			}
			var gateErr *PublicRepoGateError
			if !errors.As(err, &gateErr) {
				t.Fatalf("error = %T %v, want *PublicRepoGateError", err, err)
			}
			if gateErr.Repository != expected || gateErr.Visibility != tc.visibility || gateErr.WrongValue {
				t.Errorf("gate error = %+v, want repository %q visibility %q missing flag", gateErr, expected, tc.visibility)
			}
			msg := gateErr.Error()
			for _, want := range []string{PublicRepoRiskStatement, expected, "--accept-public-repo"} {
				if !strings.Contains(msg, want) {
					t.Errorf("gate error missing %q:\n%s", want, msg)
				}
			}
			if tc.visibility == VisibilityUnknown && !strings.Contains(msg, "unknown visibility") {
				t.Errorf("unknown visibility error missing explanation:\n%s", msg)
			}
			if res.Visibility != tc.visibility || res.RepositoryName != expected {
				t.Errorf("result visibility/name = %q/%q, want %q/%q", res.Visibility, res.RepositoryName, tc.visibility, expected)
			}
			if res.PublicRepoAcknowledged {
				t.Errorf("result reported acknowledgment despite gate failure")
			}
			assertNoInitChanges(t, repo)
		})
	}
}

func TestInitPublicRepoWrongTypedNameFailsBeforeChanges(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	wrongValues := []string{
		"wrong/name",
		expected + "x",
		" " + expected,
		expected + " ",
		"public",
	}
	for _, provided := range wrongValues {
		t.Run(provided, func(t *testing.T) {
			res, err := Init(repo, Options{
				Executable:         exe,
				Version:            "v0.1.0",
				AcceptPublicRepo:   provided,
				VisibilityDetector: staticVisibility(VisibilityPublic),
			})
			if err == nil {
				t.Fatalf("Init succeeded with wrong --accept-public-repo %q", provided)
			}
			var gateErr *PublicRepoGateError
			if !errors.As(err, &gateErr) {
				t.Fatalf("error = %T %v, want *PublicRepoGateError", err, err)
			}
			if !gateErr.WrongValue || gateErr.Provided != provided || gateErr.Repository != expected {
				t.Errorf("gate error = %+v, want wrong-value error for %q expecting %q", gateErr, provided, expected)
			}
			msg := gateErr.Error()
			for _, want := range []string{PublicRepoRiskStatement, expected, "--accept-public-repo", "does not match"} {
				if !strings.Contains(msg, want) {
					t.Errorf("wrong-name error missing %q:\n%s", want, msg)
				}
			}
			if res.PublicRepoAcknowledged {
				t.Errorf("wrong name reported acknowledged")
			}
			assertNoInitChanges(t, repo)
		})
	}
}

func TestInitAcceptedFlagWritesAcknowledgmentAndPreservesFields(t *testing.T) {
	for _, visibility := range []Visibility{VisibilityPublic, VisibilityUnknown} {
		t.Run(string(visibility), func(t *testing.T) {
			repo := newTempRepo(t)
			exe := gateTestExe(t)
			expected := filepath.Base(repo.Root)
			seedConfig(t, repo, `{"version":"0.1.0","ecosystem":"config","harnesses":["opencode","copilot"],"reviewSkill":true,"custom":{"keep":true}}`)
			res, err := Init(repo, Options{
				Executable:         exe,
				Version:            "v0.1.0",
				AcceptPublicRepo:   expected,
				VisibilityDetector: staticVisibility(visibility),
			})
			if err != nil {
				t.Fatalf("Init with valid acknowledgment: %v", err)
			}
			if res.Visibility != visibility || res.RepositoryName != expected || !res.PublicRepoAcknowledged {
				t.Errorf("result = visibility %q name %q ack %v", res.Visibility, res.RepositoryName, res.PublicRepoAcknowledged)
			}
			if res.ReviewSkillEnabled != true {
				t.Errorf("review skill not enabled")
			}
			cfgPath := filepath.Join(repo.Root, repoConfigFile)
			raw, err := os.ReadFile(cfgPath)
			if err != nil {
				t.Fatalf("config not written: %v", err)
			}
			var cfg map[string]json.RawMessage
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Fatalf("config JSON: %v\n%s", err, raw)
			}
			var ack map[string]any
			if err := json.Unmarshal(cfg[publicRepoAckField], &ack); err != nil {
				t.Fatalf("publicRepoAcknowledgment JSON: %v\n%s", err, cfg[publicRepoAckField])
			}
			if ack["acknowledged"] != true || ack["repository"] != expected || ack["risk"] != PublicRepoRiskStatement {
				t.Errorf("acknowledgment = %#v, want acknowledged=true repository=%q fixed risk", ack, expected)
			}
			var generic map[string]any
			if err := json.Unmarshal(raw, &generic); err != nil {
				t.Fatal(err)
			}
			if generic["version"] != "0.1.0" || generic["ecosystem"] != "config" {
				t.Errorf("other fields lost: %s", raw)
			}
			if harnesses, ok := generic["harnesses"].([]any); !ok || len(harnesses) != 2 || harnesses[0] != "opencode" || harnesses[1] != "copilot" {
				t.Errorf("harnesses lost: %s", raw)
			}
			if custom, ok := generic["custom"].(map[string]any); !ok || custom["keep"] != true {
				t.Errorf("custom field lost: %s", raw)
			}
			if generic["reviewSkill"] != true {
				t.Errorf("reviewSkill = %v, want true", generic["reviewSkill"])
			}
			if actionJoined := strings.Join(res.Actions, "\n"); !strings.Contains(actionJoined, "public-repo acknowledgment") {
				t.Errorf("actions did not mention acknowledgment write: %v", res.Actions)
			}
		})
	}
}

func TestInitPrivateRepoProceedsWithoutAcknowledgment(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	seedConfig(t, repo, `{"version":"0.1.0","reviewSkill":true,"other":"keep"}`)
	res, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		VisibilityDetector: staticVisibility(VisibilityPrivate),
	})
	if err != nil {
		t.Fatalf("private repo init failed without acknowledgment: %v", err)
	}
	if res.Visibility != VisibilityPrivate || res.PublicRepoAcknowledged {
		t.Errorf("result visibility=%q acknowledged=%v, want private/false", res.Visibility, res.PublicRepoAcknowledged)
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if _, present := cfg[publicRepoAckField]; present {
		t.Errorf("private repo config must not record %s: %s", publicRepoAckField, raw)
	}
	if string(cfg["other"]) != `"keep"` {
		t.Errorf("other field lost: %s", raw)
	}
	hooksDir, _ := repo.HooksDir()
	if _, err := os.Stat(filepath.Join(hooksDir, "commit-msg")); err != nil {
		t.Errorf("private repo init did not install hooks: %v", err)
	}
	if _, ok := readSkill(t, repo.Root, skill.Targets()[0].RelativePath); !ok {
		t.Errorf("private repo init did not install review skill")
	}

	// A private repo with no existing config also gets no acknowledgment field.
	repo2 := newTempRepo(t)
	exe2 := gateTestExe(t)
	res2, err := Init(repo2, Options{Executable: exe2, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)})
	if err != nil {
		t.Fatalf("private repo init (fresh config): %v", err)
	}
	if res2.PublicRepoAcknowledged {
		t.Errorf("fresh private repo reported acknowledgment")
	}
	raw2, _ := os.ReadFile(filepath.Join(repo2.Root, repoConfigFile))
	if strings.Contains(string(raw2), publicRepoAckField) {
		t.Errorf("fresh private repo config contains acknowledgment: %s", raw2)
	}
}

func TestInitExistingAcknowledgmentAllowsRerun(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	if _, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		AcceptPublicRepo:   expected,
		VisibilityDetector: staticVisibility(VisibilityPublic),
	}); err != nil {
		t.Fatalf("first init: %v", err)
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	before, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rerun, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		VisibilityDetector: staticVisibility(VisibilityPublic),
	})
	if err != nil {
		t.Fatalf("rerun with committed acknowledgment: %v", err)
	}
	if !rerun.PublicRepoAcknowledged || rerun.Visibility != VisibilityPublic {
		t.Errorf("rerun result = ack %v visibility %q", rerun.PublicRepoAcknowledged, rerun.Visibility)
	}
	if len(rerun.Actions) != 0 {
		t.Errorf("rerun actions = %v, want none", rerun.Actions)
	}
	after, _ := os.ReadFile(cfgPath)
	if string(after) != string(before) {
		t.Errorf("rerun changed committed acknowledgment config:\nbefore: %s\nafter: %s", before, after)
	}

	// Manually committed valid acknowledgment also allows a rerun.
	repo2 := newTempRepo(t)
	exe2 := gateTestExe(t)
	expected2 := filepath.Base(repo2.Root)
	body := `{"reviewSkill":true,"` + publicRepoAckField + `":{"acknowledged":true,"repository":"` + expected2 + `","risk":` + quoteJSON(t, PublicRepoRiskStatement) + `}}`
	seedConfig(t, repo2, body)
	if _, err := Init(repo2, Options{Executable: exe2, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityUnknown)}); err != nil {
		t.Fatalf("init with pre-seeded acknowledgment: %v", err)
	}
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInitExistingAcknowledgmentMismatchRequiresFlagAndRefreshes(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	body := `{"version":"0.1.0","reviewSkill":true,"` + publicRepoAckField + `":{"acknowledged":true,"repository":"old/repo","risk":` + quoteJSON(t, PublicRepoRiskStatement) + `}}`
	cfgPath := seedConfig(t, repo, body)

	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPublic)})
	if err == nil {
		t.Fatalf("init accepted acknowledgment for stale repository %q", "old/repo")
	}
	var gateErr *PublicRepoGateError
	if !errors.As(err, &gateErr) || gateErr.Repository != expected || gateErr.WrongValue {
		t.Fatalf("gate error = %v, want missing acknowledgment for %q", err, expected)
	}
	if res.PublicRepoAcknowledged {
		t.Errorf("stale acknowledgment reported satisfied")
	}
	afterFail, _ := os.ReadFile(cfgPath)
	if string(afterFail) != body {
		t.Errorf("gate failure modified config:\n%s", afterFail)
	}

	if _, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		AcceptPublicRepo:   expected,
		VisibilityDetector: staticVisibility(VisibilityPublic),
	}); err != nil {
		t.Fatalf("init with refreshed acknowledgment: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	if err := json.Unmarshal(cfg[publicRepoAckField], &ack); err != nil {
		t.Fatal(err)
	}
	if ack["repository"] != expected || ack["acknowledged"] != true || ack["risk"] != PublicRepoRiskStatement {
		t.Errorf("refreshed acknowledgment = %#v", ack)
	}
	if string(cfg["version"]) != `"0.1.0"` {
		t.Errorf("version field lost on refresh: %s", raw)
	}
}

func TestInitMalformedAcknowledgmentFailsInit(t *testing.T) {
	badValues := []string{
		`"yes"`,
		`null`,
		`[]`,
		`{}`,
		`{"acknowledged":false,"repository":"x","risk":"y"}`,
		`{"acknowledged":"true","repository":"x","risk":"y"}`,
		`{"acknowledged":1,"repository":"x","risk":"y"}`,
		`{"acknowledged":true,"risk":"y"}`,
		`{"acknowledged":true,"repository":"","risk":"y"}`,
		`{"acknowledged":true,"repository":123,"risk":"y"}`,
		`{"acknowledged":true,"repository":"x"}`,
		`{"acknowledged":true,"repository":"x","risk":""}`,
		`{"acknowledged":true,"repository":"x","risk":123}`,
	}
	for _, bad := range badValues {
		t.Run(bad, func(t *testing.T) {
			repo := newTempRepo(t)
			exe := gateTestExe(t)
			expected := filepath.Base(repo.Root)
			body := `{"reviewSkill":true,"` + publicRepoAckField + `":` + bad + `}`
			cfgPath := seedConfig(t, repo, body)
			_, err := Init(repo, Options{
				Executable:         exe,
				Version:            "v0.1.0",
				AcceptPublicRepo:   expected,
				VisibilityDetector: staticVisibility(VisibilityPublic),
			})
			if err == nil {
				t.Fatalf("malformed %s did not fail init", bad)
			}
			var gateErr *PublicRepoGateError
			if errors.As(err, &gateErr) {
				t.Errorf("malformed config produced gate error instead of validation error: %v", err)
			}
			if !strings.Contains(err.Error(), publicRepoAckField) {
				t.Errorf("error does not name %s: %v", publicRepoAckField, err)
			}
			after, _ := os.ReadFile(cfgPath)
			if string(after) != body {
				t.Errorf("malformed acknowledgment config was overwritten: %s", after)
			}
			hooksDir, _ := repo.HooksDir()
			if _, statErr := os.Stat(filepath.Join(hooksDir, "commit-msg")); !os.IsNotExist(statErr) {
				t.Errorf("hook installed despite malformed config")
			}
		})
	}

	// Malformed acknowledgment fails even on a detectable private repo.
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	body := `{"reviewSkill":true,"` + publicRepoAckField + `":"nope"}`
	seedConfig(t, repo, body)
	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: staticVisibility(VisibilityPrivate)}); err == nil {
		t.Errorf("malformed acknowledgment did not fail private-repo init")
	}
}

func TestInitVisibilityFlipPrivateToPublicGatesRerun(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	visibility := VisibilityPrivate
	detector := func(context.Context, RemoteIdentity) Visibility { return visibility }

	if _, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: detector}); err != nil {
		t.Fatalf("private init: %v", err)
	}
	cfgPath := filepath.Join(repo.Root, repoConfigFile)
	before, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(before), publicRepoAckField) {
		t.Fatalf("private init wrote acknowledgment: %s", before)
	}

	// Private -> public flip: rerunning init detects visibility again and gates.
	visibility = VisibilityPublic
	res, err := Init(repo, Options{Executable: exe, Version: "v0.1.0", VisibilityDetector: detector})
	if err == nil {
		t.Fatalf("rerun after private->public flip succeeded without acknowledgment")
	}
	var gateErr *PublicRepoGateError
	if !errors.As(err, &gateErr) || gateErr.Repository != expected || gateErr.Visibility != VisibilityPublic {
		t.Fatalf("gate error = %v, want public gate for %q", err, expected)
	}
	if res.Visibility != VisibilityPublic {
		t.Errorf("flip result visibility = %q, want public", res.Visibility)
	}
	afterFail, _ := os.ReadFile(cfgPath)
	if string(afterFail) != string(before) {
		t.Errorf("gated flip rerun modified config:\n%s", afterFail)
	}

	// Providing the typed acknowledgment lets the flipped repo proceed and records it.
	if _, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		AcceptPublicRepo:   expected,
		VisibilityDetector: detector,
	}); err != nil {
		t.Fatalf("flip rerun with acknowledgment: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	if err := json.Unmarshal(cfg[publicRepoAckField], &ack); err != nil {
		t.Fatalf("ack not recorded after flip: %v\n%s", err, raw)
	}
	if ack["repository"] != expected || ack["acknowledged"] != true || ack["risk"] != PublicRepoRiskStatement {
		t.Errorf("flip acknowledgment = %#v", ack)
	}
}

func TestInitDryRunRespectsPublicRepoGate(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	baseOpts := Options{
		Executable:         exe,
		Version:            "v0.1.0",
		DryRun:             true,
		VisibilityDetector: staticVisibility(VisibilityPublic),
	}

	if _, err := Init(repo, baseOpts); err == nil {
		t.Fatalf("dry-run without acknowledgment succeeded")
	} else {
		var gateErr *PublicRepoGateError
		if !errors.As(err, &gateErr) {
			t.Errorf("dry-run gate error = %T %v", err, err)
		}
	}
	assertNoInitChanges(t, repo)

	wrongOpts := baseOpts
	wrongOpts.AcceptPublicRepo = "wrong/name"
	if _, err := Init(repo, wrongOpts); err == nil {
		t.Fatalf("dry-run with wrong acknowledgment succeeded")
	}
	assertNoInitChanges(t, repo)

	okOpts := baseOpts
	okOpts.AcceptPublicRepo = expected
	res, err := Init(repo, okOpts)
	if err != nil {
		t.Fatalf("dry-run with acknowledgment: %v", err)
	}
	if !res.PublicRepoAcknowledged || res.Visibility != VisibilityPublic {
		t.Errorf("dry-run result ack=%v visibility=%q", res.PublicRepoAcknowledged, res.Visibility)
	}
	joined := strings.Join(res.Actions, "\n")
	if !strings.Contains(joined, "write .promptpacket.json (reviewSkill: true) with public-repo acknowledgment for "+expected) {
		t.Errorf("dry-run plan missing acknowledgment config write:\n%s", joined)
	}
	if !strings.Contains(joined, "install skill promptpacket-review") {
		t.Errorf("dry-run plan missing skill install:\n%s", joined)
	}
	assertNoInitChanges(t, repo)
}

func TestInitPrivateRepoPreservesExistingAcknowledgmentOnOtherConfigUpdate(t *testing.T) {
	repo := newTempRepo(t)
	exe := gateTestExe(t)
	expected := filepath.Base(repo.Root)
	body := `{"reviewSkill":false,"` + publicRepoAckField + `":{"acknowledged":true,"repository":"` + expected + `","risk":` + quoteJSON(t, PublicRepoRiskStatement) + `}}`
	cfgPath := seedConfig(t, repo, body)
	if _, err := Init(repo, Options{
		Executable:         exe,
		Version:            "v0.1.0",
		ReviewSkill:        true,
		VisibilityDetector: staticVisibility(VisibilityPrivate),
	}); err != nil {
		t.Fatalf("private init with existing acknowledgment: %v", err)
	}
	raw, _ := os.ReadFile(cfgPath)
	var cfg map[string]json.RawMessage
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if string(cfg["reviewSkill"]) != "true" {
		t.Errorf("reviewSkill = %s, want true", cfg["reviewSkill"])
	}
	if _, present := cfg[publicRepoAckField]; !present {
		t.Errorf("private config update dropped pre-existing acknowledgment: %s", raw)
	}
}
