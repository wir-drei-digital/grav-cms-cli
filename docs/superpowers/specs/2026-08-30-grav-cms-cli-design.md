# Grav CMS CLI — Design

**Date:** 2026-08-30
**Status:** Implemented (built autonomously; user review pending)

## Goal

A single-binary CLI, written in Go, that lets AI agents (and humans) manage a
[Grav CMS](https://getgrav.org) site through its REST API (`{site}/api/v1`,
Grav 2.0) from the shell — create and update pages, upload media, change
configuration, manage users, plugins and themes — so nobody has to log into the
admin panel for routine content work. Runs on Linux, macOS, and Windows with no
runtime dependencies. Binary name: `gravcms` (deliberately not `grav`, which is
Grav's own server-side CLI). Module: `github.com/wir-drei-digital/grav-cms-cli`.

Same stack and contracts as the sibling project `bexio-cli`: Go + cobra,
manifest-driven command tree, goreleaser releases, JSON in / JSON out, one line
of JSON on stderr per failure, exit codes 0/1/2.

## What is different from bexio-cli

| Concern | bexio-cli | grav-cms-cli |
| ------- | --------- | ------------ |
| API spec | OpenAPI extracted from docs.bexio.com, generated manifest | **No machine-readable spec exists.** The manifest is hand-authored (`spec/manifest.json`) from learn.getgrav.org/20/api, validated and embedded by a small generator |
| API host | One fixed host (api.bexio.com) | **Every user has their own site URL** (`GRAV_SITE` / config `site`); `/api/v1` is appended |
| Credential | PAT / OAuth (Keycloak) | **API key** (`X-API-Key`, primary) or a JWT (`X-API-Token`, env-only, 1h expiry). `gravcms auth mint-key` turns username+password (+ optional TOTP) into a durable API key **via the API itself** — the password is used once and never stored |
| Host lockout | Token only to api.bexio.com unless opted out | **Site binding**: stored credentials are only sent to the stored site; pointing `GRAV_SITE` elsewhere silently drops the stored key (env credentials still apply). HTTPS required except on loopback; `GRAV_ALLOW_HTTP=1` opts out |
| Concurrency | none | Grav supports ETags: `--if-match` on updates, global `--dump-headers <file>` to capture the ETag, error kind `conflict` for 409/412 |
| Pagination | offset + page-envelope | One style: `page`/`per_page` with a `{data, meta{total,page,per_page}}` envelope |

Everything else — error contract, risk classes, `--force` gate, read-only mode,
retry policy, redirect refusal, `commands --json` catalog, `api` escape hatch,
config file semantics, release pipeline — is carried over from bexio-cli
deliberately, so an agent that knows one CLI knows both.

## Architecture

```
grav-cms-cli/
├── cmd/gravcms/         # main: hands argv to internal/cli
├── internal/cli/        # command tree, flags, output, auth/init/config commands
├── internal/api/        # HTTP client: headers, guardrails, retries, errors
├── internal/manifest/   # manifest types + embedded manifest.json.gz
├── tools/genmanifest/   # validates spec/manifest.json, gzips it into the embed
├── spec/manifest.json   # hand-authored operation manifest (the source of truth)
├── e2e/                 # smoke test: real binary against a fake Grav server
└── docs/agents.md       # paste-into-your-agent reference
```

`spec/manifest.json` is reviewed prose-adjacent JSON: one entry per operation
with command path, method, URL template, params, body summary + example, risk
class, pagination, response kind, and flags for `public` (no credential),
`if_match` (accepts If-Match) and wildcard positionals. `make generate` runs
`tools/genmanifest`, which **fails loudly** on duplicate command paths, unknown
risk/pagination/response values, positional/placeholder mismatches, or a
skiplist entry without a reason, then writes
`internal/manifest/manifest.json.gz`. CI runs `-check` so the embed can never
drift from the spec. Plain `go build` always works — both files are committed.

## Authentication

- **API key (primary).** `GRAV_API_KEY` env, or stored via `gravcms config set
  api-key` (stdin only, 0600 file at `<UserConfigDir>/gravcms/config.json`).
  Sent as `X-API-Key`. Env wins over file.
- **JWT (secondary, env only).** `GRAV_TOKEN` sent as `X-API-Token` (the header
  Grav recommends over `Authorization: Bearer`, which FastCGI setups strip).
  Expires in 1h; no refresh machinery — bring your own token. `GRAV_API_KEY`
  wins when both are set.
- **`gravcms auth mint-key`** — the bridge from password to key: POST
  `/auth/token` (password from stdin or terminal prompt, never argv; handles the
  2FA challenge via `--totp` or prompt) → POST `/users/{user}/api-keys` with the
  short-lived JWT → store the returned key + key id + site in the config → POST
  `/auth/revoke` to end the JWT session. The password exists only for the
  duration of the command.
- **`gravcms init`** — interactive wizard (terminal required, refuses pipes):
  site URL → paste an existing key or mint one → verify with `GET /me`.
- **`gravcms auth status`** — offline, one line of JSON, never a secret: mode
  (`api_key`/`token`/`none`), site, whether each came from env or file, key name.
- **`gravcms auth logout`** — removes the stored key; `--revoke` first deletes
  it server-side (`DELETE /users/{user}/api-keys/{id}`, authenticated by the key
  itself).
- Public endpoints (`auth setup`, `forgot-password`, `reset-password`,
  `translations`) are marked `public` in the manifest and run without any
  credential configured.

## CLI contract

Identical to bexio-cli:

- `gravcms <resource> <verb> [positionals] [flags]`; query params are flags
  (snake_case → kebab-case), path params are positional, bodies are raw JSON via
  `--data '{…}' | @file | -`, uploads are `--file field=@path` + `--field k=v`.
- stdout carries the API response byte-for-byte (one trailing newline added to
  textual payloads); binary responses (backup download, thumbnails, flex
  export) honour `--output <file>`.
- Errors: `{"kind","error","status","details"}` on stderr, exit 0/1/2. Kinds:
  `auth`, `forbidden`, `not_found`, `validation`, `conflict` (**new**: 409/412 —
  re-read the resource, retry with the fresh ETag), `rate_limited`, `server`,
  `transport`, `outcome_unknown`, `incomplete`, `usage`.
- `gravcms commands --json` — full catalog with `schema_version`.
- `gravcms api <METHOD> <path>` escape hatch, path relative to `/api/v1`; a
  matched path inherits its risk class, unmatched mutations and DELETE need
  `--force`, read-only mode allows GET only.
- `--all` walks `page`-style pagination and emits one merged JSON array from the
  `data` envelopes; `--max-pages` (default 100) exits 1 `kind:"incomplete"` on
  truncation.
- Wildcard positionals (page routes, media paths): segments are URL-escaped but
  `/` is preserved, one leading `/` is tolerated — `gravcms pages get /blog/post`
  and `blog/post` are the same call.
- `--if-match <etag>` on ops the manifest marks; `--dump-headers <file>` writes
  the response headers as JSON to a file (stdout stays pure).

## Risk classes & guardrails

- `read` — GETs.
- `write` — create/update/move/copy/translate, cache clear, backup create,
  scheduler run, webhook create/update.
- `delete` — deletes of pages/media/users/webhooks/backups/api-keys, `pages
  batch` (its `operation` can be `delete`), `gpm remove`.
- `send` — external or systemic side effects: `auth forgot-password` (emails),
  `webhooks test` (calls an external URL), and the GPM operations that change
  the running site's code (`install`, `update`, `update-all`, `direct-install`,
  `upgrade`).
