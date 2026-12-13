---
title: Security
description: What Chronokey can see, who can reach it, and the defaults that keep it locked down.
---

Chronokey stores every value your primary has held: sessions, carts,
tokens. Treat its data directory and API like the primary itself.

## Defaults

- The API listens on `127.0.0.1:7379` only.
- Every request needs the **API token**: `CHRONOKEY_API_TOKEN`, or a random
  256-bit token created on first start in `<data>/api-token` (mode 0600,
  directory 0700). The UI exchanges it for a session cookie (HttpOnly,
  SameSite=Strict).
- Secrets come from environment variables or files, never flags, so they
  don't show up in `ps` or shell history.
- Replication uses an ACL user that can only replicate. The shadow logs in
  to Chronokey with a fresh random password on every sync.
- Restore is off; when on, it uses its own narrow ACL user and token.
- The image runs as non-root on a distroless base, with no shell.

## Reaching it from elsewhere

Don't publish port 7379 on a public interface. Put a reverse proxy with
TLS in front: see [Behind a reverse proxy](/guides/reverse-proxy/).

## Public read-only mode

`CHRONOKEY_PUBLIC=true` (`-public`) lets **anyone** who can reach the API
read every recorded value without logging in. It exists for public demos
with fake data. Writes still need the token, it refuses to start with
restore on, and at most `CHRONOKEY_MAX_STREAMS` live streams run at once.
Put a proxy with per-IP rate limits in front.

## Health checks

`GET /api/health` needs no token and says only whether recording has
started (200) or not (503).
