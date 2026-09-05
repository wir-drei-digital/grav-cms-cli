package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/wir-drei-digital/grav-cms-cli/internal/api"
	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// The mint-key flow: username+password → short-lived JWT → freshly minted API
// key → JWT session revoked. The password exists only for the duration of the
// command and is never written anywhere; the API key is the only credential
// that survives.

// tokenPair is what /auth/token (or /auth/2fa/verify) hands back.
type tokenPair struct {
	Access, Refresh string
}

// unwrap decodes a response body, looking through Grav's {"data": {...}}
// envelope when present.
func unwrap(body []byte) map[string]any {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return nil
	}
	if d, ok := v["data"].(map[string]any); ok {
		// Keep top-level keys visible too: some responses put siblings next to
		// data. data wins on collision.
		merged := make(map[string]any, len(v)+len(d))
		for k, val := range v {
			merged[k] = val
		}
		for k, val := range d {
			merged[k] = val
		}
		return merged
	}
	return v
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// passwordToken exchanges username+password for a JWT pair, walking the 2FA
// challenge when the account requires it. totp supplies the one-time code:
// called only when a challenge actually arrives, so a no-2FA login never asks.
func passwordToken(ctx context.Context, c *api.Client, username, password string, totp func() (string, error)) (tokenPair, error) {
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	resp, err := c.Do(ctx, api.Request{
		Method: "POST", Path: "/auth/token", Body: body,
		ContentType: "application/json", Risk: manifest.RiskWrite, Public: true,
	})
	if err != nil {
		return tokenPair{}, err
	}
	m := unwrap(resp.Body)
	if challenge := str(m, "challenge_token"); challenge != "" {
		code, err := totp()
		if err != nil {
			return tokenPair{}, err
		}
		body, _ := json.Marshal(map[string]string{"challenge_token": challenge, "code": code})
		resp, err = c.Do(ctx, api.Request{
			Method: "POST", Path: "/auth/2fa/verify", Body: body,
			ContentType: "application/json", Risk: manifest.RiskWrite, Public: true,
		})
		if err != nil {
			return tokenPair{}, err
		}
		m = unwrap(resp.Body)
	}
	pair := tokenPair{Access: str(m, "access_token"), Refresh: str(m, "refresh_token")}
	if pair.Access == "" {
		return tokenPair{}, &api.Error{Kind: api.KindAuth,
			Message: "login response carried no access_token; is this a Grav 2.0 site with the API enabled?"}
	}
	return pair, nil
}

// mintedKey is what POST /users/{u}/api-keys hands back: the plaintext key
// (shown exactly once) and its server-side identity.
type mintedKey struct {
	Key, ID string
	Raw     []byte // the full response, for --print
}

// mintKey creates an API key for username using c's credential (the JWT from
// passwordToken).
func mintKey(ctx context.Context, c *api.Client, username, name string, expiryDays int) (mintedKey, error) {
	payload := map[string]any{"name": name}
	if expiryDays > 0 {
		payload["expiry"] = expiryDays
	}
	body, _ := json.Marshal(payload)
	resp, err := c.Do(ctx, api.Request{
		Method: "POST", Path: "/users/" + escapeWildcard(username) + "/api-keys",
		Body: body, ContentType: "application/json", Risk: manifest.RiskWrite,
	})
	if err != nil {
		return mintedKey{}, err
	}
	m := unwrap(resp.Body)
	k := mintedKey{Raw: resp.Body}
	// Grav 2.0.21 puts the plaintext in `api_key` (verified live); `key` is
	// kept as a fallback for other versions.
	for _, keyField := range []string{"api_key", "key"} {
		if v := str(m, keyField); v != "" {
			k.Key = v
			break
		}
	}
	// The id's key name is the server's choice; take what is there.
	for _, idKey := range []string{"id", "key_id", "keyId"} {
		if v := str(m, idKey); v != "" {
			k.ID = v
			break
		}
		if f, ok := m[idKey].(float64); ok {
			k.ID = fmt.Sprintf("%.0f", f)
			break
		}
	}
	if k.Key == "" {
		return mintedKey{}, &api.Error{Kind: api.KindValidation,
			Message: "api-key response carried no plaintext key field; cannot store a credential that was never shown"}
	}
	return k, nil
}

// revokeToken ends the JWT session. Best effort: the key is already minted and
// the access token dies within the hour regardless, so a failure here costs
// nothing worth failing the command over.
func revokeToken(ctx context.Context, c *api.Client, refresh string) {
	if refresh == "" {
		return
	}
	body, _ := json.Marshal(map[string]string{"refresh_token": refresh})
	c.Do(ctx, api.Request{ //nolint:errcheck
		Method: "POST", Path: "/auth/revoke", Body: body,
		ContentType: "application/json", Risk: manifest.RiskWrite, Public: true,
	})
}
