package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

func realSpec(t *testing.T) (*manifest.Manifest, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := parseSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m, raw
}

func TestRealSpecValidates(t *testing.T) {
	m, _ := realSpec(t)
	if errs := validate(m); len(errs) > 0 {
		t.Fatalf("spec invalid:\n%s", strings.Join(errs, "\n"))
	}
	if len(m.Operations) < 100 {
		t.Fatalf("only %d operations", len(m.Operations))
	}
}

func TestEmbedMatchesSpec(t *testing.T) {
	// Decompressed comparison, not gzip bytes: deflate output is not stable
	// across Go versions, and this must pass on any toolchain.
	t.Chdir(filepath.Join("..", "..")) // decompressEmbed resolves from the repo root
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decompressEmbed()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(raw) {
		t.Fatal("embedded manifest.json.gz is out of date: run `make generate`")
	}
}

func TestValidateCatchesMistakes(t *testing.T) {
	cases := []struct {
		name string
		op   manifest.Operation
		want string
	}{
		{"bad method", manifest.Operation{Command: []string{"x", "y"}, Method: "FETCH", Path: "/x", Risk: "read", Pagination: "none", Response: "json"}, "invalid method"},
		{"bad risk", manifest.Operation{Command: []string{"x", "y"}, Method: "GET", Path: "/x", Risk: "spicy", Pagination: "none", Response: "json"}, "invalid risk"},
		{"placeholder mismatch", manifest.Operation{Command: []string{"x", "y"}, Method: "GET", Path: "/x/{id}", Risk: "read", Pagination: "none", Response: "json"}, "do not match"},
		{"pagination without params", manifest.Operation{Command: []string{"x", "y"}, Method: "GET", Path: "/x", Risk: "read", Pagination: "page", Response: "json"}, "requires page and per_page"},
		{"invalid example", manifest.Operation{Command: []string{"x", "y"}, Method: "POST", Path: "/x", Risk: "write", Pagination: "none", Response: "json",
			Body: &manifest.Body{ContentType: "json", Example: "{nope"}}, "not valid JSON"},
		{"GET with body", manifest.Operation{Command: []string{"x", "y"}, Method: "GET", Path: "/x", Risk: "read", Pagination: "none", Response: "json",
			Body: &manifest.Body{ContentType: "json"}}, "GET with a body"},
	}
	for _, c := range cases {
		m := &manifest.Manifest{SchemaVersion: 1, Operations: []manifest.Operation{c.op}}
		errs := validate(m)
		found := false
		for _, e := range errs {
			if strings.Contains(e, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want an error containing %q, got %v", c.name, c.want, errs)
		}
	}
}

func TestValidateCatchesDuplicatesAndShadowing(t *testing.T) {
	base := manifest.Operation{Method: "GET", Path: "/x", Risk: "read", Pagination: "none", Response: "json"}
	dup1, dup2 := base, base
	dup1.Command, dup2.Command = []string{"a", "b"}, []string{"a", "b"}
	m := &manifest.Manifest{SchemaVersion: 1, Operations: []manifest.Operation{dup1, dup2}}
	if errs := validate(m); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "duplicate") {
		t.Errorf("want duplicate error, got %v", errs)
	}

	leaf, nested := base, base
	leaf.Command, nested.Command = []string{"a", "b"}, []string{"a", "b", "c"}
	m = &manifest.Manifest{SchemaVersion: 1, Operations: []manifest.Operation{leaf, nested}}
	if errs := validate(m); len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), "namespace") {
		t.Errorf("want namespace error, got %v", errs)
	}
}

func TestParseSpecRejectsUnknownKeys(t *testing.T) {
	if _, err := parseSpec([]byte(`{"schema_version":1,"operations":[{"command":["a","b"],"permisions":["x"]}]}`)); err == nil {
		t.Fatal("want error for unknown key")
	}
}

// TestGoldenCommands pins each operation's command path, method, endpoint and
// risk class. A spec edit that renames a command or changes a gate must show
// up here as a reviewed diff; regenerate with UPDATE_GOLDEN=1 after reading it.
func TestGoldenCommands(t *testing.T) {
	m, _ := realSpec(t)
	var b strings.Builder
	for _, op := range m.Operations {
		fmt.Fprintf(&b, "%s\t%s %s\t%s\n", strings.Join(op.Command, " "), op.Method, op.Path, op.Risk)
	}
	golden := filepath.Join("testdata", "golden_commands.txt")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(golden, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run UPDATE_GOLDEN=1 go test ./tools/genmanifest)", err)
	}
	if string(want) != b.String() {
		t.Fatalf("command list changed; review the diff and re-run with UPDATE_GOLDEN=1\n--- got ---\n%s", b.String())
	}
}
