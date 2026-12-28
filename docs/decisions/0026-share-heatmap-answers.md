# 0026. Share heatmap answers between viewers for 5 seconds

- Status: Accepted
- Date: 2026-12-13

## Context

The load test (300 simulated visitors on 2 vCPUs) saturated the CPU at
about 150 requests a second, with p95 latency of 2-5 s for every endpoint.
A CPU profile put 73% of the time in the heatmap: each request scans every
change in its window (an hour by default), and every visitor asks for the
same default view.

## Decision

The heatmap endpoint goes through a small cache keyed by the query string:
an answer is reused for 5 seconds, and identical requests that arrive
while one is being computed wait for it instead of computing it again.
Errors are passed on but not kept; at most 64 answers are held.

## Alternatives considered

- **Keep per-minute counts up to date while recording**: exact and cheap
  to read, but adds work and storage to the hot write path for a view
  that is only an overview; worth it only if the cache isn't enough.
- **Cache in the reverse proxy**: Caddy needs a plugin for it, and
  self-hosters without a proxy would still have the problem.
- **Cache every endpoint**: the others are cheap (single-digit ms), and
  key history must show a change as soon as it is recorded.

## Consequences

- The heatmap can be up to 5 seconds behind. It is an overview, so this
  isn't visible in practice.
- Same machine, same test, after the change: 300 visitors at p95 9 ms;
  1,000 visitors at 715 requests a second with p95 162 ms and no errors
  (bench/results/2026-12-13-load.md).

## Update, 2026-12-16

The cache missed for real visitors: the UI sends its own "now" as `to`,
so every request had a different query. The cache key now rounds `from`
and `to` down to 5 seconds (and the request uses the rounded times), and
an expired answer is served for up to 15 seconds while one request
computes its replacement in the background. Under 300 simulated visitors
sending the UI's queries on the 2-vCPU demo server, read p95 went from
13.8 s to 17 ms. The load test now sends the same queries as the UI.

## Update 2, 2026-12-16

On the demo's real history (about a million changes an hour), a fresh
heatmap of the last hour takes 2-5 s on the 2-vCPU server, and a new
5-second window started every 5 seconds, so its first viewers waited.
Two changes:

- Times round to the heatmap's column width (one minute for an hour in
  60 columns) instead of 5 seconds. The picture moves by whole columns, so
  nothing visible is lost, and the hour is computed once a minute. The
  window's length is rounded to whole columns and kept exact, so clients
  whose two clock readings are a few milliseconds apart still share it.
- While a window is computed, its viewers get the latest answer for the
  same question (same window length and filters) if it is at most 15 s
  old. Only the very first request after a restart waits.

Measured on the demo through Cloudflare: 0.11-0.19 s per request (2.5 s
for the first after a restart), Chronokey under 5% CPU.
