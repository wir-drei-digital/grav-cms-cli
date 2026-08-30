package cli

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// defaultPageSize is the page size --all requests when the caller did not pick
// one. Grav caps per_page at 100 on media listings, so staying at that keeps
// one code path for every endpoint.
const defaultPageSize = 100

// runAll walks every page of a paginated operation and writes ONE merged JSON
// array built from the raw `data` items of each envelope. This is the only
// place the CLI reshapes a response, and each item reaches stdout exactly as
// the API sent it.
//
// Hitting --max-pages is not silent success: the partial array still goes to
// stdout (it is real data) and the run ends with an "incomplete" error so a
// caller cannot mistake a truncated result for the whole set.
func (a *app) runAll(cmd *cobra.Command, op *manifest.Operation, args []string) error {
	if op.Pagination != manifest.PagPage {
		return api.Usagef("%s does not support --all", cmd.CommandPath())
	}
	if path, _ := cmd.Flags().GetString("dump-headers"); path != "" {
		return api.Usagef("--dump-headers cannot be combined with --all (many responses, one file)")
	}
	base, err := a.buildRequest(cmd, op, args)
	if err != nil {
		return err
	}
	if err := a.forceGate(cmd, op); err != nil {
		return err
	}
	a.applyGlobalFlags(cmd)
	maxPages, _ := cmd.Flags().GetInt("max-pages")

	perPage := defaultPageSize
	if v, err := cmd.Flags().GetInt("per-page"); err == nil && cmd.Flags().Changed("per-page") && v > 0 {
		perPage = v
	}

	var items []json.RawMessage
	complete := false
	for page := 1; page <= maxPages; page++ {
		req := *base
		q := cloneValues(base.Query)
		q.Set("page", strconv.Itoa(page))
		q.Set("per_page", strconv.Itoa(perPage))
		req.Query = q
		resp, err := a.client.Do(cmd.Context(), req)
		if err != nil {
			return err
		}
		var env struct {
			Data []json.RawMessage `json:"data"`
			Meta struct {
				Total   int `json:"total"`
				Page    int `json:"page"`
				PerPage int `json:"per_page"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(resp.Body, &env); err != nil {
			return api.Usagef("--all expects a {data,meta} envelope, got: %.100s", resp.Body)
		}
		items = append(items, env.Data...)
		// meta.total is the authority when present; a short or empty page is
		// the fallback for endpoints that omit it.
		if env.Meta.Total > 0 && len(items) >= env.Meta.Total {
			complete = true
			break
		}
		if len(env.Data) == 0 || len(env.Data) < perPage {
			complete = true
			break
		}
	}

	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, it := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(it)
	}
	buf.WriteString("]\n")
	// Whichever sink the merged array goes to, the incomplete signal outlives
	// it: a truncated file that exits 0 reads as complete data.
	if outPath, _ := cmd.Flags().GetString("output"); outPath != "" {
		if err := a.writeResponse(op, &api.Response{Body: buf.Bytes()}, outPath); err != nil {
			return err
		}
	} else {
		a.stdout.Write(buf.Bytes())
	}

	if !complete {
		return &api.Error{
			Kind:    api.KindIncomplete,
			Message: "hit --max-pages before exhausting results; output on stdout is partial",
		}
	}
	return nil
}

func cloneValues(v url.Values) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string{}, vs...)
	}
	return out
}
