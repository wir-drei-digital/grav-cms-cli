package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func tempConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	orig := userConfigDir
	userConfigDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userConfigDir = orig })
	return dir
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadMissingFileIsZero(t *testing.T) {
	tempConfigDir(t)
	c, err := Load()
	if err != nil || c.Site != "" || c.APIKey != "" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestSaveLoadRoundTripAndPerms(t *testing.T) {
	tempConfigDir(t)
	in := Config{Site: "https://example.com", APIKey: "k", APIKeyID: "1", APIKeyUser: "admin", APIKeyName: "ci"}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}
	out, err := Load()
	if err != nil || out != in {
		t.Fatalf("round trip: %+v, %v", out, err)
	}
	if runtime.GOOS != "windows" {
		p, _ := Path()
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config perms %o, want 0600", perm)
		}
		dirInfo, _ := os.Stat(filepath.Dir(p))
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Fatalf("config dir perms %o, want 0700", perm)
		}
	}
}

func TestLoadCorruptFileErrors(t *testing.T) {
	dir := tempConfigDir(t)
	os.MkdirAll(filepath.Join(dir, "gravcms"), 0o700)
	os.WriteFile(filepath.Join(dir, "gravcms", "config.json"), []byte("{nope"), 0o600)
	if _, err := Load(); err == nil {
		t.Fatal("want error for corrupt config")
	}
}

func TestNormalizeSite(t *testing.T) {
	cases := map[string]string{
		"https://Example.COM/":       "https://example.com",
		"https://example.com//":      "https://example.com",
		"HTTPS://Example.com/Sub/":   "https://example.com/Sub",
		"  https://example.com  ":    "https://example.com",
		"https://example.com/Sub/A/": "https://example.com/Sub/A",
	}
	for in, want := range cases {
		if got := NormalizeSite(in); got != want {
			t.Errorf("NormalizeSite(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveEnvWins(t *testing.T) {
	tempConfigDir(t)
	Save(Config{Site: "https://stored.example", APIKey: "stored-key", ReadOnly: false})
	r, err := Resolve(env(map[string]string{
		"GRAV_SITE": "https://stored.example", "GRAV_API_KEY": "env-key", "GRAV_READ_ONLY": "1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if r.APIKey != "env-key" || !r.ReadOnly || r.Site != "https://stored.example" {
		t.Fatalf("got %+v", r)
	}
	if !r.FromEnv["GRAV_API_KEY"] || !r.FromEnv["GRAV_SITE"] {
		t.Fatalf("FromEnv incomplete: %v", r.FromEnv)
	}
}

func TestResolveDropsStoredKeyForForeignSite(t *testing.T) {
	tempConfigDir(t)
	Save(Config{Site: "https://stored.example", APIKey: "stored-key", APIKeyID: "1", APIKeyUser: "admin"})
	r, err := Resolve(env(map[string]string{"GRAV_SITE": "https://other.example"}))
	if err != nil {
		t.Fatal(err)
	}
	if r.APIKey != "" || r.KeyID != "" || r.KeyUser != "" {
		t.Fatalf("stored key leaked to foreign site: %+v", r)
	}
	if !r.StoredKeyDropped {
		t.Fatal("StoredKeyDropped not reported")
	}
	if r.Site != "https://other.example" {
		t.Fatalf("site = %q", r.Site)
	}
}

func TestResolveSameSiteDifferentCaseKeepsKey(t *testing.T) {
	tempConfigDir(t)
	Save(Config{Site: "https://stored.example", APIKey: "stored-key"})
	r, err := Resolve(env(map[string]string{"GRAV_SITE": "https://STORED.example/"}))
	if err != nil {
		t.Fatal(err)
	}
	if r.APIKey != "stored-key" || r.StoredKeyDropped {
		t.Fatalf("normalization failed: %+v", r)
	}
}

func TestResolveEnvKeyAppliesToForeignSite(t *testing.T) {
	tempConfigDir(t)
	Save(Config{Site: "https://stored.example", APIKey: "stored-key"})
	r, err := Resolve(env(map[string]string{
		"GRAV_SITE": "https://other.example", "GRAV_API_KEY": "env-key",
	}))
	if err != nil {
		t.Fatal(err)
	}
	// The caller paired the env key with the env site explicitly.
	if r.APIKey != "env-key" || r.StoredKeyDropped {
		t.Fatalf("got %+v", r)
	}
}

func TestResolveToken(t *testing.T) {
	tempConfigDir(t)
	r, err := Resolve(env(map[string]string{"GRAV_SITE": "https://x.example", "GRAV_TOKEN": "jwt"}))
	if err != nil {
		t.Fatal(err)
	}
	if r.Token != "jwt" || r.APIKey != "" {
		t.Fatalf("got %+v", r)
	}
}
