package cli

import (
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

func (a *app) initCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Interactive setup: site URL and credential (needs a terminal)",
		Long: "Interactive setup: asks for the site URL, collects or mints an API key,\n" +
			"verifies it with one read-only call, and stores everything with 0600\n" +
			"permissions.\n\n" +
			"Needs a terminal; agents and scripts configure GRAV_SITE and GRAV_API_KEY\n" +
			"instead (or pipe a password into `gravcms auth mint-key`).",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			interactive := stdioIsTerminal()
			if a.isTerminal != nil {
				interactive = a.isTerminal()
			}
			if !interactive {
				return api.Usagef("gravcms init is interactive and needs a terminal; " +
					"set GRAV_SITE and GRAV_API_KEY instead, or pipe a password into `gravcms auth mint-key --user <u>`")
			}
			p := a.prompt
			if p == nil {
				p = newTermPrompter(os.Stdin, a.stdout)
			}
			return a.runInit(cmd, p)
		},
	}
}

func (a *app) runInit(cmd *cobra.Command, p prompter) error {
	out := a.stdout
	fmt.Fprintln(out, "gravcms setup — connect this machine to a Grav site.")

	// Anything the wizard writes is invisible while these are set; say so
	// before asking questions whose answers would be ignored.
	for _, v := range []string{"GRAV_SITE", "GRAV_API_KEY", "GRAV_TOKEN"} {
		if a.res.FromEnv[v] {
			fmt.Fprintf(out, "note: %s is set in this environment and wins over anything stored here.\n", v)
		}
	}

	rawSite, err := ask(p, "Site URL (e.g. https://example.com): ", false)
	if err != nil {
		return api.Usagef("%v", err)
	}
	if !strings.Contains(rawSite, "://") {
		rawSite = "https://" + rawSite
	}
	site := config.NormalizeSite(rawSite)
	u, perr := url.Parse(site)
	if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return api.Usagef("invalid site URL %q", rawSite)
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost")
	allowHTTP := a.res.AllowHTTP
	if u.Scheme == "http" && !local {
		ok, err := p.Confirm("http:// sends the credential in cleartext. Continue anyway?", false)
		if err != nil || !ok {
			return api.Usagef("aborted: use https, or confirm http explicitly")
		}
		allowHTTP = true
		fmt.Fprintln(out, "note: API calls to this site will need GRAV_ALLOW_HTTP=1 in the environment.")
	}

	c, err := config.Load()
	if err != nil {
		return api.Usagef("%v", err)
	}
	if c.APIKey != "" {
		label := c.APIKeyName
		if label == "" {
			label = "a pasted key"
		}
		ok, err := p.Confirm(fmt.Sprintf("A key (%s) for %s is already stored. Replace it?", label, c.Site), false)
		if err != nil || !ok {
			return api.Usagef("aborted: keeping the existing configuration")
		}
		fmt.Fprintln(out, "note: the old key stays valid at the server until revoked there.")
	}

	haveKey, err := p.Confirm("Do you already have an API key for this site?", false)
	if err != nil {
		return api.Usagef("%v", err)
	}

	var key, keyID, keyUser, keyName string
	timeout := a.client.Timeout
	a.applyGlobalFlags(cmd)
	if a.client.Timeout != 0 {
		timeout = a.client.Timeout
	}

	if haveKey {
		key, err = ask(p, "API key (input hidden): ", true)
		if err != nil {
			return api.Usagef("%v", err)
		}
	} else {
		fmt.Fprintln(out, "Minting one via the API: log in once; the password is not stored.")
		keyUser, err = ask(p, "Username: ", false)
		if err != nil {
			return api.Usagef("%v", err)
		}
		password, err := ask(p, "Password (input hidden): ", true)
		if err != nil {
			return api.Usagef("%v", err)
		}
		login := &api.Client{Site: site, AllowHTTP: allowHTTP, Timeout: timeout}
		pair, err := passwordToken(cmd.Context(), login, keyUser, password, func() (string, error) {
			return ask(p, "2FA code: ", false)
		})
		if err != nil {
			return err
		}
		defer revokeToken(cmd.Context(), login, pair.Refresh)
		jwt := &api.Client{Site: site, AllowHTTP: allowHTTP, Timeout: timeout, Token: pair.Access}
		keyName = "gravcms"
		minted, err := mintKey(cmd.Context(), jwt, keyUser, keyName, 0)
		if err != nil {
			return err
		}
		key, keyID = minted.Key, minted.ID
	}

	// Prove the credential before storing it: a wizard that saves something
	// broken has only moved the failure to the next command.
	verify := &api.Client{Site: site, AllowHTTP: allowHTTP, Timeout: timeout, APIKey: key}
	if _, err := verify.Do(cmd.Context(), api.Request{Method: "GET", Path: "/me", Risk: manifest.RiskRead}); err != nil {
		return err
	}

	c.Site, c.APIKey, c.APIKeyID, c.APIKeyUser, c.APIKeyName = site, key, keyID, keyUser, keyName
	if err := config.Save(c); err != nil {
		return api.Usagef("%v", err)
	}
	path, _ := config.Path()
	fmt.Fprintf(out, "Verified against %s and saved to %s (0600).\nTry: gravcms pages list\n", site, path)
	return nil
}
