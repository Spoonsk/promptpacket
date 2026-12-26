// Package cli implements the promptreceipts command-line interface.
//
// Every subcommand is a stub: it reports its planned purpose and exits without
// side effects. Capture, redaction, transport and review logic are not
// implemented yet.
package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/Spoonsk/promptreceipts/internal/version"
)

const binaryName = "promptreceipts"

// command describes one CLI subcommand and where its planned behaviour is
// documented.
type command struct {
	name    string
	summary string
	docs    string
}

var commands = []command{
	{
		name:    "init",
		summary: "Install the pinned wrapper, wire git hooks and notes config, write repo config, install the review skill",
		docs:    "docs/init-design.md",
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
		name:    "extract",
		summary: "Extract prompt-log entries for a commit range",
		docs:    "docs/architecture.md",
	},
	{
		name:    "review-table",
		summary: "Render the prompt/model review table for a commit range",
		docs:    "docs/architecture.md",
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
		fmt.Fprintf(stderr, "%s %s: unexpected argument %q (the skeleton accepts no arguments yet)\n", binaryName, cmd.name, args[0])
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
	fmt.Fprintf(w, "\nCurrent builds are a CLI skeleton: each subcommand reports its planned purpose and exits without doing work.\n")
}

func printCommandHelp(w io.Writer, cmd command) {
	fmt.Fprintf(w, "%s %s — %s\n\n", binaryName, cmd.name, cmd.summary)
	fmt.Fprintf(w, "Usage:\n  %s %s\n\n", binaryName, cmd.name)
	fmt.Fprintf(w, "Status: not implemented yet\n")
	if cmd.docs != "" {
		fmt.Fprintf(w, "Planned design: %s\n", cmd.docs)
	}
}
