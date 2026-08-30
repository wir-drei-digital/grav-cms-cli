package manifest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"testing"
)

func gzipped(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(raw)
	zw.Close()
	return buf.Bytes()
}

func TestParseRejectsWrongSchemaVersion(t *testing.T) {
	gz := gzipped(t, Manifest{SchemaVersion: 99})
	if _, err := Parse(gz); err == nil {
		t.Fatal("want error for schema_version 99")
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	if _, err := Parse([]byte("not gzip")); err == nil {
		t.Fatal("want error for non-gzip input")
	}
}

func TestLoadEmbedded(t *testing.T) {
	m, err := Load()
	if err != nil {
		t.Fatalf("embedded manifest unreadable: %v", err)
	}
	if len(m.Operations) < 100 {
		t.Fatalf("embedded manifest has %d operations, want >= 100", len(m.Operations))
	}
}

func testManifest() *Manifest {
	return &Manifest{SchemaVersion: 1, Operations: []Operation{
		{Command: []string{"pages", "list"}, Method: "GET", Path: "/pages", Risk: RiskRead},
		{Command: []string{"pages", "get"}, Method: "GET", Path: "/pages/{route}", Risk: RiskRead,
			Positional: []Param{{Name: "route", Required: true, Type: "string", Wildcard: true}}},
		{Command: []string{"pages", "media", "list"}, Method: "GET", Path: "/pages/{route}/media", Risk: RiskRead,
			Positional: []Param{{Name: "route", Required: true, Type: "string", Wildcard: true}}},
		{Command: []string{"pages", "media", "delete"}, Method: "DELETE", Path: "/pages/{route}/media/{filename}", Risk: RiskDelete,
			Positional: []Param{
				{Name: "route", Required: true, Type: "string", Wildcard: true},
				{Name: "filename", Required: true, Type: "string"}}},
		{Command: []string{"pages", "batch"}, Method: "POST", Path: "/pages/batch", Risk: RiskDelete},
		{Command: []string{"pages", "create"}, Method: "POST", Path: "/pages", Risk: RiskWrite},
	}}
}

func TestFindLiteralBeatsWildcard(t *testing.T) {
	m := testManifest()
	// /pages/batch matches both the literal batch op and GET-less... method
	// filters first, so POST /pages/batch must find the batch op, not create.
	op := m.Find("POST", "/pages/batch")
	if op == nil || op.Command[len(op.Command)-1] != "batch" {
		t.Fatalf("POST /pages/batch resolved to %v", op)
	}
}

func TestFindWildcardSpansSegments(t *testing.T) {
	m := testManifest()
	op := m.Find("GET", "/pages/blog/my-post")
	if op == nil || op.Command[1] != "get" {
		t.Fatalf("GET /pages/blog/my-post resolved to %v", op)
	}
	// The media suffix must win over the wildcard swallowing "media".
	op = m.Find("GET", "/pages/blog/my-post/media")
	if op == nil || op.Command[len(op.Command)-1] != "list" || op.Command[1] != "media" {
		t.Fatalf("GET /pages/blog/my-post/media resolved to %v", op)
	}
	op = m.Find("DELETE", "/pages/blog/my-post/media/hero.jpg")
	if op == nil || op.Command[len(op.Command)-1] != "delete" {
		t.Fatalf("DELETE .../media/hero.jpg resolved to %v", op)
	}
}

func TestFindNoMatch(t *testing.T) {
	m := testManifest()
	if op := m.Find("PUT", "/pages"); op != nil {
		t.Fatalf("PUT /pages should not match, got %v", op)
	}
	if op := m.Find("GET", "/nope"); op != nil {
		t.Fatalf("GET /nope should not match, got %v", op)
	}
}

func TestFindOnRealManifest(t *testing.T) {
	m, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		method, path, wantCmd string
	}{
		{"GET", "/pages/blog/post", "pages get"},
		{"PATCH", "/pages/blog/post", "pages update"},
		{"DELETE", "/pages/blog/post/media/x.jpg", "pages media delete"},
		{"POST", "/pages/blog/post/move", "pages move"},
		{"GET", "/config/plugins/admin", "settings get"},
		{"DELETE", "/media/folders/a/b", "media folders delete"},
		{"DELETE", "/media/sub/dir/file.jpg", "media delete"},
		{"POST", "/gpm/install", "gpm install"},
		{"GET", "/flex-objects/contacts/abc/media", "flex media list"},
	}
	for _, c := range cases {
		op := m.Find(c.method, c.path)
		if op == nil {
			t.Errorf("%s %s: no match", c.method, c.path)
			continue
		}
		if got := joinCmd(op.Command); got != c.wantCmd {
			t.Errorf("%s %s: got %q, want %q", c.method, c.path, got, c.wantCmd)
		}
	}
}

func joinCmd(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " "
		}
		out += p
	}
	return out
}
