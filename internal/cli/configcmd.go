package cli

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
)

func (a *app) configCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage the gravcms config file (the CLI's own settings — Grav's site config lives under `gravcms settings`)", RunE: groupRunE}
	set := &cobra.Command{
		Use:   "set",
		Short: "Set a config value",
		Args:  cobra.ArbitraryArgs,
		RunE:  keyGroupRunE("set"),
	}

	set.AddCommand(&cobra.Command{
		Use:   "site <url>",
		Short: "Save the Grav site URL (e.g. https://example.com)",
		Long: "Save the Grav site URL, e.g. https://example.com — without the /api/v1 suffix.\n\n" +
			"Refused while an API key for a different site is stored: the key belongs to\n" +
			"its site and must not silently start flowing to another one. Run\n" +
			"`gravcms config unset api-key` first, or `gravcms init` to set up the new\n" +
			"site from scratch.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			site := config.NormalizeSite(args[0])
			if site == "" {
				return api.Usagef("empty site URL")
			}
			if !strings.HasPrefix(site, "http://") && !strings.HasPrefix(site, "https://") {
				return api.Usagef("site URL must start with https:// (or http:// for local sites), got %q", args[0])
			}
			c, err := config.Load()
			if err != nil {
				return api.Usagef("%v", err)
			}
			if c.APIKey != "" && config.NormalizeSite(c.Site) != site {
				return api.Usagef("a stored API key belongs to %s and is never sent to another site; "+
					"run `gravcms config unset api-key` first, or `gravcms init`", c.Site)
			}
			c.Site = site
			if err := config.Save(c); err != nil {
				return api.Usagef("%v", err)
			}
			fmt.Fprintf(a.stdout, "site = %s\n", c.Site)
			return nil
		},
	})

	set.AddCommand(&cobra.Command{
		Use:   "api-key",
		Short: "Read the API key from stdin and save it (0600)",
		Long: "Read the API key from stdin and save it (0600).\n\n" +
			"The key is never taken from the command line — argv is visible to every\n" +
			"process on the machine. Usage: echo $KEY | gravcms config set api-key\n\n" +
			"Requires a stored site (gravcms config set site ...) so the key is bound to\n" +
			"the site it belongs to.",
		// NoArgs is the guardrail: `gravcms config set api-key <secret>` must
		// fail rather than silently accept a key from argv.
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := config.Load()
			if err != nil {
				return api.Usagef("%v", err)
			}
			if c.Site == "" {
				return api.Usagef("no site stored: run `gravcms config set site <url>` first so the key is bound to its site")
			}
			sc := bufio.NewScanner(a.stdin)
			if !sc.Scan() {
				return api.Usagef("no key on stdin; usage: echo $KEY | gravcms config set api-key")
			}
			key := strings.TrimSpace(sc.Text())
			if key == "" {
				return api.Usagef("empty key")
			}
			c.APIKey = key
			// A pasted key has no known server-side identity; whatever a
			// previous mint-key recorded no longer describes it.
			c.APIKeyID, c.APIKeyUser, c.APIKeyName = "", "", ""
			if err := config.Save(c); err != nil {
				return api.Usagef("%v", err)
			}
			fmt.Fprintln(a.stdout, "api key saved")
			return nil
		},
	})

	set.AddCommand(&cobra.Command{
		Use:   "read-only <true|false>",
		Short: "Persist read-only mode",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Parsed strictly: a typo must not quietly leave writes enabled.
			v, err := strconv.ParseBool(args[0])
			if err != nil {
				return api.Usagef("read-only wants true or false, got %q", args[0])
			}
			c, err := config.Load()
			if err != nil {
				return api.Usagef("%v", err)
			}
			c.ReadOnly = v
			if err := config.Save(c); err != nil {
				return api.Usagef("%v", err)
			}
			fmt.Fprintf(a.stdout, "read_only = %v\n", c.ReadOnly)
			return nil
		},
	})

	unset := &cobra.Command{
		Use:   "unset",
		Short: "Remove a config value",
		Args:  cobra.ArbitraryArgs,
		RunE:  keyGroupRunE("unset"),
	}
	for _, k := range []struct {
		use, short, long string
		stored           func(config.Config) bool
		clear            func(*config.Config)
		warn             func(config.Config) string
	}{
		{
			use:   "site",
			short: "Remove the stored site URL",
			long: "Remove the site URL from the config file.\n\n" +
				"A stored API key cannot be used without the site it belongs to, so removing\n" +
				"the site also removes the key. GRAV_SITE in the environment is not touched.",
			stored: func(c config.Config) bool { return c.Site != "" },
			clear: func(c *config.Config) {
				c.Site, c.APIKey, c.APIKeyID, c.APIKeyUser, c.APIKeyName = "", "", "", "", ""
			},
			warn: func(c config.Config) string {
				if c.APIKey == "" {
					return ""
				}
				return "warning: the stored API key was removed with the site it belongs to; " +
					"the key itself stays valid at the server — revoke it there (`gravcms auth logout --revoke` before unsetting, or the admin panel) if it should die"
			},
		},
		{
			use:   "api-key",
			short: "Remove the stored API key (local only; the key stays valid at the server)",
			long: "Remove the API key from the config file.\n\n" +
				"Local removal only: the key itself stays valid at the server until revoked\n" +
				"(`gravcms auth logout --revoke` does both, while the key is still stored).\n" +
				"A key cannot be re-read after creation, so this is not reversible.\n" +
				"GRAV_API_KEY in the environment is not touched.",
			stored: func(c config.Config) bool { return c.APIKey != "" },
			clear: func(c *config.Config) {
				c.APIKey, c.APIKeyID, c.APIKeyUser, c.APIKeyName = "", "", "", ""
			},
			warn: func(c config.Config) string {
				return "warning: the key stays valid at the server; use `gravcms auth logout --revoke` " +
					"(before unsetting) or the admin panel to revoke it"
			},
		},
		{
			use:   "read-only",
			short: "Stop persisting read-only mode (same end state as setting it false)",
			long: "Remove read-only mode from the config file.\n\n" +
				"GRAV_READ_ONLY=1 in the environment still forces read-only afterwards.",
			stored: func(c config.Config) bool { return c.ReadOnly },
			clear:  func(c *config.Config) { c.ReadOnly = false },
		},
	} {
		unset.AddCommand(&cobra.Command{
			Use:   k.use,
			Short: k.short,
			Long:  k.long,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				c, err := config.Load()
				if err != nil {
					return api.Usagef("%v", err)
				}
				// Nothing stored is a success, not an error: "make sure this is
				// not in the file" is the whole point, so a second run is a
				// no-op rather than a failure.
				if !k.stored(c) {
					fmt.Fprintf(a.stdout, "%s was not set\n", k.use)
					return nil
				}
				var warning string
				if k.warn != nil {
					warning = k.warn(c)
				}
				k.clear(&c)
				if err := config.Save(c); err != nil {
					return api.Usagef("%v", err)
				}
				if warning != "" {
					fmt.Fprintln(a.stderr, warning)
				}
				fmt.Fprintf(a.stdout, "%s removed\n", k.use)
				return nil
			},
		})
	}

	path := &cobra.Command{
		Use:   "path",
		Short: "Print the config file location",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := config.Path()
			if err != nil {
				return api.Usagef("%v", err)
			}
			fmt.Fprintln(a.stdout, p)
			return nil
		},
	}

	cmd.AddCommand(set, unset, path)
	return cmd
}

// keyGroupRunE answers `config set` / `config unset` invoked with something
// that is not one of their subcommands. An env-var-shaped key is the expected
// mistake rather than a typo — the two namings sit side by side in the docs —
// so it is answered with the config key it plainly means.
func keyGroupRunE(verb string) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return groupRunE(cmd, args)
		}
		if k := suggestConfigKey(args[0]); k != "" {
			return api.Usagef("config keys are site, api-key and read-only — "+
				"not environment variable names; did you mean `gravcms config %s %s`?", verb, k)
		}
		return groupRunE(cmd, args)
	}
}

// suggestConfigKey maps an env-var-shaped or underscored name onto the config
// key it plainly means.
func suggestConfigKey(given string) string {
	switch strings.TrimPrefix(strings.ToLower(given), "grav_") {
	case "site", "url", "site_url":
		return "site"
	case "api_key", "apikey", "key", "token":
		return "api-key"
	case "read_only", "readonly":
		return "read-only"
	}
	return ""
}
