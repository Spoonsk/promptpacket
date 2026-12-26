// Command redaction-corpus runs the synthetic redaction test corpus through
// the redaction engine and prints a per-category catch-rate report.
//
// Exit codes:
//
//	0  corpus loaded, validated and evaluated; report printed. Catch-rate
//	   misses are reported but do not fail the command: the trusted threshold
//	   is set by the maintainer once the corpus exists. CI runs this report
//	   for visibility only.
//	1  malformed corpus or redaction engine error.
//	2  usage error (unknown argument).
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/redaction/corpus"
)

const usage = `Usage:
  redaction-corpus [-h|--help]

Runs every synthetic case in internal/redaction/corpus/cases/*.json through
the deterministic redaction engine and prints per-category catch rates for
secret-bearing cases plus an acceptable-loss over-redaction metric for
near-misses. The report lists placeholder types and counts only; it never
prints prompt text or secret values.

Exit status:
  0  valid corpus evaluated and report printed (catch-rate misses are
     report-only; the trusted threshold is the maintainer's call)
  1  malformed corpus or redaction engine error
  2  usage error
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWith(args, stdout, stderr, corpus.Load, redaction.Redact)
}

func runWith(args []string, stdout, stderr io.Writer, load func() ([]corpus.Case, error), redact corpus.Redactor) int {
	for _, arg := range args {
		switch arg {
		case "-h", "--help":
			io.WriteString(stdout, usage)
			return 0
		default:
			fmt.Fprintf(stderr, "redaction-corpus: unexpected argument %q\n\n%s", arg, usage)
			return 2
		}
	}

	cases, err := load()
	if err != nil {
		fmt.Fprintf(stderr, "redaction-corpus: %v\n", err)
		return 1
	}
	report, err := corpus.Evaluate(cases, redact)
	if err != nil {
		fmt.Fprintf(stderr, "redaction-corpus: %v\n", err)
		return 1
	}
	if err := corpus.WriteReport(stdout, report); err != nil {
		fmt.Fprintf(stderr, "redaction-corpus: writing report: %v\n", err)
		return 1
	}
	return 0
}