- `delete` + `send` refuse without `--force`, checked before any I/O.
  `GRAV_READ_ONLY=1` (or `config set read-only true`) blocks everything but
  `read`; the escape hatch then allows GET only.

## Retries & safety

Same policy as bexio-cli: 429 retried for all operations within a 60s budget,
honouring `Retry-After`/`RateLimit-Reset` with jitter and a backoff floor;
transient network errors and 5xx retried for GET only (3 attempts); a mutation
that dies mid-flight is `outcome_unknown`, never replayed. Redirects are never
followed (they can strip HTTPS off the credential and replay a mutation body).
Ctrl-C cancels in-flight requests and retry waits. Credentials are redacted
from `--verbose` output and never appear in errors.

## Coverage

~100 hand-curated operations: pages (CRUD, move, copy, reorder, translate,
sync, compare, batch, reorganize, media), site media (+ folders, rename,
thumbnails), settings (Grav's `/config/{scope}` — named `settings` to avoid
colliding with the CLI's own `config` command), users (+ avatar, api-keys,
2FA), gpm (plugins/themes/repository/install/update/remove/upgrade), system
(info, logs, environments, reports), cache, backups, blueprints, flex-objects
(directories, objects, media, export), scheduler, webhooks (+ deliveries,
test), dashboard (stats, popularity), taxonomy, languages, translations, me,
ping, and the public auth endpoints (setup, forgot/reset password).

