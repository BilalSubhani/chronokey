# Dedicated benchmark server, 2026-12-15

Hetzner CCX33 for the day: 8 dedicated vCPU (AMD EPYC Milan, 4 physical
cores with 2 threads each), 32 GB, Ubuntu 26.04, Valkey 8.1 everywhere.
Pinned by whole physical cores, so no two parts share a core's threads:
primary 0-1, Chronokey + shadow + scratch 2-5, load generator 6-7.

## Summary

- **Overhead target (< 2% on the primary): met**, once the measurement is
  fair. With the primary on host networking, Chronokey costs it **0% to
  0.8%** throughput (SET 0%, INCR 0%, LPUSH -0.3%, HSET -0.8%), and p99
  moves by at most 0.02 ms against a plain replica. Run-to-run noise is
  about +/-2% (the plain replica even measured slightly faster than the
  primary alone).
- **The first run said otherwise** (Chronokey -3.2% to -6.6%, replica
  -0.7% to -1.5%), because the primary sat behind Docker's port proxy
  (docker-proxy). That proxy isn't pinned and copies every byte for the
  benchmark and for Chronokey; Chronokey's connection to the primary went
  through it too. Removing it raised the primary's own throughput from
  72k to 84.5k ops/s and the gap disappeared. (In that first setup, a perf
  profile of the primary was the same with and without Chronokey.)
- **HSET is a worst case here.** valkey-benchmark's HSET writes 100,000
  fields into one hash (4.5 MB), so every 100th write checkpoints the whole
  4.5 MB value, and since it is over the 1 MiB cap, Chronokey hashes it
  (SHA-256 was 17% of Chronokey's CPU). Chronokey used under half a core
  and it no longer shows on the primary, but it is worth trimming.
- **Reads are fast and hold up under load**: a write is in history 2.5 ms
  later (p50); rebuilds take 0.5-0.7 ms; 2,000 simulated visitors get p95
  under 7 ms with no errors.


### Overhead, primary on host networking: 200000 requests x 4 commands, 50 clients, 100000 random keys, median of 5 runs

Cores: primary 0-1, chronokey/replica 2-5, benchmark 6-7 (of 8).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 84531 | 85580 (1.2%) | 84531 (0%) | 0.567 / 0.615 / 0.623 |
| INCR | 84567 | 86356 (2.1%) | 84602 (0%) | 0.519 / 0.631 / 0.655 |
| LPUSH | 84710 | 86468 (2.0%) | 84424 (-.3%) | 0.415 / 0.503 / 0.503 |
| HSET | 84998 | 85874 (1.0%) | 84282 (-.8%) | 0.431 / 0.567 / 0.583 |

Catch-up after each burst (s, 1 s ACK granularity): .397677894 .407369162 .194547510 .200527035 .384883986
Store: 625676894 bytes for about 4000005 changes (156 bytes/change, before compaction)

### Overhead, primary behind Docker's port proxy (first run, not fair)

Same script and pinning:: 200000 requests x 4 commands, 50 clients, 100000 random keys, median of 5 runs

Cores: primary 0-1, chronokey/replica 2-5, benchmark 6-7 (of 8).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 72150 | 71531 (-.8%) | 69662 (-3.4%) | 0.799 / 0.879 / 1.023 |
| INCR | 72280 | 71454 (-1.1%) | 69808 (-3.4%) | 0.815 / 0.879 / 1.023 |
| LPUSH | 72333 | 71225 (-1.5%) | 69979 (-3.2%) | 0.703 / 0.855 / 0.983 |
| HSET | 72150 | 71633 (-.7%) | 67363 (-6.6%) | 0.759 / 0.871 / 1.255 |

Catch-up after each burst (s, 1 s ACK granularity): .189068546 .193080279 .972473266 .387213980 .203125516
Store: 643079736 bytes for about 4000005 changes (160 bytes/change, before compaction)

Changes counted by the script include the FLUSHALL between runs.

## Timing (bench/timing, while the demo shop writes ~800 changes/s)

### Write to visible in history

50 writes, polled every 2 ms (includes one API round trip).

| What | n | p50 | p95 | p99 | max |
|---|---:|---:|---:|---:|---:|
| SET on primary → in history | 50 | 2.5 ms | 2.8 ms | 3.8 ms | 3.8 ms |

### Value at a moment

300 requests at random recorded moments of 20 busy keys, one at a time.
Grouped by changes replayed on top of the nearest checkpoint.

| What | n | p50 | p95 | p99 | max |
|---|---:|---:|---:|---:|---:|
| 0 (checkpoint only) replayed | 1 | 0.4 ms | 0.4 ms | 0.4 ms | 0.4 ms |
| 1-9 replayed | 30 | 0.5 ms | 0.6 ms | 0.8 ms | 0.8 ms |
| 10-49 replayed | 131 | 0.5 ms | 0.7 ms | 1.1 ms | 1.7 ms |
| 50-99 replayed | 136 | 0.7 ms | 1.2 ms | 1.3 ms | 1.4 ms |
| 100+ replayed | 2 | 1.4 ms | 1.4 ms | 1.4 ms | 1.4 ms |
| all | 300 | 0.6 ms | 1.0 ms | 1.4 ms | 1.7 ms |

### Reads

100 requests each, one at a time.

| What | n | p50 | p95 | p99 | max |
|---|---:|---:|---:|---:|---:|
| keys (100) | 100 | 0.7 ms | 1.1 ms | 1.2 ms | 1.2 ms |
| history (100 changes) | 100 | 0.4 ms | 0.7 ms | 0.8 ms | 0.8 ms |
| changes (100) | 100 | 0.9 ms | 1.3 ms | 1.5 ms | 1.5 ms |
| heatmap (last hour) | 100 | 0.2 ms | 0.5 ms | 43.4 ms | 43.4 ms |


The heatmap row hits the 5-second shared cache (decision 0026) except for
the slowest request.

## Load (bench/load/visitors.js, k6 on cores 6-7)

| Visitors | Requests/s | Reads p50 / p95 / p99 | Rebuilds p50 / p95 / p99 | Errors |
|---:|---:|---|---|---:|
| 300 | 233 | 0.4 / 2.3 / 45 ms | 0.5 / 1.8 / 2.6 ms | 0% |
| 1,000 | 767 | 0.4 / 2.8 / 74 ms | 0.6 / 2.1 / 4.3 ms | 0% |
| 2,000 | 1,526 | 0.5 / 5.6 / 243 ms | 0.9 / 6.4 / 17 ms | 0% |

## Mistakes made during the day (fixed before these runs)

The first load runs used a binary built without the web UI (the page
answered 404: 1 request in 11 failed), and a restart without dev/.env
left Chronokey down. Only the runs above count.
