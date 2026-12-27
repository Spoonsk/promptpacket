// Package cli implements the promptreceipts command-line interface.
//
// init (git-notes wiring and hooks), extract and the internal hook entry point
// are implemented. capture, redact and review-table remain stubs that report
// their planned purpose and exit without side effects; capture and full
// redaction integration are future work.
package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/extract"
	"github.com/Spoonsk/promptreceipts/internal/gitutil"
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
		summary:     "Wire git hooks and git-notes config (wrapper, repo config and review skill not implemented yet)",
		docs:        "docs/init-design.md",
		implemented: true,
		help: `promptreceipts init — wire per-clone git hooks and git-notes config

Usage:
  promptreceipts init [--dry-run] [--remote <name>]

Wires per-clone git config (notes fetch refspec, notes.rewriteRef,
notes.rewriteMode=concatenate) and installs warn-only commit-msg, post-commit
and pre-push hook shims, preserving existing user hooks. Idempotent and safe
to re-run.

Status: partial implementation — hooks and git-notes wiring are implemented;
wrapper/version pin installation, the committed repository config
(.promptreceipts.json) and review-skill installation are not implemented yet
(see docs/init-design.md).

Flags:
  --dry-run         Print planned git config changes and hook installs without applying them
  --remote <name>   Remote whose notes fetch refspec is wired (default: current branch remote, else origin)
  -h, --help        Show this help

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
		name:    "review-table",
		summary: "Render the prompt/model review table for a commit range",
		docs:    "docs/architecture.md",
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
		case arg == "--ecosystem" || strings.HasPrefix(arg, "--ecosystem=") || arg == "--no-review-skill" || arg == "--review-skill":
			fmt.Fprintf(stderr, "%s init: flag %q is not implemented yet (this build wires git-notes config and hooks only)\n", binaryName, arg)
			return 2
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "%s init: unknown flag %q\n", binaryName, arg)
			return 2
		default:
			fmt.Fprintf(stderr, "%s init: unexpected argument %q\n", binaryName, arg)
			return 2
		}
	}

	repo, err := gitutil.Discover("")
	if err != nil {
		fmt.Fprintf(stderr, "%s init: not a git work tree: %v\n", binaryName, err)
		return 1
	}
	res, err := setup.Init(repo, opts)
	if err != nil {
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
	fmt.Fprintf(stdout, "Not implemented by this build of init (planned in docs/init-design.md):\n")
	fmt.Fprintf(stdout, " - wrapper / version pin installation\n")
	fmt.Fprintf(stdout, " - committed repository config (.promptreceipts.json)\n")
	fmt.Fprintf(stdout, " - review-skill installation\n")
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
	fmt.Fprintf(w, "\ninit (git-notes wiring and hooks), extract and hook are implemented. capture, redact and review-table are still stubs that report their planned purpose and exit without doing work.\n")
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
