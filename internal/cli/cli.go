// Package cli implements the promptreceipts command-line interface.
//
// init (git-notes wiring, hooks, public-repo lock, reviewSkill config and
// review skill), extract, review-table and the internal hook entry point are
// implemented. capture and redact remain stubs that report their planned
// purpose and exit without side effects; capture and full redaction
// integration are future work.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/extract"
	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/reviewtable"
	"github.com/Spoonsk/promptreceipts/internal/setup"
	"github.com/Spoonsk/promptreceipts/internal/transport"
	"github.com/Spoonsk/promptreceipts/internal/version"
)

const binaryName = "promptreceipts"

// command describes one CLI subcommand and where its behaviour is documented.
type command struct {
	name        string
	summary     string
	docs        string
	implemented bool
	help        string
}

var commands = []command{
	{
		name:        "init",
		summary:     "Wire git hooks, git-notes config, public-repo lock, reviewSkill config and install the review skill",
		docs:        "docs/init-design.md",
		implemented: true,
		help: `promptreceipts init — wire per-clone git hooks/git-notes config, check public-repo lock and install the review skill

Usage:
  promptreceipts init [--dry-run] [--remote <name>] [--accept-public-repo <name>] [--no-review-skill | --review-skill]

Wires per-clone git config (notes fetch refspec, notes.rewriteRef,
notes.rewriteMode=concatenate) and installs warn-only commit-msg, post-commit
and pre-push hook shims, preserving existing user hooks. Writes/updates
.promptreceipts.json reviewSkill and installs the embedded review skill for
OpenCode, Claude Code and VS Code/Copilot stamped with the binary's version.
Idempotent and safe to re-run.

Public-repository lock: before applying any changes init best-effort checks the
selected remote's visibility (GitHub and Azure DevOps API when possible; short
timeout, optional GITHUB_TOKEN/GH_TOKEN or AZURE_DEVOPS_EXT_PAT/AZURE_DEVOPS_PAT).
On a public repository, or when visibility cannot be determined (treated as
public), init requires explicit typed acknowledgment (--accept-public-repo <name>
or --accept-public-repo=<name>) matching the displayed repository name (GitHub
owner/repo, Azure DevOps project/repo, or the repository directory basename when
no supported remote is present). A private repository proceeds without it. The
acknowledgment is recorded in committed .promptreceipts.json; re-running init
re-checks visibility so a private -> public flip is gated. Known gap: without
re-running init there is no background or periodic visibility detection yet.

Risk: This is a public repository (or its visibility could not be determined): anyone who can read this repository can read the redacted prompts stored in its git notes. Redaction reduces the risk of leaking secrets, but it does not eliminate it.

Status: partial implementation — hooks, git-notes wiring, public-repo lock,
reviewSkill config and review-skill installation are implemented;
wrapper/version pin installation and the --ecosystem override are not
implemented yet (see docs/init-design.md).

Flags:
  --dry-run                        Print planned git config changes, writes and hook installs without applying them
  --remote <name>                  Remote whose notes fetch refspec is wired (default: current branch remote, else origin)
  --accept-public-repo <name>      Explicit typed acknowledgment for a public/unknown-visibility repository; must match the displayed repository name
  --no-review-skill                Do not install/update the review skill; records reviewSkill=false in .promptreceipts.json
  --review-skill                   Re-enable and install the review skill, overriding an existing opt-out
  -h, --help                       Show this help

Review skill and table: docs/review.md
Transport details: docs/transport.md`,
	},
	{
		name:    "capture",
		summary: "Capture harness session data into a redacted prompt log",
		docs:    "docs/architecture.md",
	},
	{
		name:    "redact",
		summary: "Apply redaction rules to prompt text (runs at capture time)",
		docs:    "docs/architecture.md",
	},
	{
		name:        "extract",
		summary:     "Extract prompt-log entries for a commit range",
		docs:        "docs/architecture.md",
		implemented: true,
		help: `promptreceipts extract — extract prompt-log entries for a commit range

Usage:
  promptreceipts extract <range>

<range> is either a Git range containing ".." (resolved with
git rev-list --reverse) or a single commit-ish such as HEAD. Output is
deterministic JSON with fields: range, state ("present" | "empty" | "missing"),
commits, commitsWithoutNotes, notesFound, warnings and entries.

"missing" means no commit in the range has a refs/notes/promptreceipts note;
"empty" means a note exists but carries an empty entries array. Entries are
flattened, deduplicated on (conversation.source, conversation.id, entryId),
grouped/ordered by conversation and sequence.

Exit codes: 0 for a valid range (including missing/empty log), 1 for a Git or
malformed-note error, 2 for usage errors.

Transport details: docs/transport.md`,
	},
	{
		name:        "review-table",
		summary:     "Render the prompt/model review table and review states for a commit range",
		docs:        "docs/review.md",
		implemented: true,
		help: `promptreceipts review-table — render the prompt/model review table for a commit range

Usage:
  promptreceipts review-table <range> [--criteria <text> | --criteria-file <path>] [--verdict <value>] [--json]

<range> is either a Git range containing ".." or a single commit-ish such as
HEAD. Notes are read through the deterministic extractor (never by scraping a
PR description); the command renders the prompt/model table with short
conversation identifiers, safely quoted redacted prompts, model display labels
(unresolved marker and optional effort in parentheses) and an optional
reasoning tail.

States are explicit:
  Log state: present | empty | missing (missing log is an advisory finding)
  Acceptance criteria: present (only from --criteria/--criteria-file) | missing
  Verdict: withheld without external criteria or a present log; pending with
  criteria; or emitted with --verdict (no action | follow-up code review |
  suggest rework). The command never invents criteria and never reads criteria
  from the prompt log; --verdict is rejected without external criteria and a
  present log.

Table cells quote/escape entry text as data; entries that appear to instruct
the reviewer are surfaced as findings, never followed. Advisory only: prompt
review never blocks a PR and never replaces code review.

Exit codes: 0 for valid states (including missing/empty log and missing
criteria), 1 for a Git/malformed-note/file error, 2 for usage errors or a
verdict without externally supplied criteria and a present log.

Review details: docs/review.md`,
	},
	{
		name:        "hook",
		summary:     "Internal git hook entry point used by installed hook shims",
		docs:        "docs/transport.md",
		implemented: true,
		help: `promptreceipts hook — internal git hook entry point used by hook shims

Usage:
  promptreceipts hook commit-msg <message-file>
  promptreceipts hook post-commit
  promptreceipts hook pre-push <remote> [remote-url]

Installed hook shims call these during git commit and git push. They are
warn-only: warnings go to stderr and the commands always exit 0 so commits and
pushes are never blocked. Normal use is through promptreceipts init, not by
invoking this directly.

Transport details: docs/transport.md`,
	},
}

