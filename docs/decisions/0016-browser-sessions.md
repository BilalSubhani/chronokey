# 0016. Browser login with an in-memory session cookie

Date: 2026-12-13. Status: accepted. Extends 0014.

## Context

0014 protects the API with a bearer token. The web UI runs in a browser,
and the live tail uses `EventSource`, which can't set an `Authorization`
header. The UI needs another way to prove it holds the token.

## Decision

- `POST /api/session {"token": ...}` checks the token (constant-time) and
  sets a cookie `chronokey_session` with a random 256-bit id: `HttpOnly`,
  `SameSite=Strict`, `Path=/api/`, `Secure` when the request came over
  HTTPS (directly or via `X-Forwarded-Proto` from a proxy), 7-day lifetime.
- Sessions live in memory (at most 1,000). A restart logs everyone out.
- Every `/api/` route accepts the bearer token or the cookie. With a
  cookie, requests other than GET/HEAD must carry a same-origin `Origin`
  header, and so must the login itself.
- `DELETE /api/session` logs out. The API moved under `/api/` so the UI can
  own every other path.

## Alternatives considered

- **Keep the token in `localStorage` and send it as a header.** Any XSS
  could read it and keep it forever. And `EventSource` still can't send it,
  so the tail would need the token in the URL, where it ends up in logs.
- **Put the token itself in the cookie.** Logging out wouldn't revoke
  anything, and the long-lived secret would sit in every request.
- **Signed (stateless) cookies.** Survive restarts, but can't be revoked
  without a deny list, which is state anyway. Not worth it for one process.
- **Store sessions in SQLite.** Planned for users and settings (week 5); a
  restart logging people out is fine until then.

## Consequences

- Cross-site requests can't use the session: `SameSite=Strict` stops the
  cookie, and the `Origin` check stops what gets through anyway. This will
  matter for restore (a write).
- Login isn't rate-limited. The generated token has 256 bits, so guessing
  it is hopeless; a weak `CHRONOKEY_API_TOKEN` is the user's risk, and the
  docs will say so. Failed logins are logged.
- The CLI keeps using the bearer token.
