package cli

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

func (a *app) authCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "auth", Short: "Credential management", RunE: groupRunE}
	cmd.AddCommand(a.authStatusCommand(), a.authMintKeyCommand(), a.authLogoutCommand())
	return cmd
}

// authStatus is the shape `gravcms auth status` prints: one line of JSON,
// offline, never a secret.
type authStatus struct {
	Mode       string `json:"mode"` // "api_key" | "token" | "none"
	Site       string `json:"site,omitempty"`
	SiteSource string `json:"site_source,omitempty"` // "env" | "config"
	KeySource  string `json:"key_source,omitempty"`  // "env" | "config", api_key mode only
	KeyName    string `json:"key_name,omitempty"`
	KeyUser    string `json:"key_user,omitempty"`
	// StoredKeyDropped reports a config-file key that was NOT used because
	// GRAV_SITE names a different site than the key belongs to. Treat it as
	// "no working credential" whatever else looks configured.
	StoredKeyDropped bool   `json:"stored_key_dropped,omitempty"`
	ReadOnly         bool   `json:"read_only,omitempty"`
	Hint             string `json:"hint,omitempty"`
}

func (a *app) authStatusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Report the active credential as one line of JSON (offline, no secrets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			s := authStatus{ReadOnly: a.res.ReadOnly, Site: a.res.Site, StoredKeyDropped: a.res.StoredKeyDropped}
			switch {
			case a.res.FromEnv["GRAV_SITE"]:
				s.SiteSource = "env"
			case a.res.Site != "":
				s.SiteSource = "config"
			}
			switch {
			case a.res.APIKey != "":
				s.Mode = "api_key"
				if a.res.FromEnv["GRAV_API_KEY"] {
					s.KeySource = "env"
				} else {
					s.KeySource = "config"
					s.KeyName, s.KeyUser = a.res.KeyName, a.res.KeyUser
				}
			case a.res.Token != "":
				s.Mode = "token"
				s.Hint = "GRAV_TOKEN is a JWT and expires (typically after an hour); prefer an API key for anything unattended"
			default:
				s.Mode = "none"
				s.Hint = "set GRAV_API_KEY, or run `gravcms init` (interactive) or `gravcms auth mint-key`"
				if a.res.StoredKeyDropped {
					s.Hint = "the stored API key belongs to a different site than GRAV_SITE names and is not sent across sites; " +
						"unset GRAV_SITE to use the stored site, or provide GRAV_API_KEY for this one"
				}
			}
			if a.res.Site == "" && s.Hint == "" {
				s.Hint = "no site configured: set GRAV_SITE or run `gravcms init`"
			}
			return json.NewEncoder(a.stdout).Encode(s)
		},
	}
}

func (a *app) authMintKeyCommand() *cobra.Command {
	var user, name, totp string
	var expiry int
	var print bool
	cmd := &cobra.Command{
		Use:   "mint-key",
		Short: "Exchange username+password for a durable API key (password never stored)",
		Long: "Exchange a Grav username and password for an API key, via the API itself:\n" +
			"log in (handling a 2FA challenge if the account has one), mint a key named\n" +
			"--name, store it in the config file, and revoke the login session. The\n" +
			"password is read from the terminal, or from stdin when piped — never argv —\n" +
			"and exists only for the duration of the command.\n\n" +
			"Non-interactive use: echo $PASSWORD | gravcms auth mint-key --user admin\n" +
			"(add --totp <code> if the account has 2FA).\n\n" +
			"--print writes the server's key response to stdout instead of storing\n" +
			"anything — for provisioning a key that belongs somewhere else (CI, another\n" +
			"machine). The plaintext key appears only there; it cannot be re-read later.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if user == "" {
				return api.Usagef("--user is required")
			}
			if a.res.Site == "" {
				return api.Usagef("no site configured: set GRAV_SITE, `gravcms config set site <url>`, or run `gravcms init`")
			}

			password, err := a.readSecret("Password for " + user + ": ")
			if err != nil {
				return err
			}
			totpFn := func() (string, error) {
				if totp != "" {
					return totp, nil
				}
				return a.readSecret("2FA code: ")
			}

			// A fresh client per credential stage: the app client carries
			// whatever credential resolution found, which is exactly what this
			// flow must not depend on.
			login := &api.Client{Site: a.res.Site, AllowHTTP: a.res.AllowHTTP, ReadOnly: a.res.ReadOnly}
			a.applyGlobalFlags(cmd)
			login.Timeout, login.Verbose = a.client.Timeout, a.client.Verbose

			pair, err := passwordToken(cmd.Context(), login, user, password, totpFn)
			if err != nil {
				return err
			}
			defer revokeToken(cmd.Context(), login, pair.Refresh)

			jwt := &api.Client{Site: a.res.Site, AllowHTTP: a.res.AllowHTTP, ReadOnly: a.res.ReadOnly,
				Token: pair.Access, Timeout: login.Timeout, Verbose: login.Verbose}
			minted, err := mintKey(cmd.Context(), jwt, user, name, expiry)
			if err != nil {
				return err
			}

			if print {
				// The one deliberate secret on stdout: the caller asked for the
				// key in order to carry it elsewhere.
				a.stdout.Write(append(minted.Raw, '\n'))
				return nil
			}

			c, err := config.Load()
			if err != nil {
				return api.Usagef("%v", err)
			}
			if c.APIKey != "" {
				fmt.Fprintln(a.stderr, "note: replacing the previously stored key locally; it stays valid at the server until revoked")
			}
			c.Site = a.res.Site
			c.APIKey, c.APIKeyID, c.APIKeyUser, c.APIKeyName = minted.Key, minted.ID, user, name
			if err := config.Save(c); err != nil {
				return api.Usagef("%v", err)
			}

			// Prove the stored credential works before claiming success.
			verify := &api.Client{Site: a.res.Site, AllowHTTP: a.res.AllowHTTP,
				APIKey: minted.Key, Timeout: login.Timeout, Verbose: login.Verbose}
			if _, err := verify.Do(cmd.Context(), api.Request{Method: "GET", Path: "/me", Risk: manifest.RiskRead}); err != nil {
				fmt.Fprintln(a.stderr, "warning: key stored, but verifying it against GET /me failed; check `gravcms me`")
			}
			fmt.Fprintf(a.stdout, "api key %q stored for %s (user %s)\n", name, a.res.Site, user)
			if a.res.FromEnv["GRAV_API_KEY"] {
				fmt.Fprintln(a.stderr, "note: GRAV_API_KEY is set in this environment and wins over the stored key while it is set")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&user, "user", "", "Grav username to log in and mint the key for")
	cmd.Flags().StringVar(&name, "name", "gravcms", "label for the new key")
	cmd.Flags().IntVar(&expiry, "expiry", 0, "days until the key expires (0 = no expiry)")
	cmd.Flags().StringVar(&totp, "totp", "", "2FA code, for accounts that need one (prompted when interactive)")
	cmd.Flags().BoolVar(&print, "print", false, "print the key response to stdout instead of storing it")
	return cmd
}