// Run executes the CLI with the arguments that follow the binary name and
// returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stdout)
		return 0
	}

	switch args[0] {
	case "-h", "--help":
		printUsage(stdout)
		return 0
	case "help":
		if len(args) == 1 {
			printUsage(stdout)
			return 0
		}
		if len(args) > 2 {
			fmt.Fprintf(stderr, "%s: help accepts at most one command name\n", binaryName)
			return 2
		}
		cmd, ok := lookup(args[1])
		if !ok {
			fmt.Fprintf(stderr, "%s: unknown command %q\n\n", binaryName, args[1])
			printUsage(stderr)
			return 2
		}
		printCommandHelp(stdout, cmd)
		return 0
	case "-v", "--version", "version":
		fmt.Fprintf(stdout, "%s %s\n", binaryName, version.Version)
		return 0
	}

	cmd, ok := lookup(args[0])
	if !ok {
		if strings.HasPrefix(args[0], "-") {
			fmt.Fprintf(stderr, "%s: unknown flag %q\n\n", binaryName, args[0])
		} else {
			fmt.Fprintf(stderr, "%s: unknown command %q\n\n", binaryName, args[0])
		}
		printUsage(stderr)
		return 2
	}
	if cmd.implemented {
		switch cmd.name {
		case "init":
			return runInit(args[1:], stdout, stderr)
		case "extract":
			return runExtract(args[1:], stdout, stderr)
		case "review-table":
			return runReviewTable(args[1:], stdout, stderr)
		case "hook":
			return runHook(args[1:], stdout, stderr)
		}
	}
	return runStub(cmd, args[1:], stdout, stderr)
}

