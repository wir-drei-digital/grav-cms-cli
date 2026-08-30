package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// recorded is one request the fake server saw.
type recorded struct {
	Method, Path, Query, Body string
	Header                    http.Header
}

// fixture is an in-process app wired to a fake Grav server.
type fixture struct {
	app            *app
	stdout, stderr bytes.Buffer
	requests       *[]recorded
}

// newFixture builds an app against a handler. The handler may be nil for
// tests that never reach the network.
func newFixture(t *testing.T, handler http.HandlerFunc) *fixture {
	t.Helper()
	m, err := manifest.Load()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{requests: &[]recorded{}}
	site := ""
	if handler != nil {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body)) // the handler reads it again
			*f.requests = append(*f.requests, recorded{
				Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery,
				Body: string(body), Header: r.Header.Clone(),
			})
			handler(w, r)
		}))
		t.Cleanup(srv.Close)
		site = srv.URL
	}
	res := config.Resolved{Site: site, APIKey: "test-key"}
	f.app = &app{
		manifest: m,
		res:      res,
		client: &api.Client{Site: site, APIKey: "test-key",
			Sleep: func(time.Duration) {}},
		stdout: &f.stdout, stderr: &f.stderr, stdin: strings.NewReader(""),
	}
	return f
}

func (f *fixture) run(t *testing.T, args ...string) int {
	t.Helper()
	f.stdout.Reset()
	f.stderr.Reset()
	return f.app.run(args)
}

// stderrError parses the single JSON error line the run left on stderr.
func (f *fixture) stderrError(t *testing.T) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(f.stderr.Bytes(), &v); err != nil {
		t.Fatalf("stderr is not one JSON object: %q", f.stderr.String())
	}
	return v
}

func okJSON(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}
}

func (f *fixture) lastRequest(t *testing.T) recorded {
	t.Helper()
	reqs := *f.requests
	if len(reqs) == 0 {
		t.Fatal("no request reached the server")
	}
	return reqs[len(reqs)-1]
}

// tempConfigHome redirects os.UserConfigDir into a temp dir on every platform.
func tempConfigHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("AppData", home)
	return home
}

func TestPassthroughAndExitZero(t *testing.T) {
	f := newFixture(t, okJSON(`{"data":[{"route":"/blog"}]}`))
	if code := f.run(t, "pages", "list"); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, f.stderr.String())
	}
	if got := f.stdout.String(); got != `{"data":[{"route":"/blog"}]}`+"\n" {
		t.Fatalf("stdout %q", got)
	}
	if f.stderr.Len() != 0 {
		t.Fatalf("stderr not empty: %q", f.stderr.String())
	}
	r := f.lastRequest(t)
	if r.Method != "GET" || r.Path != "/api/v1/pages" {
		t.Fatalf("request %+v", r)
	}
}

func TestWildcardRoutePreservesSlashes(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	if code := f.run(t, "pages", "get", "/blog/my post"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	r := f.lastRequest(t)
	// Slashes literal, the space escaped, the leading slash collapsed.
	if r.Path != "/api/v1/pages/blog/my%20post" {
		t.Fatalf("path %q", r.Path)
	}
}

func TestQueryFlagTypes(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	code := f.run(t, "pages", "list", "--per-page", "5", "--published=false", "--search", "hello world")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	q := f.lastRequest(t).Query
	for _, want := range []string{"per_page=5", "published=false", "search=hello+world"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %q", q, want)
		}
	}
	// Unset flags stay off the wire.
	if strings.Contains(q, "visible") {
		t.Errorf("query %q carries a flag nobody set", q)
	}
}

func TestArrayQueryFlagRepeats(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	code := f.run(t, "pages", "media", "list", "/blog", "--filter", "type:==:image", "--filter", "size:>:1000")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	q := f.lastRequest(t).Query
	if !strings.Contains(q, "filter=type%3A%3D%3D%3Aimage") || !strings.Contains(q, "filter=size%3A%3E%3A1000") {
		t.Fatalf("query %q", q)
	}
}

