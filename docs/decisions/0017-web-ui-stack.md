# 0017. Web UI: React + Vite, embedded in the binary

Date: 2026-12-13. Status: accepted. Records PLAN.md §5 item 5.

## Context

Chronokey needs a UI to search keys, scrub through a key's history and see
what each change did. It's self-hosted: installing it must stay "one binary
(or one container) plus Valkey".

## Decision

- **Vite + React + TypeScript + TanStack Query** in `web/`. Query caches
  rebuilt values forever per position (history doesn't change), so
  scrubbing back is instant.
- **Embedded with `go:embed`**: `chronokey serve` serves the UI on the same
  port as the API. No Node in production. A build without the UI serves a
  page saying how to build it; `web/dist/.gitkeep` keeps `go build` working
  from a clean checkout.
- **Hash routes** (`#/keys/<key>?db=0&pos=...`): links are shareable and the
  server needs no route fallback. The playhead's position is in the URL.
- **No third-party requests**: fonts (Instrument Sans, JetBrains Mono) are
  bundled. Strict CSP (`default-src 'self'`, no inline scripts, no framing),
  `nosniff`, `no-referrer`.
- **Radix only where a primitive is hard to get right** (dialogs, menus,
  tooltips; restore's confirm dialog will be the first). The tape is a
  custom ARIA slider, because a value slider over time would step in
  milliseconds; ours steps one change per arrow key.
- **Playwright** for UI tests, run in Microsoft's Playwright image
  (`web/e2e/run.sh`) against a real `chronokey serve` and the dev servers.
  Nothing is installed on the host and CI can run the same thing.

## Alternatives considered

- **Server-rendered HTML (Go templates + htmx).** Smaller, no build step,
  but scrubbing with instant diffs and a live tail is client-heavy work.
- **Svelte or Solid.** Smaller bundles; React has the larger pool of
  contributors and reviewers, which matters for an open-source project.
- **A separate UI container or CDN-hosted UI.** One more thing to run and
  version, and a CDN means requests leaving the user's network.
- **Path routes with a server fallback.** Nicer URLs; needs every unknown
  path to serve `index.html`, which hides real 404s. Can switch later.

## Consequences

- Building the binary with the UI needs Node + pnpm once (`pnpm build` in
  `web/`); the Go build alone still works.
- JS bundle is about 84 KB gzipped, plus about 120 KB of fonts.
- Keys that aren't valid UTF-8 show with replacement characters in the UI
  (JSON strings); the API's DUMP payloads stay exact.
