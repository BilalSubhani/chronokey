# 0023. Public read-only mode for the demo

- Status: Accepted
- Date: 2026-12-13

## Context

The live demo (plan section 9) must let anyone browse history without a
token, while the default stays locked down (decision 0014). Restore must
be off in the public demo.

## Decision

`serve -public` lets GET requests through without a token or session.
Every other method still needs auth, and `-public` refuses to start with
`-restore`. `GET /api/session` reports `"public": true`, and the UI shows
"Public demo, read-only" instead of "Log out". Live streams are capped
(`-max-streams`, default 200) so idle tabs can't hold every connection.
Per-IP rate limits belong in the reverse proxy (Caddy), not here.

## Alternatives considered

- **Publish the demo's API token on the landing page**: visitors would
  have to paste it, and the token also unlocks anything added later that
  isn't read-only.
- **A separate demo build of the UI**: two UIs to keep in step; the demo
  should show the real product.
- **Rate limiting inside Chronokey**: Caddy already does it well and sees
  the real client IP; doing it twice adds code for no gain.

## Consequences

- One flag turns a self-hosted install public, so the flag name, the log
  warning and the README say plainly that every recorded value is readable.
- Rebuilds share one scratch Valkey, so heavy public traffic queues
  rebuilds; the load test before launch measures this.
