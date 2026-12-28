package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseTagCommandValidTags(t *testing.T) {
	cases := []struct {
		tag             string
		distributionVer string
	}{
		{tag: "v0.1.0", distributionVer: "0.1.0"},
		{tag: "v0.2.0-rc.1", distributionVer: "0.2.0-rc.1"},
		{tag: "v0.1.0-alpha.beta-2", distributionVer: "0.1.0-alpha.beta-2"},
		{tag: "v0.1.0--rc.1", distributionVer: "0.1.0--rc.1"},
		{tag: "v0.1.0-rc-1", distributionVer: "0.1.0-rc-1"},
		{tag: "v0.1.0-rc--1", distributionVer: "0.1.0-rc--1"},
	}
	for _, tc := range cases {
		var stdout, stderr bytes.Buffer
		code := run([]string{tc.tag}, &stdout, &stderr)
		if code != 0 {
			t.Errorf("run(%q) = %d, stderr %q, want 0", tc.tag, code, stderr.String())
			continue
		}
		if stderr.Len() != 0 {
			t.Errorf("run(%q) stderr = %q, want empty", tc.tag, stderr.String())
		}
		want := "Validated release tag: " + tc.tag + " (distribution version " + tc.distributionVer + ")\n"
		if stdout.String() != want {
			t.Errorf("run(%q) stdout = %q, want %q", tc.tag, stdout.String(), want)
		}
	}
}

func TestReleaseTagCommandInvalidTagsFailValueFree(t *testing.T) {
	invalid := []string{
		"v1",
		"1.2.3",
		"v01.2.3",
		"v1.2",
		"v1.2.3+",
		"v1.2.3+build",
		"v0.1.0-01",
		"v0.1.0-rc..1",
		"v0.1.0-rc.",
		"v0.1.0-.rc",
		"v0.1.0-rc/1",
		"main",
		"refs/heads/main",
	}
	for _, tag := range invalid {
		var stdout, stderr bytes.Buffer
		code := run([]string{tag}, &stdout, &stderr)
		if code != 1 {
			t.Errorf("run(%q) = %d, want 1", tag, code)
		}
		if stdout.Len() != 0 {
			t.Errorf("run(%q) stdout = %q, want empty", tag, stdout.String())
		}
		errText := stderr.String()
		if !strings.HasPrefix(errText, "invalid release tag:") {
			t.Errorf("run(%q) stderr = %q, want invalid-release-tag message", tag, errText)
		}
		if strings.Contains(errText, tag) {
			t.Errorf("run(%q) stderr echoes input tag: %q", tag, errText)
		}
	}
}

func TestReleaseTagCommandUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"v0.1.0", "extra"}} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%v) = %d, want 2", args, code)
		}
		if stdout.Len() != 0 {
			t.Errorf("run(%v) stdout = %q, want empty", args, stdout.String())
		}
		if !strings.Contains(stderr.String(), "usage:") {
			t.Errorf("run(%v) stderr = %q, want usage line", args, stderr.String())
		}
	}
}

func TestReleaseWorkflowUsesGoTagGuardrailBeforeBuildAndPublish(t *testing.T) {
	workflowPath := filepath.Join("..", "..", ".github", "workflows", "release.yml")
	data, err := os.ReadFile(workflowPath)
	if err != nil {
		t.Fatalf("read %s: %v", workflowPath, err)
	}
	workflow := string(data)

	if !strings.Contains(workflow, `if [ "${REF_TYPE:-}" != "tag" ]`) {
		t.Error("release workflow missing REF_TYPE == tag check")
	}
	guardrailCall := `go run ./cmd/release-tag "$TAG"`
	if !strings.Contains(workflow, guardrailCall) {
		t.Errorf("release workflow does not call the shared Go tag guardrail (%s)", guardrailCall)
	}
	if strings.Contains(workflow, `=~`) || strings.Contains(workflow, `--[0-9A-Za-z.-]+`) {
		t.Error("release workflow still carries a shell tag regex; use the Go guardrail as the single source")
	}
	validateIdx := strings.Index(workflow, "name: Validate release tag")
	buildIdx := strings.Index(workflow, "name: Build static release binaries")
	publishIdx := strings.Index(workflow, "name: Publish GitHub Release")
	if validateIdx < 0 || buildIdx < 0 || publishIdx < 0 {
		t.Fatalf("release workflow steps missing: validate=%d build=%d publish=%d", validateIdx, buildIdx, publishIdx)
	}
	if !(validateIdx < buildIdx && buildIdx < publishIdx) {
		t.Errorf("workflow step order: validate=%d build=%d publish=%d, want validate before build before publish", validateIdx, buildIdx, publishIdx)
	}
	if callIdx := strings.Index(workflow, guardrailCall); callIdx < validateIdx || callIdx > buildIdx {
		t.Errorf("guardrail call position %d must be inside the Validate release tag step (%d..%d)", callIdx, validateIdx, buildIdx)
	}
}
