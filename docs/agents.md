# gravcms CLI — agent reference

Paste this block into your agent's instructions. It is the whole contract.

```markdown
# gravcms CLI — agent reference

Auth: env vars GRAV_SITE (the site URL, no /api/v1 suffix) and GRAV_API_KEY — or a key a human
stored with `gravcms init` / `gravcms auth mint-key`. GRAV_TOKEN (a JWT) also works but expires
within the hour; GRAV_API_KEY wins when both are set. With nothing configured, every API command
exits 2 with kind "usage".
- `gravcms auth status` — the cheap credential-health check: one line of JSON, no network, no
  secret in it. {"mode","site","site_source","key_source","key_name","key_user",
  "stored_key_dropped","read_only","hint"}; mode is "api_key", "token" or "none".
  `stored_key_dropped: true` means the stored key belongs to a different site than GRAV_SITE
  names and was deliberately not used — treat it as "no working credential" whatever `mode`
  says, and surface the `hint` to the human.
- `gravcms init` is interactive and needs a terminal; never run it. Without a terminal it exits
  2 with kind "usage". Configure credentials with the env vars instead.
- `gravcms auth mint-key --user <u>` reads a password from stdin and turns it into a stored API
  key. Only run it when the human hands you a password for exactly that purpose; never invent,
  reuse or log one.
- A 403 (kind "forbidden") means the key's user lacks the api.* permission for that operation —
  not a broken credential. Do not retry and do not re-authenticate; report it. `gravcms me`
  shows the permissions the current credential resolves to.

Discovery:
- `gravcms commands --json` — full machine-readable catalog (schema_version 1): command, method,
  path, risk, pagination, query params, positional params, body fields, `public`, `if_match`,
  and advisory `permissions`. Never guess a command path; read it from the catalog.
- `gravcms <resource> <verb> --help` — argument and body-field table plus an example body.
- Body fields for pages, users, config scopes and Flex objects follow the matching blueprint:
  `gravcms blueprints pages get <template>`, `blueprints users`, `blueprints config <scope>`,
  `blueprints flex <type>`. Fetch the blueprint before composing a non-trivial body.
- `permissions` on a catalog entry is advisory (transcribed from Grav's docs): use it to explain
  a 403, never to decide in advance that a call will fail.

Calls:
- Query params are flags (`--per-page 10`), path params are positional args. Route-like args may
  contain slashes; `/blog/post` and `blog/post` are the same.
- Bodies are JSON: `--data '{...}'`, `--data @file.json`, or `--data -` (stdin).
  File uploads: `--file field=@path` (+ `--field name=value`); those commands take no --data.
- stdout is the raw API response (JSON, usually a {"data": ...} envelope). Errors are one line
  of JSON on stderr: {"kind","error","status","details"}. `status` is absent when no API
  response was involved (local guardrail refusal) — read `kind` first.
- Exit codes: 0 ok; 1 API/network error; 2 usage error. Branch on `kind`: auth, forbidden,
  not_found, conflict, validation, rate_limited, server, transport, outcome_unknown,
  incomplete, usage.
- `kind:"conflict"` (409/412) means the resource changed since you read it (or the state
  precondition failed): re-fetch, then redo the change against the fresh state.
- `kind:"outcome_unknown"` means the write may or may not have landed — verify state before
  retrying. `kind:"transport"` is safe to retry.
- `--output <file>` writes the response body to a file (use for binary downloads:
  `backups download`, `flex export`, `thumbnails get`).
- `--dump-headers <file>` writes response status+headers as JSON to a file — the way to get the
  ETag for concurrency: `pages get /r --dump-headers h.json`, then
  `pages update /r --if-match '<etag>' --data '{...}'`.

Safety:
- delete- and send-class commands refuse to run without `--force` (send = an external or
  systemic effect: forgot-password emails a person, webhooks test calls out, gpm
  install/update/upgrade change the running site's code). The refusal happens before any
  request is sent.
- GRAV_READ_ONLY=1 blocks everything except reads; under it, `gravcms api` accepts GET only.
- Lists: `--all` merges every page's data items into one JSON array; exit 1 with kind
  "incomplete" means stdout holds a partial result (raise `--max-pages` or narrow the query).
- Unknown/new endpoints: `gravcms api GET /...` (path relative to /api/v1; same guardrails;
  unclassified mutations need --force).

Rate limits (429) are retried automatically; do not implement your own retry for 429.
```

## Notes for the human wiring this up

- The catalog is the source of truth for what exists. Regenerate the agent's tool list from
  `gravcms commands --json` after upgrading the CLI rather than hard-coding command paths;
  `schema_version` tells you when the catalog shape itself changed.
- Grant the agent a read-only posture by default: `GRAV_READ_ONLY=1` in its environment, lifted
  only for the runs that are meant to write.
- `--force` is deliberately not settable through an environment variable. If your agent should
  be able to delete or install, it has to pass the flag per call, which keeps the decision
  visible in the transcript.
- Never put the key in a command line — the CLI only accepts it from `GRAV_API_KEY` or from
  stdin (`gravcms config set api-key`). Passwords likewise: stdin or an interactive prompt.
- Mint the agent's key on a dedicated Grav user carrying only the `api.*` permissions the agent
  needs (see SECURITY.md). The key does not expire on its own; `gravcms auth logout --revoke`
  is the kill switch.
- The stored key is bound to its site: pointing `GRAV_SITE` elsewhere drops it rather than
  sending it along. Give an agent that works across several sites per-invocation env pairs
  (`GRAV_SITE` + `GRAV_API_KEY`) instead of a shared config file.
