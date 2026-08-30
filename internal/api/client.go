// Package api is the HTTP client for the Grav REST API. It owns the safety
// guardrails (credential routing, HTTPS, read-only mode) and the retry policy.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wir-drei-digital/grav-cms-cli/internal/manifest"
)

// Prefix is where Grav mounts its REST API under the site URL.
const Prefix = "/api/v1"

// Client performs API requests against one Grav site. The zero value is
// unusable; Site is required, and one of APIKey/Token for non-public calls.
// Timeout, RetryBudget and MaxAttempts fall back to defaults.
type Client struct {
	// Site is the site's base URL without the /api/v1 suffix,
	// e.g. https://example.com or https://example.com/subdir.
	Site string
	// APIKey is sent as X-API-Key. It wins over Token when both are set —
	// the durable credential beats the one that expires within the hour.
	APIKey string
	// Token is a JWT, sent as X-API-Token (the header Grav recommends over
	// Authorization: Bearer, which FastCGI/PHP-FPM setups strip).
	Token       string
	ReadOnly    bool
	AllowHTTP   bool
	Timeout     time.Duration // per attempt; default 30s
	RetryBudget time.Duration // total 429 wait; default 60s
	MaxAttempts int           // GET transient attempts; default 3
	Verbose     io.Writer     // nil = silent; never receives a credential
	HTTP        *http.Client
	Sleep       func(time.Duration)
}

// Request is one API call. Path is relative to /api/v1 and already has
// positionals substituted.
type Request struct {
	Method, Path string
	Query        url.Values
	Body         []byte
	ContentType  string // "" when no body
	Risk         string // manifest.Risk*
	// Public marks an endpoint Grav serves without a credential; the guard
	// then tolerates having none configured (one is still sent if present).
	Public bool
	// Headers are extra request headers, applied after the defaults — a caller
	// can replace Accept or add If-Match, but never the credential headers,
	// which the client owns.
	Headers http.Header
}

// Response is a successful (2xx) API response.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

func (c *Client) logf(format string, a ...any) {
	if c.Verbose != nil {
		fmt.Fprintf(c.Verbose, format+"\n", a...)
	}
}

// guard rejects a request locally, before anything is sent.
func (c *Client) guard(r Request) *Error {
	if c.Site == "" {
		return Usagef("no site configured: set GRAV_SITE or run `gravcms init`")
	}
	u, err := url.Parse(c.Site)
	if err != nil || u.Host == "" {
		return Usagef("invalid site URL %q (want e.g. https://example.com)", c.Site)
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost")
	if u.Scheme != "https" && !local && !c.AllowHTTP {
		return Usagef("refusing to send credentials to non-HTTPS site %s; set GRAV_ALLOW_HTTP=1 if intentional", c.Site)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return Usagef("invalid site URL scheme %q", u.Scheme)
	}
	if c.APIKey == "" && c.Token == "" && !r.Public {
		return Usagef("no credentials: set GRAV_API_KEY (or GRAV_TOKEN), store a key with `gravcms auth mint-key`, or run `gravcms init`")
	}
	if c.ReadOnly && r.Risk != manifest.RiskRead {
		return Usagef("read-only mode (GRAV_READ_ONLY) blocks %s %s", r.Method, r.Path)
	}
	return nil
}

// refuseRedirects is the client's redirect policy: never follow one, hand the
// 3xx back to the caller instead. Two guarantees depend on it.
//
// The credential: Go's cookie/auth-header redirect rules were written for
// Authorization; our custom X-API-Key header would be forwarded to any
// redirect target, including an https → http downgrade or another host
// entirely, and guard's checks apply to the site URL and never run again for
// a redirect target.
//
// The body: a 307/308 replays the request verbatim, which for a mutation means
// sending it a second time — the one thing the retry policy is built to never
// do.
func refuseRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// attempt performs one HTTP round trip. Do wraps it with the retry loop.
func (c *Client) attempt(ctx context.Context, r Request) (*Response, error) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	u := strings.TrimRight(c.Site, "/") + Prefix + r.Path
	if len(r.Query) > 0 {
		u += "?" + r.Query.Encode()
	}
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u, body)
	if err != nil {
		return nil, &Error{Kind: KindUsage, Message: err.Error()}
	}
	switch {
	case c.APIKey != "":
		req.Header.Set("X-API-Key", c.APIKey)
	case c.Token != "":
		req.Header.Set("X-API-Token", c.Token)
	}
	req.Header.Set("Accept", "application/json")
	if r.ContentType != "" {
		req.Header.Set("Content-Type", r.ContentType)
	}
	for k, vs := range r.Headers {
		// The credential headers are the client's alone: an escape-hatch caller
		// must not be able to inject or replace one.
		ck := http.CanonicalHeaderKey(k)
		if ck == "Authorization" || ck == "X-Api-Key" || ck == "X-Api-Token" {
			continue
		}
		req.Header[ck] = vs
	}

	c.logf("> %s %s%s", r.Method, Prefix, r.Path)
	httpClient := &http.Client{}
	if c.HTTP != nil {
		cp := *c.HTTP // copy, so a caller's client keeps its own settings intact
		httpClient = &cp
	}
	// The redirect policy is the client's, not the caller's: see refuseRedirects.
	httpClient.CheckRedirect = refuseRedirects
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err // classified by Do
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	c.logf("< %d (%d bytes)", resp.StatusCode, len(raw))
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: raw}, nil
}

