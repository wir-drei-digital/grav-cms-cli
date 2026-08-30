// Command gravcms is the CLI entry point: it does nothing but hand the process
// arguments to the cli package and turn its result into an exit code.
package main

import (
	"os"

	"github.com/wir-drei-digital/grav-cms-cli/internal/cli"
)

func main() { os.Exit(cli.Execute(os.Args[1:])) }
