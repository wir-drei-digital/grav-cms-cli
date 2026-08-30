// Package manifest describes the Grav API surface the CLI exposes.
//
// Unlike bexio, Grav publishes no machine-readable spec, so the manifest is
// hand-authored in spec/manifest.json, validated by tools/genmanifest, gzipped,
// and embedded into the binary. At runtime the CLI parses it to build commands,
// validate arguments, and classify operations by risk.
package manifest

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// SchemaVersion is the manifest format version this build understands.
// Parse rejects manifests declaring any other version.
const SchemaVersion = 1

// Risk classes for an operation, used to decide which operations need
// confirmation before they run.
const (
	RiskRead   = "read"
	RiskWrite  = "write"
	RiskDelete = "delete"
	RiskSend   = "send"
)

// Pagination styles. Grav has exactly one: page/per_page query params with a
// {"data":[...],"meta":{"total","page","per_page"}} envelope.
const (
	PagPage = "page"
	PagNone = "none"
)

// Response payload kinds.
const (
	RespJSON   = "json"
	RespBinary = "binary"
)

// Manifest is the full set of operations the CLI exposes.
type Manifest struct {
	SchemaVersion int         `json:"schema_version"`
	Operations    []Operation `json:"operations"`
}

// Operation is a single CLI command bound to one API endpoint.
type Operation struct {
	Command    []string `json:"command"` // e.g. ["pages","list"]
	Method     string   `json:"method"`  // upper-case
	Path       string   `json:"path"`    // relative to /api/v1, e.g. /pages/{route}
	Summary    string   `json:"summary"`
	Risk       string   `json:"risk"`
	Query      []Param  `json:"query,omitempty"`
	Positional []Param  `json:"positional,omitempty"`
	Body       *Body    `json:"body,omitempty"`
	Pagination string   `json:"pagination"`
	Response   string   `json:"response"`
	// Public marks the handful of endpoints Grav serves without a credential
	// (setup, password reset, translations). The client still sends one when it
	// has one, but "no credentials configured" is not an error for these.
	Public bool `json:"public,omitempty"`
	// IfMatch marks operations that honour the If-Match header for optimistic
	// concurrency; their commands grow an --if-match flag.
	IfMatch bool `json:"if_match,omitempty"`
	// Permissions is the api.* permission names Grav's docs associate with the
	// operation. Advisory and never enforced locally: a 403 from the server is
	// the authority at runtime. Absent means the docs name none, not that the
	// endpoint is ungated.
	Permissions []string `json:"permissions,omitempty"`
}

// Param is a query or positional parameter of an operation.
type Param struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"` // "string"|"integer"|"boolean"|"array"
	Required bool     `json:"required"`
	Doc      string   `json:"doc,omitempty"`
	Enum     []string `json:"enum,omitempty"`
	// Wildcard marks a positional that may span several path segments — a page
	// route, a media path. Its value is escaped per segment with "/" kept
	// literal, and in Find its placeholder matches one or more segments.
	Wildcard bool `json:"wildcard,omitempty"`
}

// Body describes an operation's request body.
type Body struct {
	ContentType string  `json:"content_type"` // "json"|"multipart"
	Required    bool    `json:"required"`
	Fields      []Field `json:"fields,omitempty"`
	Example     string  `json:"example,omitempty"`
	// Note carries anything the field table cannot: alternative shapes, deep
	// merge semantics, upstream caps.
	Note string `json:"note,omitempty"`
}

// Field is a single request body field.
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
	Doc      string `json:"doc,omitempty"`
}

// Parse gunzips and decodes a manifest, rejecting any schema version this
// build does not understand.
func Parse(gz []byte) (*Manifest, error) {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	defer zr.Close()

	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("manifest: schema_version %d, want %d", m.SchemaVersion, SchemaVersion)
	}
	return &m, nil
}

// wildcardNames returns the positional names whose placeholder may span
// several path segments.
func (op *Operation) wildcardNames() map[string]bool {
	var m map[string]bool
	for _, p := range op.Positional {
		if p.Wildcard {
			if m == nil {
				m = map[string]bool{}
			}
			m[p.Name] = true
		}
	}
	return m
}

// Find returns the operation whose method matches and whose path template
// matches path. A plain {placeholder} matches exactly one segment; a wildcard
// placeholder (see Param.Wildcard) matches one or more. It returns nil when
// nothing matches.
//
// Grav templates overlap: /pages/blog/post/media matches both
// /pages/{route}/media (route = blog/post) and /pages/{route} (route =
// blog/post/media). The template matching the most literal segments wins, so
// the more specific route always beats the greedier wildcard; ties fall to the
// template consuming fewer placeholders. Without this the escape hatch can
// silently inherit the wrong operation's risk class.
func (m *Manifest) Find(method, path string) *Operation {
	want := strings.Split(strings.Trim(path, "/"), "/")

	var best *Operation
	bestLiterals, bestPlaceholders := -1, 0

	for i := range m.Operations {
		op := &m.Operations[i]
		if op.Method != method {
			continue
		}
		have := strings.Split(strings.Trim(op.Path, "/"), "/")
		literals, placeholders, ok := matchSegments(have, want, op.wildcardNames())
		if !ok {
			continue
		}
		if literals > bestLiterals || (literals == bestLiterals && placeholders < bestPlaceholders) {
			best, bestLiterals, bestPlaceholders = op, literals, placeholders
		}
	}
	return best
}

// matchSegments matches a path template against concrete segments, returning
// how many literal segments matched and how many placeholders were consumed.
// Wildcard placeholders may swallow one or more segments; the recursion
// prefers giving them as few as possible so trailing literals still match.
func matchSegments(tmpl, want []string, wildcards map[string]bool) (literals, placeholders int, ok bool) {
	if len(tmpl) == 0 {
		if len(want) == 0 {
			return 0, 0, true
		}
		return 0, 0, false
	}
	seg := tmpl[0]
	if !strings.HasPrefix(seg, "{") {
		if len(want) == 0 || want[0] != seg {
			return 0, 0, false
		}
		l, p, ok := matchSegments(tmpl[1:], want[1:], wildcards)
		return l + 1, p, ok
	}
	name := strings.Trim(seg, "{}")
	if len(want) == 0 {
		return 0, 0, false
	}
	if !wildcards[name] {
		l, p, ok := matchSegments(tmpl[1:], want[1:], wildcards)
		return l, p + 1, ok
	}
	// Wildcard: try consuming 1..n segments, shortest first.
	for take := 1; take <= len(want); take++ {
		if l, p, ok := matchSegments(tmpl[1:], want[take:], wildcards); ok {
			return l, p + 1, true
		}
	}
	return 0, 0, false
}
