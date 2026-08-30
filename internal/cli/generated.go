package cli

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// flagName maps an API parameter name to its CLI flag name: the API speaks
// snake_case, the CLI speaks kebab-case. The original name goes on the wire.
func flagName(param string) string { return strings.ReplaceAll(param, "_", "-") }

// cleanDoc flattens a doc string into one plain line. pflag reads a
// back-quoted word in a usage string as the flag's value type, so back-quotes
// are stripped.
func cleanDoc(doc string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(doc, "`", "")), " ")
}

// groupRunE is what a namespace command does when it is invoked without a
// subcommand. Cobra's default is to print help and exit 0, which reads as
// success to anything checking only the exit code; an incomplete command is a
// usage error and says so.
func groupRunE(cmd *cobra.Command, args []string) error {
	var names []string
	for _, sub := range cmd.Commands() {
		if !sub.Hidden {
			names = append(names, sub.Name())
		}
	}
	return api.Usagef("%s needs a subcommand: %s", cmd.CommandPath(), strings.Join(names, ", "))
}

// addGeneratedCommands hangs one leaf command per manifest operation off root,
// creating the intermediate group commands its command path implies.
// Single-element commands (ping, me, taxonomy, languages) attach directly.
func (a *app) addGeneratedCommands(root *cobra.Command) {
	groups := map[string]*cobra.Command{}
	for i := range a.manifest.Operations {
		op := &a.manifest.Operations[i]
		if len(op.Command) == 0 {
			continue
		}
		parent := root
		for d := 1; d < len(op.Command); d++ {
			key := strings.Join(op.Command[:d], " ")
			g, ok := groups[key]
			if !ok {
				// A namespace may already exist as a hand-written command —
				// `auth` carries status/mint-key/logout alongside the generated
				// setup and password endpoints. Graft onto it rather than
				// registering a duplicate cobra would never route to.
				if existing := findChild(parent, op.Command[d-1]); existing != nil {
					g = existing
				} else {
					g = &cobra.Command{
						Use:   op.Command[d-1],
						Short: op.Command[d-1] + " operations",
						RunE:  groupRunE,
					}
					parent.AddCommand(g)
				}
				groups[key] = g
			}
			parent = g
		}
		parent.AddCommand(a.leafCommand(op))
	}
}

