package cli

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

var validMethods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}

// apiCommand is the escape hatch for endpoints the manifest does not cover.
// It is deliberately not a bypass: every guardrail still applies, and an
// endpoint the CLI cannot classify is treated as the more dangerous option.
func (a *app) apiCommand() *cobra.Command {
	var queries, headers []string
	cmd := &cobra.Command{
		Use:   "api <METHOD> <path>",
		Short: "Raw authenticated request (escape hatch); guardrails still apply",
		Long: "Raw authenticated request against any Grav API endpoint.\n\n" +
			"The path is relative to /api/v1 and must start with /, e.g. /pages or\n" +
			"/gpm/plugins. Guardrails still apply: a path the manifest knows inherits that\n" +
			"operation's risk class, an unknown mutation requires --force, DELETE always\n" +
			"requires --force, and read-only mode permits GET only.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			method := strings.ToUpper(args[0])
			path := args[1]
			if !validMethods[method] {
				return api.Usagef("method %q not allowed (GET, POST, PUT, PATCH, DELETE)", args[0])
			}
			// The prefix is implied, so a caller who wrote it out means the same
			// request; sending it doubled helps nobody.
			path = strings.TrimPrefix(path, api.Prefix)
			if !strings.HasPrefix(path, "/") {
				return api.Usagef("path must start with / and is relative to %s (e.g. /pages), got %q", api.Prefix, args[1])
			}

			// Read-only is checked first: telling the caller to add --force
			// when the request would be refused anyway is bad advice.
			if a.client.ReadOnly && method != "GET" {
				return api.Usagef("read-only mode: gravcms api allows only GET")
			}

			risk := manifest.RiskWrite
			matched := a.manifest.Find(method, path)
			switch {
			case matched != nil:
				risk = matched.Risk
			case method == "GET":
				risk = manifest.RiskRead
			}
			// An endpoint the manifest cannot classify gets the cautious
			// treatment: unknown mutations are confirmed like a deletion.
			unmatchedMutation := matched == nil && method != "GET"
			needsForce := method == "DELETE" || risk == manifest.RiskDelete ||
				risk == manifest.RiskSend || unmatchedMutation
			if force, _ := cmd.Flags().GetBool("force"); needsForce && !force {
				reason := "risk: " + risk
				if unmatchedMutation {
					reason = "unmatched endpoint, treated as a mutation"
				}
				return api.Usagef("gravcms api %s %s requires --force (%s)", method, path, reason)
			}

			q := url.Values{}
			for _, kv := range queries {
				k, v, ok := strings.Cut(kv, "=")
				if !ok {
					return api.Usagef("--query wants k=v, got %q", kv)
				}
				q.Add(k, v)
			}
			hdr := http.Header{}
			for _, kv := range headers {
				k, v, ok := strings.Cut(kv, ":")
				if !ok || strings.TrimSpace(k) == "" {
					return api.Usagef("--header wants k:v, got %q", kv)
				}
				hdr.Add(strings.TrimSpace(k), strings.TrimSpace(v))
			}
			body, err := a.readJSONBody(cmd)
			if err != nil {
				return err
			}

			// A GET is a read whatever the matched operation says, so read-only
			// mode never blocks it; anything else keeps the class it inherited.
			effectiveRisk := risk
			if method == "GET" {
				effectiveRisk = manifest.RiskRead
			}
			req := api.Request{Method: method, Path: path, Query: q, Risk: effectiveRisk, Headers: hdr}
			if matched != nil {
				req.Public = matched.Public
			}
			if body != nil {
				req.Body, req.ContentType = body, "application/json"
			}
			a.applyGlobalFlags(cmd)
			resp, err := a.client.Do(cmd.Context(), req)
			if err != nil {
				return err
			}
			if err := a.dumpHeaders(cmd, resp); err != nil {
				return err
			}
			outPath, _ := cmd.Flags().GetString("output")
			// The response shape is unknown here; treat it as JSON and let the
			// content type decide whether a trailing newline is safe.
			return a.writeResponse(&manifest.Operation{Response: manifest.RespJSON}, resp, outPath)
		},
	}
	cmd.Flags().String("data", "", "JSON body: literal, @file, or - for stdin")
	cmd.Flags().StringArrayVar(&queries, "query", nil, "query param k=v (repeatable)")
	cmd.Flags().StringArrayVar(&headers, "header", nil, "extra header k:v (repeatable; credential headers are not overridable)")
	return cmd
}
