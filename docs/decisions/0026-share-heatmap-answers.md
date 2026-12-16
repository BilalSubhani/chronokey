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
