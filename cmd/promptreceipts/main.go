// Command promptreceipts is the CLI entry point for the promptreceipts binary.
package main

import (
	"os"

	"github.com/Spoonsk/promptreceipts/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
