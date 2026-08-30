// Command genmanifest validates the hand-authored spec/manifest.json and
// embeds it, gzipped, into internal/manifest/manifest.json.gz.
//
// Grav publishes no machine-readable API spec, so unlike bexio-cli there is
// nothing to extract from: the manifest is the source of truth and a human
// edits it. What this tool contributes is the invariants a hand-edited file
// loses silently — duplicate command paths, a leaf shadowing a group, a path
// placeholder without its positional, an example that is not JSON — plus a
// deterministic build so CI can prove the embed matches the spec.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

const (
	specPath  = "spec/manifest.json"
	embedPath = "internal/manifest/manifest.json.gz"
)

func main() {
	check := flag.Bool("check", false, "verify the embedded manifest matches the spec (no write)")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "genmanifest:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	raw, err := os.ReadFile(specPath)
	if err != nil {
		return err
	}
	m, err := parseSpec(raw)
	if err != nil {
		return err
	}
	if errs := validate(m); len(errs) > 0 {
		return fmt.Errorf("%s is invalid:\n  %s", specPath, strings.Join(errs, "\n  "))
	}
	gz, err := compress(raw)
	if err != nil {
		return err
	}
	if check {
		// Compare the decompressed JSON, not the gzip bytes: deflate output is
		// not stable across Go versions, so a byte-identical spec can compress
		// differently on the machine running the check than on the one that
		// committed the embed.
		existing, err := decompressEmbed()
		if err != nil {
			return err
		}
		if !bytes.Equal(existing, raw) {
			return fmt.Errorf("%s is out of date with %s: run `make generate` and commit the result", embedPath, specPath)
		}
		fmt.Printf("ok: %d operations, embed up to date\n", len(m.Operations))
		return nil
	}
	if err := os.WriteFile(embedPath, gz, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %d operations, %d bytes gzipped\n", embedPath, len(m.Operations), len(gz))
	return nil
}

// parseSpec decodes the spec strictly: an unknown key in a hand-edited file is
// a typo ("permisions") that would otherwise vanish without a trace.
func parseSpec(raw []byte) (*manifest.Manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m manifest.Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %w", specPath, err)
	}
	if m.SchemaVersion != manifest.SchemaVersion {
		return nil, fmt.Errorf("%s: schema_version %d, want %d", specPath, m.SchemaVersion, manifest.SchemaVersion)
	}
	return &m, nil
}

var (
	validMethods    = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	validRisks      = map[string]bool{manifest.RiskRead: true, manifest.RiskWrite: true, manifest.RiskDelete: true, manifest.RiskSend: true}
	validPagination = map[string]bool{manifest.PagPage: true, manifest.PagNone: true}
	validResponses  = map[string]bool{manifest.RespJSON: true, manifest.RespBinary: true}
	validParamTypes = map[string]bool{"string": true, "integer": true, "boolean": true, "array": true}
	validBodyTypes  = map[string]bool{"json": true, "multipart": true}
)

func validate(m *manifest.Manifest) []string {
	var errs []string
	fail := func(op *manifest.Operation, format string, a ...any) {
		errs = append(errs, fmt.Sprintf("%s: %s", strings.Join(op.Command, " "), fmt.Sprintf(format, a...)))
	}

	seen := map[string]bool{}
	for i := range m.Operations {
		op := &m.Operations[i]
		key := strings.Join(op.Command, " ")
		if len(op.Command) == 0 {
			errs = append(errs, fmt.Sprintf("operation %d: empty command", i))
			continue
		}
		if seen[key] {
			fail(op, "duplicate command path")
		}
		seen[key] = true

		if !validMethods[op.Method] {
			fail(op, "invalid method %q", op.Method)
		}
		if !strings.HasPrefix(op.Path, "/") {
			fail(op, "path %q must start with /", op.Path)
		}
		if !validRisks[op.Risk] {
			fail(op, "invalid risk %q", op.Risk)
		}
		if !validPagination[op.Pagination] {
			fail(op, "invalid pagination %q", op.Pagination)
		}
		if !validResponses[op.Response] {
			fail(op, "invalid response %q", op.Response)
		}

		// Path placeholders and positionals must be the same list in the same
		// order: the runtime substitutes them by position.
		var placeholders []string
		for _, seg := range strings.Split(strings.Trim(op.Path, "/"), "/") {
			if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
				placeholders = append(placeholders, strings.Trim(seg, "{}"))
			}
		}
		var positionals []string
		wildcards := 0
		for _, p := range op.Positional {
			positionals = append(positionals, p.Name)
			if !p.Required {
				fail(op, "positional %q must be required", p.Name)
			}
			if p.Wildcard {
				wildcards++
			}
			if !validParamTypes[p.Type] {
				fail(op, "positional %q has invalid type %q", p.Name, p.Type)
			}
		}
		if strings.Join(placeholders, ",") != strings.Join(positionals, ",") {
			fail(op, "path placeholders %v do not match positionals %v", placeholders, positionals)
		}
		// Two greedy placeholders in one template would make matching ambiguous.
		if wildcards > 1 {
			fail(op, "more than one wildcard positional")
		}

		for _, q := range op.Query {
			if !validParamTypes[q.Type] {
				fail(op, "query %q has invalid type %q", q.Name, q.Type)
			}
		}
		if op.Pagination == manifest.PagPage {
			if !hasQuery(op, "page") || !hasQuery(op, "per_page") {
				fail(op, "pagination %q requires page and per_page query params", op.Pagination)
			}
		}

		if op.Body != nil {
			if !validBodyTypes[op.Body.ContentType] {
				fail(op, "invalid body content_type %q", op.Body.ContentType)
			}
			if op.Body.ContentType == "json" && op.Body.Example != "" && !json.Valid([]byte(op.Body.Example)) {
				fail(op, "body example is not valid JSON")
			}
			if op.Body.ContentType == "multipart" && op.Body.Example != "" {
				fail(op, "multipart bodies take no example (help renders --file/--field usage instead)")
			}
		}
		if op.Method == "GET" && op.Body != nil {
			fail(op, "GET with a body")
		}
	}

	// A command path that is also another command's namespace cannot be built:
	// cobra needs the name to be either a group or a leaf.
	for key := range seen {
		for other := range seen {
			if other != key && strings.HasPrefix(other, key+" ") {
				errs = append(errs, fmt.Sprintf("%s: is both a command and a namespace (of %q)", key, other))
			}
		}
	}
	return errs
}

func hasQuery(op *manifest.Operation, name string) bool {
	for _, q := range op.Query {
		if q.Name == name {
			return true
		}
	}
	return false
}

// decompressEmbed returns the JSON inside the committed embed.
func decompressEmbed() ([]byte, error) {
	existing, err := os.ReadFile(embedPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w (run `make generate`)", embedPath, err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(existing))
	if err != nil {
		return nil, fmt.Errorf("%s: %w (run `make generate`)", embedPath, err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("%s: %w (run `make generate`)", embedPath, err)
	}
	return raw, nil
}

// compress gzips the raw spec bytes with a bare header (no mod time or name),
// so regenerating from the same spec with the same toolchain is a no-op diff.
func compress(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
