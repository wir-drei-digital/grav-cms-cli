# gravcms

A command-line client for the [Grav CMS](https://getgrav.org) REST API (Grav 2.0), built for
agents and scripts: JSON in, JSON out, one static binary, no runtime dependencies. Point it at
any Grav site and manage pages, media, configuration, users, plugins, themes, backups, Flex
objects, the scheduler and webhooks without opening the admin panel. stdout carries the API
response and nothing else; every failure leaves one line of JSON on stderr.

The command tree — 114 operations — is driven by a hand-curated manifest of the
[documented API surface](https://learn.getgrav.org/20/api/endpoints), embedded in the binary.
Anything the tree is missing is reachable as `gravcms api <METHOD> <path>`.

The binary is named `gravcms` rather than `grav` because `bin/grav` is Grav's own server-side
CLI; this one runs anywhere and talks HTTP.

## Install

```sh
go install github.com/wir-drei-digital/grav-cms-cli/cmd/gravcms@latest
```

Or download a prebuilt binary from
[GitHub Releases](https://github.com/wir-drei-digital/grav-cms-cli/releases):

| OS      | Architectures | Archive   |
| ------- | ------------- | --------- |
| Linux   | amd64, arm64  | `.tar.gz` |
| macOS   | amd64, arm64  | `.tar.gz` |
| Windows | amd64         | `.zip`    |

Each release also ships `checksums.txt`. Unpack the archive and put `gravcms` on your `PATH`.

## Setup

The server needs Grav 2.0 with its REST API enabled. The CLI needs two things: the site URL and
a credential. The quickest way in is the wizard:

```sh
gravcms init
```

It asks for the site URL, collects an existing API key — or mints a fresh one from a one-time
username/password login (2FA supported), so the password is never stored — verifies the result
with one read-only call, and saves everything with `0600` permissions. It needs a terminal; the
rest of this section is the non-interactive path.

### Environment variables (the agent path)

```sh
export GRAV_SITE=https://example.com     # without /api/v1
export GRAV_API_KEY=grav_...
```

`GRAV_TOKEN` (a JWT, sent as `X-API-Token`) works as an alternative credential for callers that
already manage short-lived tokens; `GRAV_API_KEY` wins when both are set. The environment always
wins over the config file.

### Stored configuration

```sh
gravcms config set site https://example.com
echo $KEY | gravcms config set api-key     # stdin only, never argv
```

The config file lives at `<user config dir>/gravcms/config.json` (`gravcms config path` prints
the exact location). **The stored key is bound to the stored site**: pointing `GRAV_SITE` at a
different host does not take the stored key along, and `config set site` refuses to switch sites
while a key for another one is stored — a credential must never silently start flowing to a host
it was not created for. `gravcms config unset <key>` removes a value again.

### Minting a key without a terminal

```sh
echo $PASSWORD | gravcms auth mint-key --user admin --name "content-agent"
```

logs in once, creates an API key via `POST /users/{user}/api-keys`, stores it, and revokes the
login session — the password exists only for the duration of the command. Add `--totp <code>`
for accounts with 2FA, `--expiry <days>` for a key that dies on schedule, and `--print` to emit
the key response to stdout instead of storing it (for provisioning CI or another machine).

`gravcms auth status` prints what is active as one line of JSON, never a secret: `mode` is
`api_key`, `token` or `none`, plus where the site and key came from (env or config), the stored
key's label, and — when `GRAV_SITE` points away from the stored key's site — 
`stored_key_dropped: true`, which reads as "no working credential" whatever else is configured.
`gravcms auth logout` removes the stored key locally; `--revoke` deletes it server-side first
(possible for keys this CLI minted; a pasted key's server-side id is unknown here).

### Permissions

A key holds its user's `api.*` permissions (`api.access`, `api.pages.read`, `api.pages.write`,
`api.media.*`, `api.config.*`, `api.users.*`, `api.gpm.*`, `api.system.*`, `api.webhooks.*`,
`api.scheduler.*`). Mint the agent's key on a user that carries only what the agent needs —
see [SECURITY.md](SECURITY.md). A 403 means a missing permission, not a broken credential;
`gravcms me` shows what the current credential resolves to.

## Usage

```sh
# Discover: every command, machine-readable (schema_version 1)
gravcms commands --json

# Read
gravcms pages list --per-page 10
gravcms pages get /blog/my-post

# Create a page
gravcms pages create --data '{"route":"/blog/hello","title":"Hello","content":"# Hi\n"}'

# Update with optimistic concurrency
gravcms pages get /blog/hello --dump-headers h.json      # ETag lands in h.json
gravcms pages update /blog/hello --if-match 'W/"abc"' --data '{"title":"Hello again"}'

# Upload media to a page
gravcms pages media upload /blog/hello --file file=@hero.jpg

# Delete-class operations refuse to run without --force
gravcms pages delete /blog/hello --force

# Walk every page of a listing and emit one merged JSON array
gravcms pages list --all

# Grav's own configuration (the CLI's settings live under `gravcms config`)
gravcms settings get system
gravcms settings update site --data '{"title":"New Title"}'

# Escape hatch for anything the generated tree does not cover
gravcms api GET /pages
```

Query parameters are flags (`--per-page 10`), path parameters are positional arguments, request
bodies are JSON via `--data` (literal, `@file`, or `-` for stdin). Route-like arguments may
contain slashes and a leading `/` is optional: `pages get /blog/post` and `pages get blog/post`
are the same call. The two upload shapes take `--file field=@path` and `--field name=value`
instead of `--data`. `gravcms <resource> <verb> --help` prints the argument and body-field table
plus an example body; body fields for pages, users, config scopes and Flex objects follow the
matching blueprint (`gravcms blueprints ...` fetches those).

`--output <file>` writes the response body to a file instead of stdout — the tidy way to take a
binary download (`gravcms backups download <file> --output site.zip`, `gravcms flex export`,
`gravcms thumbnails get`). `--dump-headers <file>` writes the response status and headers as
JSON to a file, which is how a caller gets at the `ETag` for `--if-match`, a created resource's
`Location`, or pagination totals — stdout stays reserved for the body.

HTTP 429 responses are retried automatically with growing waits that honour `Retry-After`,
within a total budget; do not add your own retry loop on top. Ctrl-C (or SIGTERM) cancels the
request in flight *and* any retry wait it is sitting in.

## Guardrails

- **`--force` for destructive work.** Every delete-class operation (pages, media, users,
  webhooks, backups, api-keys, `gpm remove`, `pages batch` — its `operation` may be `delete`)
  and every send-class operation refuses to run without `--force`. The check happens before any
  network I/O. Send-class means an external or systemic effect: `auth forgot-password` emails a
  person, `webhooks test` calls an external URL, and the GPM operations that change the running
  site's code (`install`, `update`, `update-all`, `direct-install`, `upgrade`).
- **`GRAV_READ_ONLY=1`** blocks every operation that is not read-class; `gravcms config set
  read-only true` persists the same setting. Under it, `gravcms api` allows only GET.
- **Site binding.** The stored key is only ever sent to the site it was stored for, and only
  over HTTPS — plain `http://` is allowed on loopback and otherwise refused unless
  `GRAV_ALLOW_HTTP=1` is set deliberately. Redirects are never followed.
- **`gravcms api` is not a bypass.** A path the manifest recognises inherits that operation's
  risk class; a mutation it cannot classify is treated as the dangerous option and needs
  `--force`; DELETE always needs `--force`.

Environment variables: `GRAV_SITE`, `GRAV_API_KEY`, `GRAV_TOKEN`, `GRAV_READ_ONLY`,
`GRAV_ALLOW_HTTP`. Where the same setting also lives in the config file, the environment wins.

## Error contract & exit codes

Errors are one line of JSON on stderr — never on stdout, which stays reserved for the response:

```json
{"kind":"not_found","error":"GET /pages/nope: HTTP 404","status":404,"details":{"message":"not found"}}
```

`status` is omitted when no HTTP response was involved; `details` carries the parsed API error
body when there is one, and is `null` otherwise. Branch on `kind`:

| `kind`            | Meaning                                                                 |
| ----------------- | ----------------------------------------------------------------------- |
| `auth`            | 401 — credential missing, wrong, or expired                             |
| `forbidden`       | 403 — the key's user lacks the `api.*` permission for this operation    |
| `not_found`       | 404 or 410                                                              |
| `conflict`        | 409 or 412 — the resource changed since you read it (stale `--if-match`, username taken, setup already done): re-fetch, then decide |
| `validation`      | other 4xx — the request was rejected; also 3xx, which is refused rather than followed (the message names the `Location`) |
| `rate_limited`    | 429 and the retry budget was exhausted                                  |
| `server`          | 5xx                                                                     |
| `transport`       | network failure that is safe to retry: the request never left, or it was a read |
| `outcome_unknown` | the request may or may not have been applied — verify before retrying   |
| `incomplete`      | `--all` hit `--max-pages`; stdout holds a partial but real result       |
| `usage`           | the command itself was wrong; nothing was sent                          |

| Exit code | Meaning                                                    |
| --------- | ---------------------------------------------------------- |
| `0`       | success                                                    |
| `1`       | API or network error (any `kind` except `usage`)           |
| `2`       | usage error — bad command, missing credential, unconfirmed force gate, read-only violation |

## Coverage & skiplisted endpoints

The manifest covers the documented content and administration surface: pages (CRUD, move, copy,
reorder, translations, batch, reorganize, media), site media (+ folders, rename, thumbnails),
configuration (`settings`), users (+ avatars, API keys, 2FA), GPM (plugins, themes, repository,
install/update/remove/upgrade), system (info, logs, environments, reports), cache, backups,
blueprints, Flex objects (+ media, export), scheduler, webhooks (+ deliveries, test), dashboard
stats and popularity, taxonomy, languages, translations, `me`, `ping`, and the public auth
endpoints (`setup`, `forgot-password`, `reset-password`).

Deliberately **not generated** (reachable via `gravcms api`):

- The admin-SPA plumbing: web-component script endpoints under `/gpm/plugins/{slug}/…-script`,
  `/sidebar/items`, `/dashboard/notifications|feed`, `/users/filters|columns|row-actions`,
  `/data/resolve`, `/blueprints/plugins/{plugin}/pages/{pageId}` — they serve the Admin2 UI,
  not automation.
- The raw `POST /auth/token|refresh|revoke|2fa/verify` endpoints — `gravcms auth mint-key`
  wraps them so no password or token handling lands in your scripts.

## Development

```sh
make build     # go build -o bin/gravcms ./cmd/gravcms
make test      # go test ./...
make generate  # regenerate internal/manifest/manifest.json.gz from spec/manifest.json
make check     # go vet + manifest drift check + tests — what CI runs
```

Grav publishes no machine-readable API spec, so `spec/manifest.json` is the hand-curated source
of truth, transcribed from [learn.getgrav.org/20/api](https://learn.getgrav.org/20/api). Editing
it is how commands are added: `make generate` validates the file (duplicate command paths, a
leaf shadowing a namespace, placeholder/positional mismatches, unreviewed risk classes and
invalid examples all fail loudly) and rebuilds the embed; CI fails on drift between the two.
`tools/genmanifest/testdata/golden_commands.txt` pins every command's path, endpoint and risk
class, so a rename or a changed `--force` gate shows up as a reviewed diff
(`UPDATE_GOLDEN=1 go test ./tools/genmanifest` after reading it).

`e2e/smoke_test.go` builds the real binary and drives it against a fake Grav server;
`TestLive` is a read-only check against a real site, skipped unless you run it with
`GRAV_LIVE=1 GRAV_SITE=... GRAV_API_KEY=... go test ./e2e -run TestLive -v`.

**Compatibility.** This project follows SemVer. The public API is: command paths, flags, exit
codes, the stderr error schema, and the `gravcms commands --json` catalog schema
(`schema_version`). Changes to any of those are breaking. Additive optional fields are the
exception: a new optional key may appear in the catalog under the same `schema_version`, so
consumers must ignore keys they do not know. The Go packages under `internal/` are not part of
the public API, and neither is the wording of human-readable messages.

## License

MIT — see [LICENSE](LICENSE).
