package cli

import (
	"strings"
	"testing"
)

func TestAPIEscapeHatchBasics(t *testing.T) {
	f := newFixture(t, okJSON(`{"data":[]}`))
	if code := f.run(t, "api", "GET", "/pages"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if f.lastRequest(t).Path != "/api/v1/pages" {
		t.Fatalf("path %q", f.lastRequest(t).Path)
	}
	// A caller who writes the /api/v1 prefix means the same request.
	if code := f.run(t, "api", "GET", "/api/v1/pages"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if f.lastRequest(t).Path != "/api/v1/pages" {
		t.Fatalf("prefixed path %q", f.lastRequest(t).Path)
	}
}

func TestAPIEscapeHatchInheritsRisk(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	// DELETE /pages/{route} is delete-class in the manifest: --force required.
	if code := f.run(t, "api", "DELETE", "/pages/blog/x"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if len(*f.requests) != 0 {
		t.Fatal("unforced delete reached the network")
	}
	if code := f.run(t, "api", "DELETE", "/pages/blog/x", "--force"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	// A write-class matched endpoint runs unconfirmed.
	if code := f.run(t, "api", "POST", "/pages", "--data", `{"route":"/x","title":"X"}`); code != 0 {
		t.Fatalf("matched write: exit %d: %s", code, f.stderr.String())
	}
	// An unmatched mutation is treated as the dangerous option.
	if code := f.run(t, "api", "POST", "/some/new/endpoint"); code != 2 {
		t.Fatalf("unmatched mutation unforced: exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "unmatched") {
		t.Fatalf("error %v", e)
	}
	if code := f.run(t, "api", "POST", "/some/new/endpoint", "--force"); code != 0 {
		t.Fatalf("unmatched mutation forced: exit %d: %s", code, f.stderr.String())
	}
}

func TestAPIEscapeHatchReadOnly(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	f.app.client.ReadOnly = true
	if code := f.run(t, "api", "GET", "/pages"); code != 0 {
		t.Fatalf("GET blocked: %s", f.stderr.String())
	}
	if code := f.run(t, "api", "POST", "/pages", "--force"); code != 2 {
		t.Fatalf("read-only POST: exit %d", code)
	}
}

func TestAPIEscapeHatchHeadersAndQuery(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	code := f.run(t, "api", "GET", "/pages", "--query", "search=x", "--header", "If-None-Match: W/\"abc\"")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	r := f.lastRequest(t)
	if !strings.Contains(r.Query, "search=x") {
		t.Fatalf("query %q", r.Query)
	}
	if r.Header.Get("If-None-Match") != `W/"abc"` {
		t.Fatalf("header %q", r.Header.Get("If-None-Match"))
	}
	// Credential headers cannot be injected.
	f.run(t, "api", "GET", "/pages", "--header", "X-API-Key: evil")
	if got := f.lastRequest(t).Header.Get("X-API-Key"); got != "test-key" {
		t.Fatalf("credential override: %q", got)
	}
}

func TestAPIEscapeHatchRejectsBadInput(t *testing.T) {
	f := newFixture(t, nil)
	if code := f.run(t, "api", "FETCH", "/pages"); code != 2 {
		t.Fatalf("bad method: exit %d", code)
	}
	if code := f.run(t, "api", "GET", "pages"); code != 2 {
		t.Fatalf("bad path: exit %d", code)
	}
}
