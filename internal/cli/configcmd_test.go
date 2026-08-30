package cli

import (
	"strings"
	"testing"

	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
)

func TestConfigSetSiteAndKey(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	if code := f.run(t, "config", "set", "site", "https://Example.com/"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	f.app.stdin = strings.NewReader("grav_secret123\n")
	if code := f.run(t, "config", "set", "api-key"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Site != "https://example.com" || c.APIKey != "grav_secret123" {
		t.Fatalf("config %+v", c)
	}
}

func TestConfigSetKeyRequiresSite(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	f.app.stdin = strings.NewReader("key\n")
	if code := f.run(t, "config", "set", "api-key"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "no site stored") {
		t.Fatalf("error %v", e)
	}
}

func TestConfigSetKeyRefusesArgv(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	if code := f.run(t, "config", "set", "api-key", "leaked-on-argv"); code != 2 {
		t.Fatalf("exit %d", code)
	}
}

func TestConfigSetSiteRefusedWhileForeignKeyStored(t *testing.T) {
	tempConfigHome(t)
	config.Save(config.Config{Site: "https://old.example", APIKey: "k"})
	f := newFixture(t, nil)
	if code := f.run(t, "config", "set", "site", "https://new.example"); code != 2 {
		t.Fatalf("exit %d: %s", code, f.stdout.String())
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "unset api-key") {
		t.Fatalf("error %v", e)
	}
	c, _ := config.Load()
	if c.Site != "https://old.example" || c.APIKey != "k" {
		t.Fatalf("config changed: %+v", c)
	}
	// Same site (renormalized) is fine.
	if code := f.run(t, "config", "set", "site", "https://OLD.example/"); code != 0 {
		t.Fatalf("same-site set refused: %s", f.stderr.String())
	}
}

func TestConfigUnsetSiteRemovesKeyToo(t *testing.T) {
	tempConfigHome(t)
	config.Save(config.Config{Site: "https://old.example", APIKey: "k", APIKeyID: "1"})
	f := newFixture(t, nil)
	if code := f.run(t, "config", "unset", "site"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if !strings.Contains(f.stderr.String(), "stays valid at the server") {
		t.Fatalf("no warning: %q", f.stderr.String())
	}
	c, _ := config.Load()
	if c.Site != "" || c.APIKey != "" || c.APIKeyID != "" {
		t.Fatalf("config %+v", c)
	}
}

func TestConfigUnsetIsIdempotent(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	if code := f.run(t, "config", "unset", "api-key"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(f.stdout.String(), "was not set") {
		t.Fatalf("stdout %q", f.stdout.String())
	}
}

func TestConfigSuggestsKeyForEnvVarName(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	if code := f.run(t, "config", "set", "GRAV_API_KEY"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "gravcms config set api-key") {
		t.Fatalf("error %v", e)
	}
}

func TestConfigReadOnlyStrictParse(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	if code := f.run(t, "config", "set", "read-only", "yolo"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if code := f.run(t, "config", "set", "read-only", "true"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	c, _ := config.Load()
	if !c.ReadOnly {
		t.Fatal("read_only not persisted")
	}
}