// findChild returns parent's direct subcommand with the given name, nil when
// none exists.
func findChild(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

func (a *app) leafCommand(op *manifest.Operation) *cobra.Command {
	use := op.Command[len(op.Command)-1]
	for _, p := range op.Positional {
		use += " <" + p.Name + ">"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: op.Summary,
		Long:  longHelp(op),
		Args:  cobra.ExactArgs(len(op.Positional)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runOperation(cmd, op, args)
		},
	}
	for _, q := range op.Query {
		usage := cleanDoc(q.Doc)
		if len(q.Enum) > 0 {
			usage += " (one of: " + strings.Join(q.Enum, ", ") + ")"
		}
		switch q.Type {
		case "integer":
			cmd.Flags().Int(flagName(q.Name), 0, usage)
		case "boolean":
			cmd.Flags().Bool(flagName(q.Name), false, usage)
		case "array":
			cmd.Flags().StringArray(flagName(q.Name), nil, usage+" (repeatable)")
		default:
			cmd.Flags().String(flagName(q.Name), "", usage)
		}
	}
	if op.Body != nil {
		switch op.Body.ContentType {
		case "json":
			cmd.Flags().String("data", "", "JSON body: literal, @file, or - for stdin")
		case "multipart":
			cmd.Flags().StringArray("file", nil, "file part as field=@path (repeatable)")
			cmd.Flags().StringArray("field", nil, "scalar part as name=value (repeatable)")
		}
	}
	if op.IfMatch {
		cmd.Flags().String("if-match", "", "ETag for optimistic concurrency (from a get with --dump-headers); 409/412 = stale")
	}
	if op.Pagination != manifest.PagNone {
		cmd.Flags().Bool("all", false, "fetch every page, emit one merged JSON array of data items")
		cmd.Flags().Int("max-pages", 100, "page cap for --all")
	}
	return cmd
}

// longHelp renders everything needed to call the operation without consulting
// the API docs.
func longHelp(op *manifest.Operation) string {
	var b strings.Builder
	if op.Summary != "" {
		b.WriteString(op.Summary + "\n")
	}
	b.WriteString("\n" + op.Method + " " + api.Prefix + op.Path + " (risk: " + op.Risk + ")\n")
	if len(op.Permissions) > 0 {
		b.WriteString("Permissions (advisory): " + strings.Join(op.Permissions, ", ") + "\n")
	}

	if len(op.Positional) > 0 {
		b.WriteString("\nArguments:\n")
		for _, p := range op.Positional {
			b.WriteString("  " + p.Name + " " + p.Type)
			if len(p.Enum) > 0 {
				b.WriteString(" — one of: " + strings.Join(p.Enum, ", "))
			}
			b.WriteString("\n")
			if doc := cleanDoc(p.Doc); doc != "" {
				b.WriteString("      " + doc + "\n")
			}
			if p.Wildcard {
				b.WriteString("      May contain slashes; a leading / is accepted (/blog/post and blog/post are the same).\n")
			}
		}
	}

	if op.Body != nil {
		multipart := op.Body.ContentType == "multipart"
		if len(op.Body.Fields) > 0 {
			if multipart {
				b.WriteString("\nForm parts:\n")
			} else {
				b.WriteString("\nBody fields:\n")
			}
			for _, f := range op.Body.Fields {
				b.WriteString("  " + f.Name + " " + f.Type)
				if f.Required {
					b.WriteString(" (required)")
				}
				if doc := cleanDoc(f.Doc); doc != "" {
					b.WriteString(" — " + doc)
				}
				b.WriteString("\n")
			}
		}
		// The note sits between the table and the example, because it is what
		// stops a reader from taking the example as the only accepted shape.
		if op.Body.Note != "" {
			b.WriteString("\nNote: " + op.Body.Note + "\n")
		}
		switch {
		case multipart:
			b.WriteString(multipartUsage(op))
		case op.Body.Example != "":
			b.WriteString("\nExample body:\n  " + op.Body.Example + "\n")
		}
	}
	if op.Pagination != manifest.PagNone {
		b.WriteString("\nPagination: page/per_page — --all merges every page's data items into one JSON array.\n")
	}
	return b.String()
}

// multipartUsage takes the place of the JSON skeleton on a multipart command:
// those commands register --file and --field and no --data at all.
func multipartUsage(op *manifest.Operation) string {
	var b strings.Builder
	b.WriteString("\nBody: multipart/form-data — built from flags, not from JSON:\n")
	b.WriteString("  --file <part>=@<path>    attach a file (repeatable)\n")
	b.WriteString("  --field <part>=<value>   send a scalar part (repeatable)\n")
	if part := primaryPart(op); part != "" {
		b.WriteString("\nExample:\n  gravcms " + strings.Join(op.Command, " "))
		for _, p := range op.Positional {
			b.WriteString(" <" + p.Name + ">")
		}
		b.WriteString(" --file " + part + "=@/path/to/file\n")
	}
	return b.String()
}

// primaryPart is the form part the example fills in: the first required one,
// else the first file-typed one, else the first declared.
func primaryPart(op *manifest.Operation) string {
	if op.Body == nil || len(op.Body.Fields) == 0 {
		return ""
	}
	for _, f := range op.Body.Fields {
		if f.Required {
			return f.Name
		}
	}
	for _, f := range op.Body.Fields {
		if f.Type == "file" {
			return f.Name
		}
	}
	return op.Body.Fields[0].Name
}

// runOperation turns one parsed command into one API call.
func (a *app) runOperation(cmd *cobra.Command, op *manifest.Operation, args []string) error {
	if all, _ := cmd.Flags().GetBool("all"); all {
		return a.runAll(cmd, op, args)
	}
	req, err := a.buildRequest(cmd, op, args)
	if err != nil {
		return err
	}
	// The gate sits before any I/O: an unconfirmed destructive command must
	// never reach the network.
	if err := a.forceGate(cmd, op); err != nil {
		return err
	}
	a.applyGlobalFlags(cmd)
	resp, err := a.client.Do(cmd.Context(), *req)
	if err != nil {
		return err
	}
	if err := a.dumpHeaders(cmd, resp); err != nil {
		return err
	}
	outPath, _ := cmd.Flags().GetString("output")
	return a.writeResponse(op, resp, outPath)
}

// escapeWildcard prepares a route-like positional for the URL: each segment is
// escaped, slashes stay literal, and one leading slash is tolerated so
// `pages get /blog/post` and `pages get blog/post` are the same call.
func escapeWildcard(v string) string {
	segs := strings.Split(strings.TrimPrefix(v, "/"), "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

func (a *app) buildRequest(cmd *cobra.Command, op *manifest.Operation, args []string) (*api.Request, error) {
	path := op.Path
	for i, p := range op.Positional {
		val := args[i]
		if p.Wildcard {
			val = escapeWildcard(val)
			if val == "" {
				return nil, api.Usagef("%s: %s must not be empty", cmd.CommandPath(), p.Name)
			}
		} else {
			if val == "" {
				return nil, api.Usagef("%s: %s must not be empty", cmd.CommandPath(), p.Name)
			}
			val = url.PathEscape(val)
		}
		path = strings.Replace(path, "{"+p.Name+"}", val, 1)
	}
	q := url.Values{}
	for _, param := range op.Query {
		fn := flagName(param.Name)
		if !cmd.Flags().Changed(fn) {
			continue // only what the caller actually asked for goes on the wire
		}
		switch param.Type {
		case "integer":
			v, _ := cmd.Flags().GetInt(fn)
			q.Set(param.Name, strconv.Itoa(v))
		case "boolean":
			v, _ := cmd.Flags().GetBool(fn)
			q.Set(param.Name, strconv.FormatBool(v))
		case "array":
			vs, _ := cmd.Flags().GetStringArray(fn)
			for _, v := range vs {
				q.Add(param.Name, v)
			}
		default:
			v, _ := cmd.Flags().GetString(fn)
			q.Set(param.Name, v)
		}
	}
	for _, param := range op.Query {
		if param.Required && q.Get(param.Name) == "" && len(q[param.Name]) == 0 {
			return nil, api.Usagef("%s requires --%s", cmd.CommandPath(), flagName(param.Name))
		}
	}
	req := &api.Request{Method: op.Method, Path: path, Query: q, Risk: op.Risk, Public: op.Public}
	if op.IfMatch {
		if etag, _ := cmd.Flags().GetString("if-match"); etag != "" {
			req.Headers = map[string][]string{"If-Match": {etag}}
		}
	}
	if op.Body != nil {
		switch op.Body.ContentType {
		case "json":
			body, err := a.readJSONBody(cmd)
			if err != nil {
				return nil, err
			}
			if body == nil && op.Body.Required {
				return nil, api.Usagef("%s requires --data (JSON literal, @file, or - for stdin)", cmd.CommandPath())
			}
			if body != nil {
				req.Body, req.ContentType = body, "application/json"
			}
		case "multipart":
			body, ctype, err := a.readMultipartBody(cmd)
			if err != nil {
				return nil, err
			}
			req.Body, req.ContentType = body, ctype
		}
	}
	return req, nil
}

func (a *app) applyGlobalFlags(cmd *cobra.Command) {
	if v, err := cmd.Flags().GetBool("verbose"); err == nil && v {
		a.client.Verbose = a.stderr
	}
	if d, err := cmd.Flags().GetDuration("timeout"); err == nil {
		a.client.Timeout = d
	}
}

// forceGate refuses delete- and send-class operations that were not confirmed
// with --force. It runs before any network I/O, so an unconfirmed command has
// no side effects at all.
func (a *app) forceGate(cmd *cobra.Command, op *manifest.Operation) error {
	if op.Risk != manifest.RiskDelete && op.Risk != manifest.RiskSend {
		return nil
	}
	if force, _ := cmd.Flags().GetBool("force"); force {
		return nil
	}
	return api.Usagef("%s is a %s-class operation (%s %s); re-run with --force to confirm",
		cmd.CommandPath(), op.Risk, op.Method, op.Path)
}
