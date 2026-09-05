package cli

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/wir-drei-digital/grav-cms-cli/internal/config"
)

func TestAuthStatusModes(t *testing.T) {
	f := newFixture(t, nil)
	f.app.res = config.Resolved{Site: "https://x.example", APIKey: "k", KeyName: "ci", KeyUser: "admin"}
	if code := f.run(t, "auth", "status"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var s map[string]any
	json.Unmarshal(f.stdout.Bytes(), &s)
	if s["mode"] != "api_key" || s["key_source"] != "config" || s["key_name"] != "ci" {
		t.Fatalf("status %v", s)
	}
	if strings.Contains(f.stdout.String(), "k\"") && strings.Contains(f.stdout.String(), `"k"`) {
		t.Fatalf("status leaked the key: %s", f.stdout.String())
	}

	f.app.res = config.Resolved{Site: "https://x.example", Token: "jwt.jwt.jwt"}
	f.run(t, "auth", "status")
	json.Unmarshal(f.stdout.Bytes(), &s)
	if s["mode"] != "token" {
		t.Fatalf("status %v", s)
	}
	if strings.Contains(f.stdout.String(), "jwt.jwt.jwt") {
		t.Fatalf("status leaked the token: %s", f.stdout.String())
	}

	f.app.res = config.Resolved{Site: "https://y.example", StoredKeyDropped: true}
	f.run(t, "auth", "status")
	json.Unmarshal(f.stdout.Bytes(), &s)
	if s["mode"] != "none" || s["stored_key_dropped"] != true {
		t.Fatalf("status %v", s)
	}
}

// fakeGravAuth is a Grav server that can log in, verify 2FA, mint keys, and
// revoke sessions, recording what it saw.
func fakeGravAuth(t *testing.T, requires2FA bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/api/v1/auth/token":
			if body["username"] != "admin" || body["password"] != "s3cret" {
				w.WriteHeader(401)
				return
			}
			if requires2FA {
				json.NewEncoder(w).Encode(map[string]any{"challenge_token": "ch-1"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "jwt-a", "refresh_token": "jwt-r", "expires_in": 3600})
		case "/api/v1/auth/2fa/verify":
			if body["challenge_token"] != "ch-1" || body["code"] != "123456" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "jwt-a", "refresh_token": "jwt-r"})
		case "/api/v1/users/admin/api-keys":
			if r.Header.Get("X-API-Token") != "jwt-a" {
				w.WriteHeader(401)
				return
			}
			// Field names as Grav 2.0.21 actually answers (verified live):
			// the plaintext lands in `api_key`, not `key`.
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"id": "key-7", "api_key": "grav_minted", "prefix": "grav_min...",
				"name": body["name"], "active": true,
			}})
		case "/api/v1/auth/revoke":
			w.WriteHeader(204)
		case "/api/v1/me":
			if r.Header.Get("X-API-Key") != "grav_minted" {
				w.WriteHeader(401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"username": "admin"}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}
}

func TestMintKeyStoresCredential(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, fakeGravAuth(t, false))
	f.app.stdin = strings.NewReader("s3cret\n")
	code := f.run(t, "auth", "mint-key", "--user", "admin", "--name", "ci")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	c, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.APIKey != "grav_minted" || c.APIKeyID != "key-7" || c.APIKeyUser != "admin" || c.APIKeyName != "ci" {
		t.Fatalf("config %+v", c)
	}
	// The revoke of the JWT session happened.
	sawRevoke := false
	for _, r := range *f.requests {
		if r.Path == "/api/v1/auth/revoke" {
			sawRevoke = true
			if !strings.Contains(r.Body, "jwt-r") {
				t.Errorf("revoke without refresh token: %q", r.Body)
			}
		}
	}
	if !sawRevoke {
		t.Error("JWT session was not revoked")
	}
	// The password never lands anywhere but the login request.
	if strings.Contains(f.stdout.String(), "s3cret") || strings.Contains(f.stderr.String(), "s3cret") {
		t.Fatal("password leaked to output")
	}
}

func TestMintKeyWith2FA(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, fakeGravAuth(t, true))
	f.app.stdin = strings.NewReader("s3cret\n")
	code := f.run(t, "auth", "mint-key", "--user", "admin", "--totp", "123456")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	c, _ := config.Load()
	if c.APIKey != "grav_minted" {
		t.Fatalf("config %+v", c)
	}
}

func TestMintKeyBadPassword(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, fakeGravAuth(t, false))
	f.app.stdin = strings.NewReader("wrong\n")
	if code := f.run(t, "auth", "mint-key", "--user", "admin"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); e["kind"] != "auth" {
		t.Fatalf("error %v", e)
	}
	c, _ := config.Load()
	if c.APIKey != "" {
		t.Fatal("failed mint stored a credential")
	}
}

func TestMintKeyPrintDoesNotStore(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, fakeGravAuth(t, false))
	f.app.stdin = strings.NewReader("s3cret\n")
	code := f.run(t, "auth", "mint-key", "--user", "admin", "--print")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if !strings.Contains(f.stdout.String(), "grav_minted") {
		t.Fatalf("stdout %q", f.stdout.String())
	}
	c, _ := config.Load()
	if c.APIKey != "" {
		t.Fatal("--print stored the key anyway")
	}
}

func TestLogoutRevoke(t *testing.T) {
	tempConfigHome(t)
	var sawDelete bool
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "DELETE" && r.URL.Path == "/api/v1/users/admin/api-keys/key-7" {
			if r.Header.Get("X-API-Key") != "stored-key" {
				w.WriteHeader(401)
				return
			}
			sawDelete = true
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(404)
	})
	config.Save(config.Config{Site: f.app.res.Site, APIKey: "stored-key", APIKeyID: "key-7", APIKeyUser: "admin"})
	if code := f.run(t, "auth", "logout", "--revoke"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr.String())
	}
	if !sawDelete {
		t.Fatal("server-side key not deleted")
	}
	c, _ := config.Load()
	if c.APIKey != "" || c.APIKeyID != "" {
		t.Fatalf("config %+v", c)
	}
}

func TestLogoutRevokeFailureKeepsLocalCopy(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	config.Save(config.Config{Site: f.app.res.Site, APIKey: "stored-key", APIKeyID: "key-7", APIKeyUser: "admin"})
	if code := f.run(t, "auth", "logout", "--revoke"); code != 1 {
		t.Fatalf("exit %d", code)
	}
	c, _ := config.Load()
	if c.APIKey != "stored-key" {
		t.Fatal("local copy dropped although revoke failed")
	}
}

func TestLogoutPastedKeyCannotRevoke(t *testing.T) {
	tempConfigHome(t)
	f := newFixture(t, nil)
	config.Save(config.Config{Site: "https://x.example", APIKey: "pasted"})
	if code := f.run(t, "auth", "logout", "--revoke"); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if e := f.stderrError(t); !strings.Contains(e["error"].(string), "pasted") {
		t.Fatalf("error %v", e)
	}
	// Plain logout still works, with a warning.
	if code := f.run(t, "auth", "logout"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(f.stderr.String(), "stays valid") {
		t.Fatalf("no warning: %q", f.stderr.String())
	}
}
