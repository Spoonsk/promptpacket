package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/setup"
	"github.com/Spoonsk/promptpacket/internal/version"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestNoArgumentsPrintsUsage(t *testing.T) {
	code, stdout, stderr := run(t)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0", code)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, "Usage:") {
		t.Errorf("stdout missing Usage section:\n%s", stdout)
	}
}

func TestHelpFlagAndCommandPrintUsage(t *testing.T) {
	_, want, _ := run(t)
	for _, args := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 {
			t.Errorf("args %v: exit code = %d, want 0", args, code)
		}
		if stderr != "" {
			t.Errorf("args %v: stderr = %q, want empty", args, stderr)
		}
		if stdout != want {
			t.Errorf("args %v: stdout differs from bare invocation:\ngot:\n%s\nwant:\n%s", args, stdout, want)
		}
	}
}

func TestUsageListsAllSubcommands(t *testing.T) {
	_, stdout, _ := run(t, "--help")
	for _, name := range []string{"init", "uninstall", "capture", "backfill", "publish", "redact", "extract", "history", "review-table", "hook"} {
		if !strings.Contains(stdout, name) {
			t.Errorf("usage output missing subcommand %q:\n%s", name, stdout)
		}
	}
	if !strings.Contains(stdout, "implemented") {
		t.Errorf("usage output does not explain implemented commands:\n%s", stdout)
	}
}

func TestVersionOutput(t *testing.T) {
	previous := version.Version
	version.Version = "v9.8.7-test"
	t.Cleanup(func() { version.Version = previous })

	want := "promptpacket v9.8.7-test\n"
	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 {
			t.Errorf("args %v: exit code = %d, want 0", args, code)
			continue
		}
		if stdout != want {
			t.Errorf("args %v: stdout = %q, want %q", args, stdout, want)
		}
		if stderr != "" {
			t.Errorf("args %v: stderr = %q, want empty", args, stderr)
		}
	}
}

func TestDefaultVersionIsDev(t *testing.T) {
	if version.Version != "dev" {
		t.Fatalf("default version.Version = %q, want %q", version.Version, "dev")
	}
	code, stdout, stderr := run(t, "--version")
	if code != 0 || stdout != "promptpacket dev\n" || stderr != "" {
		t.Errorf("--version = (%d, %q, %q), want (0, %q, %q)", code, stdout, stderr, "promptpacket dev\n", "")
	}
}

func TestVersionRejectsInvalidInjectedVersion(t *testing.T) {
	for _, bad := range []string{"1.2.3", "v01.2.3", "v0.1.0+build", "v0.1"} {
		previous := version.Version
		version.Version = bad
		code, stdout, stderr := run(t, "--version")
		version.Version = previous
		if code != 1 {
			t.Errorf("--version with injected %q: exit code = %d, want 1", bad, code)
		}
		if stdout != "" {
			t.Errorf("--version with injected %q: stdout = %q, want empty", bad, stdout)
		}
		if !strings.Contains(stderr, "invalid product version") {
			t.Errorf("--version with injected %q: stderr = %q, want invalid product version", bad, stderr)
		}
		if !strings.Contains(stderr, "promptpacket:") {
			t.Errorf("--version with injected %q: stderr = %q, want binary prefix", bad, stderr)
		}
	}
}

func TestCaptureAndRedactHelpAndUsageErrors(t *testing.T) {
	for _, name := range []string{"capture", "redact"} {
		for _, args := range [][]string{{name, "--help"}, {name, "-h"}, {"help", name}} {
			code, stdout, stderr := run(t, args...)
			if code != 0 {
				t.Errorf("args %v: exit code = %d, want 0", args, code)
				continue
			}
			if stderr != "" {
				t.Errorf("args %v: stderr = %q, want empty", args, stderr)
			}
			if !strings.Contains(stdout, "promptpacket "+name+" — ") {
				t.Errorf("args %v: stdout missing command heading:\n%s", args, stdout)
			}
			if !strings.Contains(stdout, "Usage:\n  promptpacket "+name) {
				t.Errorf("args %v: stdout missing command usage:\n%s", args, stdout)
			}
			if strings.Contains(stdout, "Status: not implemented yet") {
				t.Errorf("args %v: %s still claims not implemented:\n%s", args, name, stdout)
			}
			if !strings.Contains(stdout, "docs/") {
				t.Errorf("args %v: stdout missing docs reference:\n%s", args, stdout)
			}
		}
	}
	// Unknown flags and unexpected positional args are usage errors.
	if code, stdout, stderr := run(t, "capture", "--nope"); code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("capture --nope = (%d, %q, %q), want exit 2 unknown-flag", code, stdout, stderr)
	}
	if code, stdout, stderr := run(t, "capture", "extra"); code != 2 || stdout != "" || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("capture extra = (%d, %q, %q), want exit 2 unexpected-argument", code, stdout, stderr)
	}
	if code, stdout, stderr := run(t, "redact", "--dry-run"); code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("redact --dry-run = (%d, %q, %q), want exit 2 unknown-flag", code, stdout, stderr)
	}
}

