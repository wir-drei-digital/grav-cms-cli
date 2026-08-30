package cli

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
)

// fakePrompter feeds scripted answers to the wizard.
type fakePrompter struct {
	lines, secrets []string
	confirms       []bool
}

func (p *fakePrompter) next(q *[]string) (string, error) {
	if len(*q) == 0 {
		return "", fmt.Errorf("prompter exhausted")
	}
	v := (*q)[0]
	*q = (*q)[1:]
	return v, nil
}

func (p *fakePrompter) Line(string) (string, error)   { return p.next(&p.lines) }
func (p *fakePrompter) Secret(string) (string, error) { return p.next(&p.secrets) }
func (p *fakePrompter) Confirm(string, bool) (bool, error) {
	if len(p.confirms) == 0 {
		return false, fmt.Errorf("prompter exhausted")
	}
	v := p.confirms[0]
	p.confirms = p.confirms[1:]
	return v, nil
}

func TestInitRefusesWithoutTerminal(t *testing.T) {
	f := newFixture(t, nil)
	f.app.isTerminal = func() bool { return false }
	if code := f.run(t, "init"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "needs a terminal") {
		t.Fatalf("error %v", e)
	}
}

func TestInitPastedKeyFlow(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me" && r.Header.Get("X-API-Key") == "grav_pasted" {
			w.Write([]byte(`{"data":{"username":"admin"}}`))
			return
		}
		w.WriteHeader(401)
	})
	f.app.isTerminal = func() bool { return true }
	f.app.prompt = &fakePrompter{
		lines:    []string{f.app.res.Site},
		secrets:  []string{"grav_pasted"},
		confirms: []bool{true}, // "already have a key?"
	}
	if code := f.run(t, "init"); code != 0 {
		t.Fatalf("exit %d: stderr=%s stdout=%s", code, f.stderr.String(), f.stdout.String())
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.APIKey != "grav_pasted" || config.NormalizeSite(c.Site) != config.NormalizeSite(f.app.res.Site) {
		t.Fatalf("config %+v", c)
	}
}

func TestInitMintFlow(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, fakeGravAuth(t, false))
	f.app.isTerminal = func() bool { return true }
	f.app.prompt = &fakePrompter{
		lines:    []string{f.app.res.Site, "admin"},
		secrets:  []string{"s3cret"},
		confirms: []bool{false}, // no key yet → mint
	}
	if code := f.run(t, "init"); code != 0 {
		t.Fatalf("exit %d: stderr=%s stdout=%s", code, f.stderr.String(), f.stdout.String())
	}
	c, _ := config.Load()
	if c.APIKey != "grav_minted" || c.APIKeyUser != "admin" || c.APIKeyID != "key-7" {
		t.Fatalf("config %+v", c)
	}
}

func TestInitBrokenKeyIsNotStored(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	f.app.isTerminal = func() bool { return true }
	f.app.prompt = &fakePrompter{
		lines:    []string{f.app.res.Site},
		secrets:  []string{"broken-key"},
		confirms: []bool{true},
	}
	if code := f.run(t, "init"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	c, _ := config.Load()
	if c.APIKey != "" {
		t.Fatal("unverified key was stored")
	}
}

func TestInitExistingKeyNeedsConfirmation(t *testing.T) {
	tempConfigHome(t)
	config.Save(config.Config{Site: "https://old.example", APIKey: "old", APIKeyName: "old-key"})
	f := newFixture(t, nil)
	f.app.isTerminal = func() bool { return true }
	f.app.prompt = &fakePrompter{
		lines:    []string{"https://new.example"},
		confirms: []bool{false}, // decline the replace
	}
	if code := f.run(t, "init"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	c, _ := config.Load()
	if c.APIKey != "old" {
		t.Fatalf("config %+v", c)
	}
}