// readSecret takes a secret from the terminal without echo, or, when stdin is
// not a terminal, reads one line from it — the documented non-interactive
// path. Never from argv.
func (a *app) readSecret(promptText string) (string, error) {
	interactive := stdioIsTerminal()
	if a.isTerminal != nil {
		interactive = a.isTerminal()
	}
	if interactive {
		p := a.prompt
		if p == nil {
			p = newTermPrompter(os.Stdin, a.stderr)
		}
		s, err := ask(p, promptText, true)
		if err != nil {
			return "", api.Usagef("reading secret: %v", err)
		}
		return s, nil
	}
	sc := bufio.NewScanner(a.stdin)
	if !sc.Scan() {
		return "", api.Usagef("no terminal and nothing on stdin; pipe the secret: echo $SECRET | gravcms ...")
	}
	s := strings.TrimSpace(sc.Text())
	if s == "" {
		return "", api.Usagef("empty secret on stdin")
	}
	return s, nil
}

func (a *app) authLogoutCommand() *cobra.Command {
	var revoke bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored API key (--revoke also deletes it server-side)",
		Long: "Remove the stored API key from the config file.\n\n" +
			"By default the removal is local only and the key stays valid at the server.\n" +
			"--revoke first deletes it server-side (DELETE /users/<user>/api-keys/<id>,\n" +
			"authenticated by the key itself) — possible only for keys this CLI minted,\n" +
			"since a pasted key's server-side id is unknown here.\n\n" +
			"GRAV_API_KEY in the environment is never touched and keeps winning while set.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := config.Load()
			if err != nil {
				return api.Usagef("%v", err)
			}
			if c.APIKey == "" {
				fmt.Fprintln(a.stdout, "no api key stored")
				return nil
			}
			if revoke {
				if c.APIKeyID == "" || c.APIKeyUser == "" {
					return api.Usagef("cannot revoke: the stored key's server-side id is unknown (it was pasted, not minted); " +
						"revoke it in the admin panel or with `gravcms users api-keys delete <user> <keyId> --force`, then `gravcms auth logout`")
				}
				cl := &api.Client{Site: config.NormalizeSite(c.Site), APIKey: c.APIKey, AllowHTTP: a.res.AllowHTTP}
				a.applyGlobalFlags(cmd)
				cl.Timeout, cl.Verbose = a.client.Timeout, a.client.Verbose
				_, err := cl.Do(cmd.Context(), api.Request{
					Method: "DELETE",
					Path:   "/users/" + escapeWildcard(c.APIKeyUser) + "/api-keys/" + escapeWildcard(c.APIKeyID),
					Risk:   manifest.RiskDelete,
				})
				if err != nil {
					// The local copy is NOT deleted on a failed revoke: dropping
					// it would leave a live credential nobody can revoke anymore.
					return err
				}
			}
			c.APIKey, c.APIKeyID, c.APIKeyUser, c.APIKeyName = "", "", "", ""
			if err := config.Save(c); err != nil {
				return api.Usagef("%v", err)
			}
			if revoke {
				fmt.Fprintln(a.stdout, "api key revoked and removed")
			} else {
				fmt.Fprintln(a.stderr, "warning: the key stays valid at the server; use --revoke (for minted keys) or the admin panel to kill it")
				fmt.Fprintln(a.stdout, "api key removed locally")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&revoke, "revoke", false, "also delete the key server-side before removing it locally")
	return cmd
}