**Skiplisted** (documented in the README, reachable via `gravcms api`): the
admin-SPA plumbing — web-component script endpoints, sidebar items, dashboard
notification feed, users filters/columns/row-actions, `data/resolve`, plugin
admin page definitions — and the raw `auth token/refresh/revoke/2fa` endpoints,
which `gravcms auth mint-key` wraps.

## Testing

- Generator tests over the real `spec/manifest.json`: every entry validates, no
  command collisions, placeholders match positionals, golden command list.
- Unit tests with `httptest`: header injection (X-API-Key vs X-API-Token), site
  binding, HTTPS guard, read-only, `--force`, retry/backoff/429, no mutation
  replay, redirect refusal, error mapping, `conflict` on 409/412, pagination
  under `--all` + `--max-pages`, multipart, binary output, `--dump-headers`,
  config permissions, mint-key flow (happy path, 2FA, key-creation 403).
- `e2e/smoke_test.go` builds the real binary against a fake Grav server;
  `e2e/live_test.go` is read-only against a real site, skipped unless
  `GRAV_LIVE=1 GRAV_SITE=… GRAV_API_KEY=…`.

## CI & release

GitHub Actions: CI matrix (ubuntu/macos/windows: vet + test), a checks job
(manifest drift, staticcheck, cross-compile). Release on `v*` tag via
goreleaser: linux amd64/arm64, darwin amd64/arm64, windows amd64,
tar.gz (+zip for Windows), `checksums.txt`. SemVer; the public API is command
paths, flags, exit codes, the error schema and the catalog schema. MIT.

## Assumptions to verify against a live Grav 2.0 site

The docs pages don't show wire-level examples for everything; these choices are
marked in code and easy to adjust. **Verified 2026-09-05 against a live Grav
2.0.21 / Admin2 2.1.2 site** (v0.1.0 release binary; full page lifecycle:
create, ETag get, If-Match update, stale-ETag 409→conflict, media upload,
thumbnail download, force-gated deletes, `--all` over 136 pages):

1. **Routes in URLs** keep literal `/` — ✅ confirmed (`GET
   /api/v1/pages/zentrum/kontakt` works; `%2F` not needed).
2. **Site media upload** takes `path` as a query parameter — ⚠️ shape accepted,
   but the test site answers 422 "Unable to create upload directory" even for
   a root upload and for `POST /media/folders`, i.e. its site-media directory
   is missing/unwritable server-side. Page media upload works; re-test site
   media on an install whose media dir exists.
3. **`gpm direct-install`** as multipart — untested (not installing packages
   on the test site).
4. **2FA challenge** via `challenge_token` — untested (test account has no
   2FA).
5. **`POST /users/{u}/api-keys`** — ❌ the plaintext arrives as `api_key`, not
   `key` (plus `id`, `prefix`, `active`, `expires`, `scopes`); self-minting
   works. Fixed: mintKey reads `api_key` first with `key` as fallback, and the
   fake server in tests pins the real shape.

## Out of scope for v1

- Stored JWT sessions with auto-refresh (API keys don't expire; `GRAV_TOKEN`
  covers the rest)
- Multiple named site profiles (use env vars per invocation)
- Human-friendly table output, response caching
- Homebrew tap, signing/SBOM (checksums + SECURITY.md now)
- OS keychain storage (contradicts single-static-binary; 0600 file + env)
