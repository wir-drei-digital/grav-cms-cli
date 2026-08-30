package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

func testClient(srv *httptest.Server) *Client {
	return &Client{Site: srv.URL, APIKey: "test-key", Sleep: func(time.Duration) {}}
}

func asAPIError(t *testing.T, err error) *Error {
	t.Helper()
	apiErr, ok := err.(*Error)
	if !ok {
		t.Fatalf("error is %T, want *Error: %v", err, err)
	}
	return apiErr
}

func TestHeadersAndPrefix(t *testing.T) {
	var gotPath, gotKey, gotToken, gotAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotKey, gotToken, gotAccept = r.URL.Path, r.Header.Get("X-API-Key"), r.Header.Get("X-API-Token"), r.Header.Get("Accept")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := testClient(srv)
	if _, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/api/v1/pages" {
		t.Errorf("path = %q, want /api/v1/pages", gotPath)
	}
	if gotKey != "test-key" || gotToken != "" {
		t.Errorf("credentials: key=%q token=%q", gotKey, gotToken)
	}
	if gotAccept != "application/json" {
		t.Errorf("accept = %q", gotAccept)
	}

	// A JWT goes to X-API-Token; the API key wins when both are set.
	c2 := &Client{Site: srv.URL, Token: "jwt"}
	c2.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if gotToken != "jwt" || gotKey != "" {
		t.Errorf("token client sent key=%q token=%q", gotKey, gotToken)
	}
	c3 := &Client{Site: srv.URL, APIKey: "k", Token: "jwt"}
	c3.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if gotKey != "k" || gotToken != "" {
		t.Errorf("both set: key=%q token=%q, want key only", gotKey, gotToken)
	}
}

func TestCredentialHeadersNotOverridable(t *testing.T) {
	var gotKey, gotAuth, gotIfMatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotAuth, gotIfMatch = r.Header.Get("X-API-Key"), r.Header.Get("Authorization"), r.Header.Get("If-Match")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := testClient(srv)
	_, err := c.Do(context.Background(), Request{
		Method: "GET", Path: "/pages", Risk: manifest.RiskRead,
		Headers: http.Header{
			"X-Api-Key":     {"evil"},
			"Authorization": {"Bearer evil"},
			"If-Match":      {`W/"abc"`},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != "test-key" || gotAuth != "" {
		t.Errorf("credential override got through: key=%q auth=%q", gotKey, gotAuth)
	}
	if gotIfMatch != `W/"abc"` {
		t.Errorf("benign header dropped: if-match=%q", gotIfMatch)
	}
}

func TestGuardNoSite(t *testing.T) {
	c := &Client{}
	_, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if e := asAPIError(t, err); e.Kind != KindUsage || !strings.Contains(e.Message, "no site") {
		t.Fatalf("got %+v", e)
	}
}

func TestGuardNoCredentials(t *testing.T) {
	c := &Client{Site: "https://example.com"}
	_, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if e := asAPIError(t, err); e.Kind != KindUsage || !strings.Contains(e.Message, "no credentials") {
		t.Fatalf("got %+v", e)
	}
}

func TestGuardPublicNeedsNoCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "" || r.Header.Get("X-API-Token") != "" {
			t.Error("public request carried a credential that does not exist")
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{Site: srv.URL}
	if _, err := c.Do(context.Background(), Request{Method: "GET", Path: "/auth/setup", Risk: manifest.RiskRead, Public: true}); err != nil {
		t.Fatal(err)
	}
}

func TestGuardRefusesPlainHTTPOffLoopback(t *testing.T) {
	c := &Client{Site: "http://example.com", APIKey: "k"}
	_, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if e := asAPIError(t, err); e.Kind != KindUsage || !strings.Contains(e.Message, "GRAV_ALLOW_HTTP") {
		t.Fatalf("got %+v", e)
	}
	// Loopback is fine (that is what httptest serves), and AllowHTTP opts in.
	c2 := &Client{Site: "http://example.com", APIKey: "k", AllowHTTP: true,
		HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: http.NoBody, Header: http.Header{}}, nil
		})}}
	if _, err := c2.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead}); err != nil {
		t.Fatalf("AllowHTTP did not lift the guard: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGuardReadOnly(t *testing.T) {
	c := &Client{Site: "https://example.com", APIKey: "k", ReadOnly: true}
	_, err := c.Do(context.Background(), Request{Method: "POST", Path: "/pages", Risk: manifest.RiskWrite})
	if e := asAPIError(t, err); e.Kind != KindUsage || !strings.Contains(e.Message, "read-only") {
		t.Fatalf("got %+v", e)
	}
}

func TestErrorKinds(t *testing.T) {
	cases := []struct {
		status int
		kind   string
	}{
		{401, KindAuth}, {403, KindForbidden}, {404, KindNotFound}, {410, KindNotFound},
		{409, KindConflict}, {412, KindConflict}, {422, KindValidation}, {400, KindValidation},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			w.Write([]byte(`{"message":"nope"}`))
		}))
		c := testClient(srv)
		_, err := c.Do(context.Background(), Request{Method: "POST", Path: "/x", Risk: manifest.RiskWrite})
		e := asAPIError(t, err)
		if e.Kind != tc.kind || e.Status != tc.status {
			t.Errorf("status %d: kind=%q status=%d, want %q", tc.status, e.Kind, e.Status, tc.kind)
		}
		if d, ok := e.Details.(map[string]any); !ok || d["message"] != "nope" {
			t.Errorf("status %d: details=%v", tc.status, e.Details)
		}
		srv.Close()
	}
}

func TestConflictMessageAdvisesRefetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(412)
	}))
	defer srv.Close()
	c := testClient(srv)
	_, err := c.Do(context.Background(), Request{Method: "PATCH", Path: "/pages/x", Risk: manifest.RiskWrite})
	if e := asAPIError(t, err); !strings.Contains(e.Message, "re-fetch") {
		t.Fatalf("got %q", e.Message)
	}
}

func TestRedirectRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://evil.example/", http.StatusMovedPermanently)
	}))
	defer srv.Close()
	c := testClient(srv)
	_, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	e := asAPIError(t, err)
	if e.Kind != KindValidation || !strings.Contains(e.Message, "evil.example") {
		t.Fatalf("got %+v", e)
	}
}

func Test429RetriedWithinBudget(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	c := testClient(srv)
	resp, err := c.Do(context.Background(), Request{Method: "POST", Path: "/pages", Risk: manifest.RiskWrite})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != 200 || calls.Load() != 3 {
		t.Fatalf("status=%d calls=%d", resp.Status, calls.Load())
	}
}

func Test429BudgetExhausted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	c := testClient(srv)
	c.RetryBudget = time.Second
	_, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if e := asAPIError(t, err); e.Kind != KindRateLimited {
		t.Fatalf("got %+v", e)
	}
}

func Test5xxRetriedForGETOnly(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(500)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := testClient(srv)
	if _, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("GET calls = %d, want 3", calls.Load())
	}

	calls.Store(0)
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(500)
	}))
	defer srv2.Close()
	c2 := testClient(srv2)
	_, err := c2.Do(context.Background(), Request{Method: "POST", Path: "/pages", Risk: manifest.RiskWrite})
	if e := asAPIError(t, err); e.Kind != KindServer {
		t.Fatalf("got %+v", e)
	}
	if calls.Load() != 1 {
		t.Fatalf("mutation was replayed: %d calls", calls.Load())
	}
}

func TestMutationMidFlightIsOutcomeUnknown(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Kill the connection after headers were half-processed.
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}))
	defer srv.Close()
	c := testClient(srv)
	_, err := c.Do(context.Background(), Request{Method: "POST", Path: "/pages", Risk: manifest.RiskWrite})
	if e := asAPIError(t, err); e.Kind != KindOutcomeUnknown {
		t.Fatalf("got %+v", e)
	}
	if calls.Load() != 1 {
		t.Fatalf("mutation was replayed: %d calls", calls.Load())
	}
}

func Test304PassesThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(304)
	}))
	defer srv.Close()
	c := testClient(srv)
	resp, err := c.Do(context.Background(), Request{Method: "GET", Path: "/pages/x", Risk: manifest.RiskRead})
	if err != nil || resp.Status != 304 {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
}

func TestVerboseNeverLogsCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	var log strings.Builder
	c := testClient(srv)
	c.APIKey = "super-secret-key"
	c.Verbose = &log
	c.Do(context.Background(), Request{Method: "GET", Path: "/pages", Risk: manifest.RiskRead})
	if strings.Contains(log.String(), "super-secret-key") {
		t.Fatalf("credential in verbose log: %s", log.String())
	}
}

func TestErrorJSONShape(t *testing.T) {
	e := &Error{Kind: KindNotFound, Message: "GET /pages/x: HTTP 404", Status: 404, Details: map[string]any{"message": "not found"}}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"not_found","error":"GET /pages/x: HTTP 404","status":404,"details":{"message":"not found"}}`
	if string(raw) != want {
		t.Fatalf("got %s\nwant %s", raw, want)
	}
	// status omitted, details null when absent
	e2 := &Error{Kind: KindUsage, Message: "bad"}
	raw2, _ := json.Marshal(e2)
	if string(raw2) != `{"kind":"usage","error":"bad","details":null}` {
		t.Fatalf("got %s", raw2)
	}
}