func lookup(name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

// runStub handles a stubbed subcommand. It accepts -h/--help and otherwise
// reports that the command is not implemented yet, exiting cleanly.
func runStub(cmd command, args []string, stdout, stderr io.Writer) int {
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			printCommandHelp(stdout, cmd)
			return 0
		}
	}
	if len(args) > 0 {
		fmt.Fprintf(stderr, "%s %s: unexpected argument %q (this subcommand is not implemented yet)\n", binaryName, cmd.name, args[0])
		fmt.Fprintf(stderr, "Run %q for planned usage.\n", binaryName+" "+cmd.name+" --help")
		return 2
	}

	fmt.Fprintf(stdout, "%s %s: not implemented yet\n\n", binaryName, cmd.name)
	fmt.Fprintf(stdout, "%s\n", cmd.summary)
	if cmd.docs != "" {
		fmt.Fprintf(stdout, "Planned design: %s\n", cmd.docs)
	}
	return 0
}

func runInit(args []string, stdout, stderr io.Writer) int {
	var opts setup.Options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("init")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--dry-run":
			opts.DryRun = true
		case arg == "--no-review-skill":
			opts.NoReviewSkill = true
		case arg == "--review-skill":
			opts.ReviewSkill = true
		case arg == "--ecosystem" || strings.HasPrefix(arg, "--ecosystem="):
			fmt.Fprintf(stderr, "%s init: flag %q is not implemented yet (this build wires git-notes config, hooks, reviewSkill config and the review skill; wrapper/ecosystem pin installation is not implemented yet)\n", binaryName, arg)
			return 2
		case arg == "--remote":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s init: --remote requires a remote name\n", binaryName)
				return 2
			}
			i++
			opts.Remote = args[i]
		case strings.HasPrefix(arg, "--remote="):
			opts.Remote = strings.TrimPrefix(arg, "--remote=")
			if opts.Remote == "" {
				fmt.Fprintf(stderr, "%s init: --remote requires a remote name\n", binaryName)
				return 2
			}
		case arg == "--accept-public-repo":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires the displayed repository name (for example owner/repo)\n", binaryName)
				return 2
			}
			i++
			opts.AcceptPublicRepo = args[i]
			if strings.TrimSpace(opts.AcceptPublicRepo) == "" {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires a non-empty displayed repository name\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--accept-public-repo="):
			opts.AcceptPublicRepo = strings.TrimPrefix(arg, "--accept-public-repo=")
			if strings.TrimSpace(opts.AcceptPublicRepo) == "" {
				fmt.Fprintf(stderr, "%s init: --accept-public-repo requires a non-empty displayed repository name\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s init: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s init: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}
	if opts.NoReviewSkill && opts.ReviewSkill {
		fmt.Fprintf(stderr, "%s init: --no-review-skill and --review-skill cannot be combined\n", binaryName)
		return 2
	}

	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s init: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := setup.Init(repo, opts)
	if err != nil {
		var gateErr *setup.PublicRepoGateError
		if errors.As(err, &gateErr) {
			fmt.Fprintf(stderr, "%s init: %v\n", binaryName, gateErr)
			return 2
		}
		fmt.Fprintf(stderr, "%s init: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	if opts.DryRun {
		fmt.Fprintf(stdout, "%s init (dry run): repository %s\n", binaryName, res.RepoRoot)
		if len(res.Actions) == 0 {
			fmt.Fprintf(stdout, "No changes needed; repository already configured.\n")
		} else {
			for _, a := range res.Actions {
				fmt.Fprintf(stdout, "[dry-run] %s\n", a)
			}
		}
	} else {
		fmt.Fprintf(stdout, "%s init: repository %s\n", binaryName, res.RepoRoot)
		if len(res.Actions) == 0 {
			fmt.Fprintf(stdout, "Already configured; no changes made.\n")
		} else {
			for _, a := range res.Actions {
				fmt.Fprintf(stdout, " - %s\n", a)
			}
		}
	}
	if res.Remote != "" {
		fmt.Fprintf(stdout, "Notes wiring: remote %s fetch refspec, notes.rewriteRef=refs/notes/promptreceipts, notes.rewriteMode=concatenate\n", res.Remote)
	} else {
		fmt.Fprintf(stdout, "Notes wiring: no remote found (fetch refspec skipped); notes.rewriteRef and rewriteMode configured\n")
	}
	fmt.Fprintf(stdout, "Hooks: commit-msg, post-commit, pre-push (warn-only; existing hooks preserved and chained)\n")
	if res.ReviewSkillEnabled {
		fmt.Fprintf(stdout, "Review skill: enabled (version %s) — target paths: %s\n", res.ReviewSkillVersion, strings.Join(res.ReviewSkillPaths, ", "))
	} else {
		fmt.Fprintf(stdout, "Review skill: opted out (.promptreceipts.json reviewSkill=false); existing skill files left untouched\n")
	}
	visibilityLabel := string(res.Visibility)
	if res.Visibility == setup.VisibilityUnknown {
		visibilityLabel = "unknown (treated as public)"
	}
	if res.Visibility == setup.VisibilityPrivate {
		fmt.Fprintf(stdout, "Public-repo lock: visibility %s for %q — private repository; no acknowledgment required\n", visibilityLabel, res.RepositoryName)
	} else {
		fmt.Fprintf(stdout, "Public-repo lock: visibility %s for %q — public-repo acknowledgment accepted\n", visibilityLabel, res.RepositoryName)
	}
	fmt.Fprintf(stdout, "Not implemented by this build of init (planned in docs/init-design.md):\n")
	fmt.Fprintf(stdout, " - wrapper / version pin installation (npm dev dependency, pip pin, config pin + binary cache)\n")
	fmt.Fprintf(stdout, " - --ecosystem override and ecosystem detection for wrapper pins\n")
	fmt.Fprintf(stdout, "Repository config .promptreceipts.json currently records reviewSkill and preserves other fields; version/ecosystem/harnesses pin fields arrive with wrapper/pin installation.\n")
	fmt.Fprintf(stdout, "Per-clone notes config and hooks are not committed; re-run init in every clone.\n")
	return 0
}

func runExtract(args []string, stdout, stderr io.Writer) int {
	spec := ""
	for _, arg := range args {
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("extract")
			printCommandHelp(stdout, cmd)
			return 0
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s extract: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			if spec != "" {
				fmt.Fprintf(stderr, "%s extract: unexpected argument %q\n", binaryName, arg)
				return 2
			}
			spec = arg
		}
	}
	if spec == "" {
		fmt.Fprintf(stderr, "%s extract: missing commit range\nRun %q for usage.\n", binaryName, binaryName+" extract --help")
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s extract: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := extract.ForRange(repo, spec)
	if err != nil {
		fmt.Fprintf(stderr, "%s extract: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(stderr, "%s extract: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runReviewTable(args []string, stdout, stderr io.Writer) int {
	var (
		spec          string
		criteria      string
		criteriaFile  string
		verdictRaw    string
		criteriaGiven bool
		jsonOutput    bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			cmd, _ := lookup("review-table")
			printCommandHelp(stdout, cmd)
			return 0
		case arg == "--json":
			jsonOutput = true
		case arg == "--criteria":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --criteria requires text\n", binaryName)
				return 2
			}
			i++
			criteria = args[i]
			criteriaGiven = true
		case strings.HasPrefix(arg, "--criteria="):
			criteria = strings.TrimPrefix(arg, "--criteria=")
			criteriaGiven = true
		case arg == "--criteria-file":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
			i++
			criteriaFile = args[i]
			if criteriaFile == "" {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
		case strings.HasPrefix(arg, "--criteria-file="):
			criteriaFile = strings.TrimPrefix(arg, "--criteria-file=")
			if criteriaFile == "" {
				fmt.Fprintf(stderr, "%s review-table: --criteria-file requires a path\n", binaryName)
				return 2
			}
		case arg == "--verdict":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "%s review-table: --verdict requires a value (no action | follow-up code review | suggest rework)\n", binaryName)
				return 2
			}
			i++
			verdictRaw = args[i]
		case strings.HasPrefix(arg, "--verdict="):
			verdictRaw = strings.TrimPrefix(arg, "--verdict=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s review-table: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			if spec != "" {
				fmt.Fprintf(stderr, "%s review-table: unexpected argument %q\n", binaryName, arg)
				return 2
			}
			spec = arg
		}
	}
	if spec == "" {
		fmt.Fprintf(stderr, "%s review-table: missing commit range\nRun %q for usage.\n", binaryName, binaryName+" review-table --help")
		return 2
	}
	if criteriaGiven && criteriaFile != "" {
		fmt.Fprintf(stderr, "%s review-table: use either --criteria or --criteria-file, not both\n", binaryName)
		return 2
	}
	if criteriaGiven && strings.TrimSpace(criteria) == "" {
		fmt.Fprintf(stderr, "%s review-table: --criteria requires non-empty criteria text\n", binaryName)
		return 2
	}
	verdict := ""
	if verdictRaw != "" {
		canonical, ok := reviewtable.NormalizeVerdict(verdictRaw)
		if !ok {
			fmt.Fprintf(stderr, "%s review-table: invalid verdict %q (allowed: no action, follow-up code review, suggest rework)\n", binaryName, verdictRaw)
			return 2
		}
		verdict = canonical
	}
	criteriaSource := ""
	if criteriaGiven {
		criteriaSource = "command-line --criteria"
	}
	if criteriaFile != "" {
		data, err := os.ReadFile(criteriaFile)
		if err != nil {
			fmt.Fprintf(stderr, "%s review-table: reading criteria file: %v\n", binaryName, err)
			return 1
		}
		criteria = string(data)
		criteriaSource = "file: " + criteriaFile
	}
	if verdict != "" && strings.TrimSpace(criteria) == "" {
		fmt.Fprintf(stderr, "%s review-table: a verdict requires externally supplied acceptance criteria; criteria are never taken from the prompt log\n", binaryName)
		return 2
	}

	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := extract.ForRange(repo, spec)
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, err)
		return 1
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "%s: warning: %s\n", binaryName, w)
	}
	rendered, err := reviewtable.Render(reviewtable.Input{
		Range:          spec,
		Extract:        res,
		Criteria:       criteria,
		CriteriaSource: criteriaSource,
		Verdict:        verdict,
	})
	if err != nil {
		fmt.Fprintf(stderr, "%s review-table: %v\n", binaryName, err)
		return 2
	}
	if jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rendered.Report); err != nil {
			fmt.Fprintf(stderr, "%s review-table: failed to write output: %v\n", binaryName, err)
			return 1
		}
		return 0
	}
	if _, err := io.WriteString(stdout, rendered.Markdown); err != nil {
		fmt.Fprintf(stderr, "%s review-table: failed to write output: %v\n", binaryName, err)
		return 1
	}
	return 0
}

