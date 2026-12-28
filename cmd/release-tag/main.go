// Command release-tag validates a git release tag using the shared Go
// semantic-version guardrails in internal/version. The release workflow runs
// it before any build or publish step so tag validation has a single source.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/Spoonsk/promptreceipts/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: release-tag <tag>")
		return 2
	}
	tag := args[0]
	if err := version.ValidateReleaseTag(tag); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	distribution, err := version.DistributionVersion(tag)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "Validated release tag: %s (distribution version %s)\n", tag, distribution)
	return 0
}