func runWithStdin(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	old := os.Stdin
	f, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(stdin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	os.Stdin = f
	t.Cleanup(func() {
		os.Stdin = old
		_ = f.Close()
	})
	var out, errOut bytes.Buffer
	code = Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestRedactCommandAppliesCaptureRedactionFromStdin(t *testing.T) {
	const secret = "sk-CLIredactfixture0000000000000000000000"
	code, stdout, stderr := runWithStdin(t, "Fix the bug with API_KEY="+secret+" and keep [REDACTED:api-key]", "redact")
	if code != 0 || stderr != "" {
		t.Fatalf("redact = code %d stderr %q", code, stderr)
	}
	if strings.Contains(stdout, secret) || !strings.Contains(stdout, "[REDACTED:api-key]") {
		t.Errorf("redact output not redacted: %q", stdout)
	}
	code, stdout, stderr = runWithStdin(t, "Use "+secret, "redact", "--json")
	if code != 0 || stderr != "" {
		t.Fatalf("redact --json = code %d stderr %q", code, stderr)
	}
	var rep struct {
		SchemaVersion string         `json:"schemaVersion"`
		Redacted      string         `json:"redacted"`
		Placeholders  map[string]int `json:"placeholders"`
		Total         int            `json:"totalPlaceholders"`
	}
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("redact --json output not JSON: %v\n%s", err, stdout)
	}
	if rep.SchemaVersion != "promptpacket-redact/0.1" || strings.Contains(rep.Redacted, secret) || rep.Total == 0 || rep.Placeholders["api-key"] == 0 {
		t.Errorf("redact --json report = %+v", rep)
	}
}

func TestImplementedCommandHelp(t *testing.T) {
	for _, name := range []string{"init", "uninstall", "capture", "backfill", "publish", "redact", "extract", "history", "review-table", "hook"} {
		for _, args := range [][]string{{name, "--help"}, {name, "-h"}, {"help", name}} {
			code, stdout, stderr := run(t, args...)
			if code != 0 {
				t.Errorf("args %v: exit code = %d, want 0", args, code)
				continue
			}
			if stderr != "" {
				t.Errorf("args %v: stderr = %q, want empty", args, stderr)
			}
			if !strings.Contains(stdout, "promptpacket "+name+" — ") {
				t.Errorf("args %v: stdout missing command heading:\n%s", args, stdout)
			}
			if !strings.Contains(stdout, "Usage:\n") {
				t.Errorf("args %v: stdout missing usage:\n%s", args, stdout)
			}
		}
	}
}

func TestInitRejectsUnimplementedFlagsAndArguments(t *testing.T) {
	code, stdout, stderr := run(t, "init", "--ecosystem", "npm")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "not implemented yet") {
		t.Errorf("init --ecosystem = (%d, %q, %q), want exit 2 and not-implemented notice", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "extra")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("init extra = (%d, %q, %q), want exit 2 and unexpected-argument message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "--remote")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--remote requires") {
		t.Errorf("init --remote = (%d, %q, %q), want exit 2 and remote-required message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "--no-review-skill", "--review-skill")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "cannot be combined") {
		t.Errorf("init --no-review-skill --review-skill = (%d, %q, %q), want exit 2 and combined-flag message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "--accept-public-repo")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--accept-public-repo requires") {
		t.Errorf("init --accept-public-repo = (%d, %q, %q), want exit 2 and public-repo-name-required message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "--accept-public-repo=")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--accept-public-repo requires") {
		t.Errorf("init --accept-public-repo= = (%d, %q, %q), want exit 2 and public-repo-name-required message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "init", "--accept-public-repo", "   ")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--accept-public-repo requires") {
		t.Errorf("init --accept-public-repo blank = (%d, %q, %q), want exit 2 and public-repo-name-required message", code, stdout, stderr)
	}
}

func TestInitHelpDescribesPublicRepoLock(t *testing.T) {
	for _, args := range [][]string{{"init", "--help"}, {"help", "init"}} {
		code, stdout, stderr := run(t, args...)
		if code != 0 || stderr != "" {
			t.Fatalf("args %v: code=%d stderr=%q", args, code, stderr)
		}
		for _, want := range []string{
			"--accept-public-repo <name>",
			"--accept-public-repo=<name>",
			"Public-repository lock",
			setup.PublicRepoRiskStatement,
			"treated as\npublic",
			"private repository",
			"no background",
		} {
			if !strings.Contains(stdout, want) {
				t.Errorf("args %v: help missing %q:\n%s", args, want, stdout)
			}
		}
	}
}

func TestReviewTableUsageErrors(t *testing.T) {
	code, stdout, stderr := run(t, "review-table")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "missing commit range") {
		t.Errorf("review-table = (%d, %q, %q), want exit 2 and missing-range message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "extra")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("review-table HEAD extra = (%d, %q, %q), want exit 2 and unexpected-argument message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "--nope")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("review-table --nope = (%d, %q, %q), want exit 2 and unknown-flag message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "--verdict", "ship it")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "invalid verdict") {
		t.Errorf("review-table invalid verdict = (%d, %q, %q), want exit 2 and invalid-verdict message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "--verdict", "no action")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "requires externally supplied acceptance criteria") {
		t.Errorf("review-table verdict without criteria = (%d, %q, %q), want exit 2 and criteria-required message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "--criteria", "x", "--criteria-file", "criteria.txt")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "not both") {
		t.Errorf("review-table both criteria sources = (%d, %q, %q), want exit 2 and mutual-exclusion message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "review-table", "HEAD", "--view")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "--view requires a value") || !strings.Contains(stderr, "table, list") {
		t.Errorf("review-table missing --view value = (%d, %q, %q), want exit 2 and --view value message", code, stdout, stderr)
	}
	for _, args := range [][]string{
		{"review-table", "HEAD", "--view", "cards"},
		{"review-table", "HEAD", "--view", ""},
		{"review-table", "HEAD", "--view=cards"},
		{"review-table", "HEAD", "--view="},
		{"review-table", "HEAD", "--view", "LIST"},
	} {
		code, stdout, stderr = run(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "invalid --view") || !strings.Contains(stderr, "table, list") {
			t.Errorf("args %v = (%d, %q, %q), want exit 2 invalid --view message naming table, list", args, code, stdout, stderr)
		}
	}
	for _, args := range [][]string{
		{"review-table", "HEAD", "--table-only", "--verdict", ""},
		{"review-table", "HEAD", "--table-only", "--verdict="},
		{"review-table", "HEAD", "--table-only", "--criteria", "x"},
		{"review-table", "HEAD", "--table-only", "--criteria-file", "criteria.txt"},
		{"review-table", "HEAD", "--table-only", "--json"},
		{"review-table", "HEAD", "--table-only", "--view", "list", "--json"},
	} {
		code, stdout, stderr = run(t, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "--table-only cannot be combined") {
			t.Errorf("args %v = (%d, %q, %q), want exit 2 table-only conflict", args, code, stdout, stderr)
		}
	}
}

func TestExtractUsageErrors(t *testing.T) {
	code, stdout, stderr := run(t, "extract")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "missing commit range") {
		t.Errorf("extract = (%d, %q, %q), want exit 2 and missing-range message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "extract", "one", "two")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unexpected argument") {
		t.Errorf("extract one two = (%d, %q, %q), want exit 2 and unexpected-argument message", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "extract", "--nope")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Errorf("extract --nope = (%d, %q, %q), want exit 2 and unknown-flag message", code, stdout, stderr)
	}
}

func TestHookUnknownName(t *testing.T) {
	code, stdout, stderr := run(t, "hook", "bogus")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "unknown hook") {
		t.Errorf("hook bogus = (%d, %q, %q), want exit 2 and unknown-hook message", code, stdout, stderr)
	}
}

func TestUnknownCommandFails(t *testing.T) {
	code, stdout, stderr := run(t, "nope")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("stderr = %q, want unknown-command message", stderr)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("stderr missing usage:\n%s", stderr)
	}
}

func TestUnknownFlagFails(t *testing.T) {
	code, stdout, stderr := run(t, "--nope")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `unknown flag "--nope"`) {
		t.Errorf("stderr = %q, want unknown-flag message", stderr)
	}
}

func TestHelpUnknownCommandFails(t *testing.T) {
	code, stdout, stderr := run(t, "help", "nope")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2", code)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("stderr = %q, want unknown-command message", stderr)
	}
}
