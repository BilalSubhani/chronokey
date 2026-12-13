# 0014. API security defaults: localhost and a token

- Status: Accepted
- Date: 2026-12-13

## Context

The history API returns the values of production keys: sessions, carts,
tokens. Plan decision 9 asks for safe defaults: localhost only, an admin
credential, restore off by default (restore comes in week 5).

## Decision

- `chronokey serve` listens on `127.0.0.1:7379` by default.
- Every request needs `Authorization: Bearer <token>`, compared in constant
  time. The token is `CHRONOKEY_API_TOKEN` if set; otherwise a random
  256-bit token is created on first start in `<data>/api-token` with mode
  0600 (the data directory is created 0700). The CLI reads the same file,
  so local use needs no setup.
- Secrets are only read from the environment or that file, never from
  flags, so they don't appear in `ps` output or shell history.
- Errors from inside the server are logged, and clients get a generic
  message, so internals don't leak through the API.

## Alternatives considered

- **No auth on localhost**: any local process or user could read every
  value Chronokey has ever seen.
- **Username and password with sessions**: needed for the web UI
  (weeks 3-4, stored in SQLite per plan decision 2); a bearer token is
  enough for the CLI and scripts now, and stays useful for them later.
- **Token as a CLI flag**: visible in the process list.
- **Listen on all interfaces with TLS built in**: the plan puts Caddy in
  front for remote access; built-in TLS can come later if users need it.

## Consequences

- Safe by default: nothing is reachable from the network, and local access
  needs the token file's owner.
- Anyone who can read the data directory can read the history anyway (it is
  the history); the 0700/0600 modes keep it to the owner.
