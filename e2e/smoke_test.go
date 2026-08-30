// Package e2e drives the real binary as a subprocess. Everything else in this
// repo tests the CLI in-process; this is the only place that proves the shipped
// artifact works — argv parsing, exit codes, stdout/stderr separation and the
// embedded manifest all as the user gets them.
package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "gravcms")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "github.com/wir-drei-digital/grav-cms-cli/cmd/gravcms")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// runEnv executes the binary with a fully controlled environment.
func runEnv(t *testing.T, bin string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return stdout.String(), stderr.String(), code
}

// scrubbedEnv drops every GRAV_* variable the developer's shell may carry and
// redirects the config dir into a temp dir, so these tests never read a real
// credential store — HOME, XDG_CONFIG_HOME and AppData are the full set
// os.UserConfigDir consults on the platforms we ship.
func scrubbedEnv(t *testing.T, extra ...string) []string {
	t.Helper()
	home := t.TempDir()
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GRAV_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, "config"), "AppData="+home)
	return append(env, extra...)
}

// run executes the binary against the fake server (loopback http, so no
// GRAV_ALLOW_HTTP needed).
func run(t *testing.T, bin, site string, args ...string) (string, string, int) {
	t.Helper()
	return runEnv(t, bin, scrubbedEnv(t, "GRAV_SITE="+site, "GRAV_API_KEY=smoke-key"), args...)
}

func TestSmoke(t *testing.T) {
	bin := buildBinary(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "smoke-key" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/pages":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":[{"route":"/home"}]}`))
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/v1/pages/"):
			w.WriteHeader(204)
		case r.Method == "GET" && r.URL.Path == "/api/v1/pages/blog/post":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":{"route":"/blog/post"}}`))
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"not found"}`))
		}
	}))
	defer srv.Close()

	t.Run("version", func(t *testing.T) {
		out, _, code := run(t, bin, srv.URL, "version")
		if code != 0 || !strings.HasPrefix(out, "gravcms ") {
			t.Fatalf("code=%d out=%q", code, out)
		}
	})

	t.Run("catalog", func(t *testing.T) {
		out, _, code := run(t, bin, srv.URL, "commands", "--json")
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		var cat struct {
			SchemaVersion int              `json:"schema_version"`
			Commands      []map[string]any `json:"commands"`
		}
		if err := json.Unmarshal([]byte(out), &cat); err != nil {
			t.Fatal(err)
		}
		if cat.SchemaVersion != 1 || len(cat.Commands) < 100 {
			t.Fatalf("schema=%d commands=%d", cat.SchemaVersion, len(cat.Commands))
		}
	})

	t.Run("passthrough", func(t *testing.T) {
		out, errOut, code := run(t, bin, srv.URL, "pages", "list")
		if code != 0 || errOut != "" {
			t.Fatalf("code=%d stderr=%q", code, errOut)
		}
		if out != `{"data":[{"route":"/home"}]}`+"\n" {
			t.Fatalf("stdout %q", out)
		}
	})

	t.Run("wildcard route", func(t *testing.T) {
		out, _, code := run(t, bin, srv.URL, "pages", "get", "/blog/post")
		if code != 0 || !strings.Contains(out, "/blog/post") {
			t.Fatalf("code=%d out=%q", code, out)
		}
	})

	t.Run("error contract", func(t *testing.T) {
		out, errOut, code := run(t, bin, srv.URL, "pages", "get", "/nope")
		if code != 1 || out != "" {
			t.Fatalf("code=%d stdout=%q", code, out)
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(errOut), &e); err != nil {
			t.Fatalf("stderr not JSON: %q", errOut)
		}
		if e["kind"] != "not_found" || e["status"] != float64(404) {
			t.Fatalf("error %v", e)
		}
	})

	t.Run("force gate", func(t *testing.T) {
		_, errOut, code := run(t, bin, srv.URL, "pages", "delete", "/blog/post")
		if code != 2 || !strings.Contains(errOut, "--force") {
			t.Fatalf("code=%d stderr=%q", code, errOut)
		}
		_, _, code = run(t, bin, srv.URL, "pages", "delete", "/blog/post", "--force")
		if code != 0 {
			t.Fatalf("forced delete: code=%d", code)
		}
	})

	t.Run("read-only env", func(t *testing.T) {
		env := scrubbedEnv(t, "GRAV_SITE="+srv.URL, "GRAV_API_KEY=smoke-key", "GRAV_READ_ONLY=1")
		_, errOut, code := runEnv(t, bin, env, "cache", "clear")
		if code != 2 || !strings.Contains(errOut, "read-only") {
			t.Fatalf("code=%d stderr=%q", code, errOut)
		}
		_, _, code = runEnv(t, bin, env, "pages", "list")
		if code != 0 {
			t.Fatalf("read blocked under read-only: code=%d", code)
		}
	})

	t.Run("no credentials", func(t *testing.T) {
		_, errOut, code := runEnv(t, bin, scrubbedEnv(t, "GRAV_SITE="+srv.URL), "pages", "list")
		if code != 2 {
			t.Fatalf("code=%d", code)
		}
		var e map[string]any
		if err := json.Unmarshal([]byte(errOut), &e); err != nil || e["kind"] != "usage" {
			t.Fatalf("stderr %q", errOut)
		}
	})

	t.Run("no site", func(t *testing.T) {
		_, errOut, code := runEnv(t, bin, scrubbedEnv(t), "pages", "list")
		if code != 2 || !strings.Contains(errOut, "no site") {
			t.Fatalf("code=%d stderr=%q", code, errOut)
		}
	})

	t.Run("auth status offline", func(t *testing.T) {
		out, _, code := runEnv(t, bin, scrubbedEnv(t), "auth", "status")
		if code != 0 {
			t.Fatalf("code=%d", code)
		}
		var s map[string]any
		if err := json.Unmarshal([]byte(out), &s); err != nil || s["mode"] != "none" {
			t.Fatalf("stdout %q", out)
		}
	})

	t.Run("init refuses pipe", func(t *testing.T) {
		_, errOut, code := runEnv(t, bin, scrubbedEnv(t), "init")
		if code != 2 || !strings.Contains(errOut, "terminal") {
			t.Fatalf("code=%d stderr=%q", code, errOut)
		}
	})
}

// TestLive is a read-only check against a real site, skipped unless
// GRAV_LIVE=1 GRAV_SITE=... GRAV_API_KEY=... are set.
func TestLive(t *testing.T) {
	if os.Getenv("GRAV_LIVE") != "1" {
		t.Skip("set GRAV_LIVE=1 GRAV_SITE=... GRAV_API_KEY=... to run")
	}
	bin := buildBinary(t)
	out, errOut, code := runEnv(t, bin, os.Environ(), "ping")
	if code != 0 {
		t.Fatalf("ping: code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	out, errOut, code = runEnv(t, bin, os.Environ(), "pages", "list", "--per-page", "1")
	if code != 0 {
		t.Fatalf("pages list: code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}