func TestRequiredQueryEnforcedLocally(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	if code := f.run(t, "pages", "compare", "/blog"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); e["kind"] != "usage" || !strings.Contains(e["error"].(string), "--source") {
		t.Fatalf("error %v", e)
	}
	if len(*f.requests) != 0 {
		t.Fatal("request was sent despite missing required query param")
	}
}

func TestBodyRequiredAndSources(t *testing.T) {
	f := newFixture(t, okJSON(`{"created":true}`))
	// Missing --data on a required body: local usage error.
	if code := f.run(t, "pages", "create"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if len(*f.requests) != 0 {
		t.Fatal("request sent without body")
	}
	// Literal body goes through byte-for-byte.
	body := `{"route":"/x","title":"X"}`
	if code := f.run(t, "pages", "create", "--data", body); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	r := f.lastRequest(t)
	if r.Body != body || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("request %+v", r)
	}
	// Invalid JSON refused locally.
	if code := f.run(t, "pages", "create", "--data", "{nope"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	// stdin body via -.
	f.app.stdin = strings.NewReader(body)
	if code := f.run(t, "pages", "create", "--data", "-"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if f.lastRequest(t).Body != body {
		t.Fatalf("stdin body %q", f.lastRequest(t).Body)
	}
}

func TestForceGate(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	if code := f.run(t, "pages", "delete", "/blog/x"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "--force") {
		t.Fatalf("error %v", e)
	}
	if len(*f.requests) != 0 {
		t.Fatal("unconfirmed delete reached the network")
	}
	if code := f.run(t, "pages", "delete", "/blog/x", "--force"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	// send-class is gated the same way.
	if code := f.run(t, "gpm", "update-all"); code != 2 {
		t.Fatalf("gpm update-all unforced: exit %d", code)
	}
	if code := f.run(t, "webhooks", "test", "1"); code != 2 {
		t.Fatalf("webhooks test unforced: exit %d", code)
	}
	// write-class runs unconfirmed.
	if code := f.run(t, "cache", "clear"); code != 0 {
		t.Fatalf("cache clear: exit %d: %s", code, f.stderr.String())
	}
}

func TestReadOnlyMode(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	f.app.client.ReadOnly = true
	if code := f.run(t, "pages", "list"); code != 0 {
		t.Fatalf("read blocked: %s", f.stderr.String())
	}
	if code := f.run(t, "pages", "create", "--data", `{"route":"/x","title":"X"}`); code != 2 {
		t.Fatalf("write allowed: exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "read-only") {
		t.Fatalf("error %v", e)
	}
}

func TestIfMatchHeader(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	code := f.run(t, "pages", "update", "/blog/x", "--data", `{"title":"Y"}`, "--if-match", `W/"abc"`)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if got := f.lastRequest(t).Header.Get("If-Match"); got != `W/"abc"` {
		t.Fatalf("If-Match %q", got)
	}
}

func TestDumpHeaders(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Etag", `W/"abc"`)
		w.Write([]byte(`{}`))
	})
	out := filepath.Join(t.TempDir(), "headers.json")
	if code := f.run(t, "pages", "get", "/blog/x", "--dump-headers", out); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if v.Status != 200 || v.Headers["Etag"] != `W/"abc"` {
		t.Fatalf("dumped %+v", v)
	}
	// stdout still carries the body only.
	if f.stdout.String() != "{}\n" {
		t.Fatalf("stdout %q", f.stdout.String())
	}
}

func TestMultipartUpload(t *testing.T) {
	f := newFixture(t, okJSON(`{"uploaded":true}`))
	file := filepath.Join(t.TempDir(), "hero.jpg")
	os.WriteFile(file, []byte("fake-image-bytes"), 0o644)
	code := f.run(t, "pages", "media", "upload", "/blog/x", "--file", "file=@"+file)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	r := f.lastRequest(t)
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data; boundary=") {
		t.Fatalf("content type %q", r.Header.Get("Content-Type"))
	}
	if !strings.Contains(r.Body, "fake-image-bytes") || !strings.Contains(r.Body, `filename="hero.jpg"`) {
		t.Fatalf("body %q", r.Body)
	}
	// Missing --file is a local usage error.
	if code := f.run(t, "pages", "media", "upload", "/blog/x"); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

func TestBinaryOutput(t *testing.T) {
	binary := "PK\x03\x04zipbytes\x00\x01"
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write([]byte(binary))
	})
	out := filepath.Join(t.TempDir(), "backup.zip")
	if code := f.run(t, "backups", "download", "b.zip", "--output", out); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	raw, _ := os.ReadFile(out)
	if string(raw) != binary {
		t.Fatalf("file %q", raw)
	}
	// On stdout, binary payloads get no trailing newline appended.
	if code := f.run(t, "backups", "download", "b.zip"); code != 0 {
		t.Fatal("stdout path failed")
	}
	if f.stdout.String() != binary {
		t.Fatalf("stdout %q", f.stdout.String())
	}
}

