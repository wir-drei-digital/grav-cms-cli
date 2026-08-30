package cli

import (
	"time"

	"github.com/spf13/cobra"
)

func (a *app) newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "gravcms",
		Short: "CLI for the Grav CMS REST API, built for agents: JSON in, JSON out",
		Long: "CLI for the Grav CMS REST API, built for agents: JSON in, JSON out.\n\n" +
			"Point it at a site with GRAV_SITE and authenticate with GRAV_API_KEY (or run\n" +
			"`gravcms init` once). stdout carries the API response and nothing else; errors\n" +
			"are one line of JSON on stderr. Exit codes: 0 success, 1 API/network error,\n" +
			"2 usage error.\n\n" +
			"Run `gravcms commands --json` for the machine-readable catalog of every operation.",
		// The root is a namespace like any other: `gravcms` alone names no
		// operation. Cobra's default is to print help on stdout and exit 0, which
		// both breaks the stdout contract (only an API response belongs there) and
		// reads as success to anything checking the exit code. `gravcms --help`
		// still prints the overview, on the help path where it belongs.
		RunE:          groupRunE,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().Bool("verbose", false, "log requests to stderr (credentials redacted)")
	root.PersistentFlags().Duration("timeout", 30*time.Second, "per-attempt HTTP timeout")
	root.PersistentFlags().Bool("force", false, "confirm delete- and send-class operations")
	root.PersistentFlags().String("output", "", "write response body to file instead of stdout")
	root.PersistentFlags().String("dump-headers", "", "write response headers as JSON to file (ETag, Location, ...)")
	root.AddCommand(a.initCommand(), a.versionCommand(), a.commandsCommand(), a.configCommand(), a.authCommand(), a.apiCommand())
	a.addGeneratedCommands(root)
	return root
}
