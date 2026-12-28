// Command promptpacket is the CLI entry point for the promptpacket binary.
package main

import (
	"os"

	"github.com/Spoonsk/promptpacket/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