func TestAllMergesPages(t *testing.T) {
	page := 0
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		page++
		switch r.URL.Query().Get("page") {
		case "1":
			w.Write([]byte(`{"data":[{"n":1},{"n":2}],"meta":{"total":3,"page":1,"per_page":2}}`))
		default:
			w.Write([]byte(`{"data":[{"n":3}],"meta":{"total":3,"page":2,"per_page":2}}`))
		}
	})
	if code := f.run(t, "pages", "list", "--all", "--per-page", "2"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if got := f.stdout.String(); got != `[{"n":1},{"n":2},{"n":3}]`+"\n" {
		t.Fatalf("stdout %q", got)
	}
	if page != 2 {
		t.Fatalf("server saw %d pages", page)
	}
}

func TestAllMaxPagesIsIncomplete(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"n":1},{"n":2}],"meta":{"total":100,"page":1,"per_page":2}}`))
	})
	code := f.run(t, "pages", "list", "--all", "--per-page", "2", "--max-pages", "2")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); e["kind"] != "incomplete" {
		t.Fatalf("error %v", e)
	}
	// The partial result is still real data on stdout.
	if got := f.stdout.String(); got != `[{"n":1},{"n":2},{"n":1},{"n":2}]`+"\n" {
		t.Fatalf("stdout %q", got)
	}
}

func TestAllOnUnpaginatedCommand(t *testing.T) {
	f := newFixture(t, okJSON(`{}`))
	// `me` has no --all flag at all; cobra rejects the flag.
	if code := f.run(t, "me", "--all"); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

func TestErrorContractOnAPIError(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		w.Write([]byte(`{"message":"page not found"}`))
	})
	code := f.run(t, "pages", "get", "/nope")
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	e := f.stderrError(t)
	if e["kind"] != "not_found" || e["status"] != float64(404) {
		t.Fatalf("error %v", e)
	}
	if f.stdout.Len() != 0 {
		t.Fatalf("stdout not clean: %q", f.stdout.String())
	}
}

func TestBareNamespaceExitsTwo(t *testing.T) {
	f := newFixture(t, nil)
	if code := f.run(t); code != 2 {
		t.Fatalf("bare root: exit %d", code)
	}
	if code := f.run(t, "pages"); code != 2 {
		t.Fatalf("bare namespace: exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "needs a subcommand") {
		t.Fatalf("error %v", e)
	}
}

func TestCommandsCatalog(t *testing.T) {
	f := newFixture(t, nil)
	if code := f.run(t, "commands", "--json"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	var cat struct {
		SchemaVersion int `json:"schema_version"`
		Commands      []struct {
			Command string `json:"command"`
			Risk    string `json:"risk"`
			Path    string `json:"path"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(f.stdout.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if cat.SchemaVersion != 1 || len(cat.Commands) < 100 {
		t.Fatalf("catalog %d commands, schema %d", len(cat.Commands), cat.SchemaVersion)
	}
}

func TestCredentialHintOnDroppedKey(t *testing.T) {
	f := newFixture(t, nil)
	f.app.res = config.Resolved{Site: "https://other.example", StoredKeyDropped: true}
	f.app.client = &api.Client{Site: "https://other.example"}
	code := f.run(t, "pages", "list")
	if code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "different site") {
		t.Fatalf("error %v", e)
	}
}
