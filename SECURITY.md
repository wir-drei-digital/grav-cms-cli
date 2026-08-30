# Security

## What a Grav API key is

The CLI authenticates with a Grav API key, sent as `X-API-Key` on every call. The key is
attached to a user account and holds exactly that user's `api.*` permissions — everything the
account may do through the API, the key may do unattended. It does not expire unless it was
created with an expiry, so treat it like a password: a leaked key is live until someone revokes
it (`gravcms auth logout --revoke`, `gravcms users api-keys delete <user> <keyId> --force`, the
admin panel, or `bin/plugin api keys:revoke` on the server).

Grav stores only a bcrypt hash of the key, so it cannot be re-read after creation — revoking and
minting a new one is the only rotation.

A `GRAV_TOKEN` JWT is the narrower alternative: it expires (typically after an hour) and exists
for callers that already manage short-lived tokens themselves. The CLI never stores one.

## Least privilege

Mint the key on a dedicated user whose `access` grants only what the agent needs — for a content
agent that is `api.access`, `api.pages.*`, `api.media.*` — rather than on a super-admin account.
`gravcms me` shows what the current credential resolves to; `gravcms blueprints permissions`
lists what exists. `GRAV_READ_ONLY=1` adds a client-side write lock on top for runs that are
meant to only look.

## How the CLI protects the key

- **Never on argv.** The key is accepted from `GRAV_API_KEY` or from stdin
  (`gravcms config set api-key`); the mint-key password likewise comes from the terminal or
  stdin. Command lines are visible to every process on the machine.
- **Stored 0600.** The config file lives in a `0700` directory, written 0600 via
  temp-file-then-rename. On Windows the file sits under `%AppData%`, user-scoped by default
  ACLs; prefer the environment variable on shared machines.
- **Site-bound.** The stored key is only ever sent to the site it was stored with. Pointing
  `GRAV_SITE` at another host does not take the stored key along, so a prompt-injected or
  mistyped site override cannot exfiltrate it.
- **HTTPS only.** A non-HTTPS site off loopback is refused unless `GRAV_ALLOW_HTTP=1` is set
  deliberately. Redirects are never followed — a redirect can hand the credential to another
  host and replay a mutation body.
- **Not in logs.** `--verbose` logs method, path and status; credentials are never written to
  any output, and `gravcms auth status` reports metadata only.

## The password, during mint-key

`gravcms init` and `gravcms auth mint-key` use a username+password once, to obtain a short-lived
JWT that mints the API key; the JWT session is revoked afterwards and the password is never
written anywhere. Accounts with 2FA are supported (`--totp` or an interactive prompt).

## Reporting

Report vulnerabilities privately to the repository owners via GitHub security advisories rather
than a public issue.