func errorDetails(resp *Response) any {
	if len(resp.Body) == 0 {
		return nil
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "json") {
		var v any
		if json.Unmarshal(resp.Body, &v) == nil {
			return v
		}
	}
	return string(resp.Body)
}

// Do sends a request, applying the retry policy: 429 is retried for every
// operation within the retry budget; transient network and 5xx failures are
// retried for GET only. Mutations are never replayed. The returned error is
// always *Error.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	if err := c.guard(r); err != nil {
		return nil, err
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	budget := c.RetryBudget
	if budget == 0 {
		budget = 60 * time.Second
	}
	maxAttempts := c.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 3
	}

	var waited time.Duration
	transientTries := 0
	backoff := time.Second
	for {
		resp, err := c.attempt(ctx, r)
		if err != nil {
			// attempt already classified it: the request was never built, so
			// it was provably never sent and must not be retried.
			var apiErr *Error
			if errors.As(err, &apiErr) {
				return nil, apiErr
			}
			e := classifyTransport(err, r.Method)
			if e.Kind == KindTransport && r.Method == "GET" {
				transientTries++
				if transientTries < maxAttempts {
					sleep(backoff)
					backoff *= 2
					continue
				}
			}
			return nil, e
		}
		switch {
		case resp.Status >= 200 && resp.Status < 300:
			return resp, nil
		case resp.Status == 304:
			// A conditional GET whose ETag still matches: a complete, successful
			// answer with an empty body, not an error.
			return resp, nil
		case resp.Status >= 300 && resp.Status < 400:
			// Kind "validation" rather than "server" or "transport": the request
			// was sent, answered in full, and refused by our own policy. Naming
			// the Location is the whole point — it tells the caller where to look.
			return nil, &Error{
				Kind: KindValidation,
				Message: fmt.Sprintf("%s %s: HTTP %d redirect to %q — refused: gravcms never follows redirects "+
					"(they can hand the credential to another host and replay a mutation body); fix GRAV_SITE, "+
					"or the site's own redirect (http→https, missing trailing slash)",
					r.Method, r.Path, resp.Status, resp.Header.Get("Location")),
				Status:  resp.Status,
				Details: errorDetails(resp),
			}
		case resp.Status == 429:
			// Floor the wait at the current backoff so a server answering
			// "Retry-After: 0" cannot pull us into a sub-second retry storm; a
			// longer header-derived wait still wins.
			wait := max(retryAfter(resp.Header, backoff), backoff) + jitter()
			if waited+wait > budget {
				return nil, &Error{
					Kind:    KindRateLimited,
					Message: fmt.Sprintf("%s %s: rate limited, retry budget exhausted", r.Method, r.Path),
					Status:  429,
					Details: errorDetails(resp),
				}
			}
			waited += wait
			c.logf("* 429, waiting %s", wait)
			sleep(wait)
			backoff *= 2
			continue
		case resp.Status >= 500 && r.Method == "GET":
			transientTries++
			if transientTries < maxAttempts {
				sleep(backoff)
				backoff *= 2
				continue
			}
		}
		msg := fmt.Sprintf("%s %s: HTTP %d", r.Method, r.Path, resp.Status)
		if resp.Status == 409 || resp.Status == 412 {
			msg += " — the resource changed since you read it: re-fetch it (ETag via --dump-headers) and retry with the fresh state"
		}
		return nil, &Error{
			Kind:    kindForStatus(resp.Status),
			Message: msg,
			Status:  resp.Status,
			Details: errorDetails(resp),
		}
	}
}
