package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// catalogEntry is one operation as `gravcms commands --json` publishes it. It
// is a stable, snake_case projection of the manifest: the schema_version
// alongside it is the contract a consumer pins to.
type catalogEntry struct {
	Command    string           `json:"command"`
	Method     string           `json:"method"`
	Path       string           `json:"path"`
	Risk       string           `json:"risk"`
	Summary    string           `json:"summary,omitempty"`
	Pagination string           `json:"pagination"`
	Response   string           `json:"response"`
	Public     bool             `json:"public,omitempty"`
	IfMatch    bool             `json:"if_match,omitempty"`
	Query      []manifest.Param `json:"query,omitempty"`
	Positional []manifest.Param `json:"positional,omitempty"`
	Body       *manifest.Body   `json:"body,omitempty"`
	// Permissions is advisory: the api.* names Grav's docs associate with the
	// operation. Absent means the docs name none, not that it is ungated; a 403
	// from the server is the authority at runtime.
	Permissions []string `json:"permissions,omitempty"`
}

func (a *app) commandsCommand() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "commands",
		Short: "List every available API command (--json for the machine-readable catalog)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if asJSON {
				out := struct {
					SchemaVersion int            `json:"schema_version"`
					Commands      []catalogEntry `json:"commands"`
				}{SchemaVersion: manifest.SchemaVersion, Commands: []catalogEntry{}}
				for _, op := range a.manifest.Operations {
					out.Commands = append(out.Commands, catalogEntry{
						Command: strings.Join(op.Command, " "), Method: op.Method, Path: op.Path,
						Risk: op.Risk, Summary: op.Summary,
						Pagination: op.Pagination, Response: op.Response,
						Public: op.Public, IfMatch: op.IfMatch,
						Query: op.Query, Positional: op.Positional, Body: op.Body,
						Permissions: op.Permissions,
					})
				}
				return json.NewEncoder(a.stdout).Encode(out)
			}
			for _, op := range a.manifest.Operations {
				fmt.Fprintf(a.stdout, "%-40s %s %s [%s]\n",
					strings.Join(op.Command, " "), op.Method, op.Path, op.Risk)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit machine-readable catalog")
	return cmd
}