func runHook(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		cmd, _ := lookup("hook")
		printCommandHelp(stdout, cmd)
		return 0
	}
	if args[0] == "-h" || args[0] == "--help" {
		cmd, _ := lookup("hook")
		printCommandHelp(stdout, cmd)
		return 0
	}
	hookName := args[0]
	switch hookName {
	case "commit-msg", "post-commit", "pre-push":
	default:
		fmt.Fprintf(stderr, "%s hook: unknown hook %q\n", binaryName, hookName)
		return 2
	}
	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s: warning: hook could not locate a git repository; commit/push continues\n", binaryName)
		return 0
	}
	hookErr := func() error {
		switch hookName {
		case "commit-msg":
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				fmt.Fprintf(stderr, "%s: warning: commit-msg hook was called without a message file; commit continues without promptreceipts trailers\n", binaryName)
				return nil
			}
			return transport.HookCommitMsg(repo, args[1], stderr)
		case "post-commit":
			return transport.HookPostCommit(repo, stderr)
		case "pre-push":
			remote := ""
			if len(args) >= 2 {
				remote = args[1]
			}
			return transport.HookPrePush(repo, remote, stderr)
		}
		return nil
	}()
	if hookErr != nil {
		fmt.Fprintf(stderr, "%s: warning: %s hook failed; commit/push continues: %v\n", binaryName, hookName, hookErr)
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "%s — capture, redact, and review the prompts behind AI-assisted code.\n\n", binaryName)
	fmt.Fprintf(w, "Usage:\n  %s <command> [flags]\n  %s help [command]\n\n", binaryName, binaryName)
	fmt.Fprintf(w, "Commands:\n")
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-13s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintf(w, "\nFlags:\n")
	fmt.Fprintf(w, "  -h, --help     Show this help\n")
	fmt.Fprintf(w, "  -v, --version  Print the version\n")
	fmt.Fprintf(w, "\ninit (git-notes wiring, hooks, public-repo lock, reviewSkill config, review skill), extract, review-table and hook are implemented. capture and redact are still stubs that report their planned purpose and exit without doing work.\n")
}

func printCommandHelp(w io.Writer, cmd command) {
	if cmd.implemented && cmd.help != "" {
		fmt.Fprintln(w, cmd.help)
		return
	}
	fmt.Fprintf(w, "%s %s — %s\n\n", binaryName, cmd.name, cmd.summary)
	fmt.Fprintf(w, "Usage:\n  %s %s\n\n", binaryName, cmd.name)
	fmt.Fprintf(w, "Status: not implemented yet\n")
	if cmd.docs != "" {
		fmt.Fprintf(w, "Planned design: %s\n", cmd.docs)
	}
}
