// Package config resolves the CLI's site and credential settings from the
// config file and the environment. Environment variables always win.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// userConfigDir is swapped in tests.
var userConfigDir = os.UserConfigDir

// Config is the on-disk configuration. Site and APIKey travel together: the
// key was minted by (or pasted for) that site and must never be sent to
// another one — see Resolve.
type Config struct {
	Site   string `json:"site,omitempty"`
	APIKey string `json:"api_key,omitempty"`
	// APIKeyID and APIKeyUser identify the stored key server-side, so
	// `gravcms auth logout --revoke` can delete it. Best effort: a pasted key
	// has neither, and logout says so.
	APIKeyID   string `json:"api_key_id,omitempty"`
	APIKeyUser string `json:"api_key_user,omitempty"`
	// APIKeyName is the label the key was minted under; auth status reports it
	// so a user can tell which of their keys this machine holds.
	APIKeyName string `json:"api_key_name,omitempty"`
	ReadOnly   bool   `json:"read_only,omitempty"`
}

// Path returns the config file location, <os.UserConfigDir()>/gravcms/config.json.
func Path() (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gravcms", "config.json"), nil
}

// Load reads the config file. A missing file yields the zero Config and no
// error; a corrupt file is a real error.
func Load() (Config, error) {
	p, err := Path()
	if err != nil {
		return Config{}, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("%s is corrupt: %w", p, err)
	}
	return c, nil
}

// Save writes the config file with 0600 perms inside a 0700 directory.
// The write is temp-file-then-rename so a concurrent reader can never see a
// partial file.
func Save(c Config) error {
	p, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// Same directory as the target: rename is only atomic within a filesystem,
	// and CreateTemp already makes the file 0600.
	tmp, err := os.CreateTemp(filepath.Dir(p), ".config-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	// fsync before the rename: rename is atomic, not durable. Without it a
	// crash shortly after Save can leave the renamed file empty — a stored API
	// key gone without anyone deleting it.
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	// Best effort directory sync; not portable to Windows.
	if d, err := os.Open(filepath.Dir(p)); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// Resolved is the effective configuration after the environment overlay.
type Resolved struct {
	// Site is the Grav site's base URL, without the /api/v1 suffix.
	Site string
	// APIKey is the effective API key. Empty when none applies — including
	// when a stored key was dropped because GRAV_SITE points at a different
	// site than the one the key belongs to (see StoredKeyDropped).
	APIKey string
	// Token is a JWT from GRAV_TOKEN, env-only, sent as X-API-Token. APIKey
	// wins when both are present.
	Token               string
	ReadOnly, AllowHTTP bool
	// KeyID/KeyUser/KeyName describe the stored key server-side; set only when
	// APIKey came from the config file.
	KeyID, KeyUser, KeyName string
	// StoredKeyDropped reports that the config file holds an API key that was
	// NOT used because GRAV_SITE selects a different site. The key stays bound
	// to its own site: sending it elsewhere would hand a working credential to
	// whatever host the environment names.
	StoredKeyDropped bool
	// FromEnv names the GRAV_* variables that were set non-empty at resolve
	// time. Names only, never values — several carry credentials.
	FromEnv map[string]bool
}

// NormalizeSite canonicalizes a site URL for storage and comparison: trimmed,
// lowercased scheme+host (the path part of a subdirectory install keeps its
// case), trailing slashes dropped.
func NormalizeSite(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	// Lowercase through the end of the host. scheme://host[/path]
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+3:]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			return strings.ToLower(s[:i+3+j]) + rest[j:]
		}
	}
	return strings.ToLower(s)
}

// Resolve loads the config file and overlays the environment: GRAV_SITE,
// GRAV_API_KEY and GRAV_TOKEN win when non-empty, GRAV_READ_ONLY=1 forces
// read-only, and GRAV_ALLOW_HTTP=1 permits a non-HTTPS site off loopback.
func Resolve(getenv func(string) string) (Resolved, error) {
	c, err := Load()
	if err != nil {
		return Resolved{}, err
	}
	r := Resolved{
		Site: NormalizeSite(c.Site), APIKey: c.APIKey, ReadOnly: c.ReadOnly,
		KeyID: c.APIKeyID, KeyUser: c.APIKeyUser, KeyName: c.APIKeyName,
	}
	env := func(name string) string {
		v := getenv(name)
		if v != "" {
			if r.FromEnv == nil {
				r.FromEnv = map[string]bool{}
			}
			r.FromEnv[name] = true
		}
		return v
	}
	if v := env("GRAV_SITE"); v != "" {
		v = NormalizeSite(v)
		// The stored key belongs to the stored site. A different GRAV_SITE
		// does not inherit it: dropping the key here is what keeps a
		// prompt-injected or fat-fingered site override from receiving a
		// credential that was never meant for it.
		if r.APIKey != "" && v != r.Site {
			r.APIKey, r.KeyID, r.KeyUser, r.KeyName = "", "", "", ""
			r.StoredKeyDropped = true
		}
		r.Site = v
	}
	if v := env("GRAV_API_KEY"); v != "" {
		// An env key is the caller's explicit pairing with whatever site is in
		// effect; it carries no stored identity.
		r.APIKey, r.KeyID, r.KeyUser, r.KeyName = v, "", "", ""
		r.StoredKeyDropped = false
	}
	if v := env("GRAV_TOKEN"); v != "" {
		r.Token = v
	}
	// Recorded as set whatever they hold: FromEnv answers "did the environment
	// speak", and GRAV_READ_ONLY=0 is still a variable someone set.
	if env("GRAV_READ_ONLY") == "1" {
		r.ReadOnly = true
	}
	if env("GRAV_ALLOW_HTTP") == "1" {
		r.AllowHTTP = true
	}
	return r, nil
}
