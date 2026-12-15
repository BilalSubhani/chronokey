# Dedicated benchmark server, 2026-12-15

Hetzner CCX33 for the day: 8 dedicated vCPU (AMD EPYC Milan, 4 physical
cores with 2 threads each), 32 GB, Ubuntu 26.04, Valkey 8.1 everywhere.
Pinned by whole physical cores, so no two parts share a core's threads:
primary 0-1, Chronokey + shadow + scratch 2-5, load generator 6-7.

## Summary

- **Overhead target (< 2% on the primary): met, and confirmed by a second
  run.** With the primary on host networking, Chronokey costs it 0.2% to
  1.1% throughput against a plain replica (SET -0.3%, INCR -0.2%, LPUSH
  -0.9%, HSET -1.1%) and p99 moves by at most 0.016 ms. The confirming
  run rotated the order of the three setups over 6 rounds, so no setup
  always ran first.
- **Unexplained, but the same for both:** the primary alone measured 1-2.6%
  *slower* than with any replica attached, in both runs and whatever the
  order. It affects the plain replica and Chronokey equally, so the
  comparison between them stands; against "alone", Chronokey comes out
  +0.7% to +1.6%.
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


### Overhead, primary on host networking, order rotated (bench/overhead-interleaved.sh 200000 6)

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 84818 | 86096 (+1.5%) | 85837 (+1.2%) | 0.543 / 0.591 / 0.607 |
| INCR | 84567 | 85874 (+1.5%) | 85727 (+1.4%) | 0.567 / 0.623 / 0.623 |
| LPUSH | 84567 | 86730 (+2.6%) | 85948 (+1.6%) | 0.415 / 0.495 / 0.503 |
| HSET | 84638 | 86170 (+1.8%) | 85215 (+0.7%) | 0.479 / 0.551 / 0.567 |

Per-round throughput (ops/s, all 4 commands summed), to show the spread:
alone      338577 339507 336325 342002 339136 337870
replica    348856 344685 346292 339035 345092 344955
chronokey  338805 342151 343839 345137 340956 344468

### Overhead, primary on host networking, fixed order (bench/overhead.sh): 200000 requests x 4 commands, 50 clients, 100000 random keys, median of 5 runs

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

## Large values (bench/overhead-interleaved.sh with D=<bytes>, order rotated)

Chronokey compared with a plain replica is within run-to-run noise at every size. Large values cost the primary throughput with *any* replica attached (up to 13-34% at 16 KB-2 MB), because every replica receives a copy of each value; Chronokey costs no more than a plain replica. Across all 18 Chronokey runs: no errors, no resyncs. INCR rows ignore the size and are left out.

Value size: 1024 bytes, 200000 requests per command, 3 rounds (INCR ignores the size).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 84854 | 85324 (+0.6%) | 84495 (-0.4%) | 0.607 / 0.687 / 0.695 |
| LPUSH | 85215 | 85507 (+0.3%) | 84211 (-1.2%) | 0.511 / 0.599 / 0.615 |
| HSET | 84962 | 84211 (-0.9%) | 84746 (-0.3%) | 0.591 / 0.671 / 0.695 |

Per-round throughput (ops/s, all 4 commands summed), to show the spread:
alone      339595 343154 338854
replica    341470 342106 333978
chronokey  339069 339539 335560

Value size: 16384 bytes, 80000 requests per command, 3 rounds (INCR ignores the size).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 52875 | 46083 (-12.8%) | 45403 (-14.1%) | 1.527 / 1.663 / 2.847 |
| LPUSH | 50220 | 44126 (-12.1%) | 51315 (+2.2%) | 1.367 / 1.671 / 1.319 |
| HSET | 49751 | 43057 (-13.5%) | 50569 (+1.6%) | 1.471 / 1.783 / 1.399 |

Per-round throughput (ops/s, all 4 commands summed), to show the spread:
alone      235765 239753 236111
replica    210484 238311 217743
chronokey  222544 232393 234477

Value size: 262144 bytes, 5000 requests per command, 6 rounds (INCR ignores the size).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 7825 | 5198 (-33.6%) | 5701 (-27.1%) | 9.119 / 14.711 / 13.591 |
| LPUSH | 6443 | 6631 (+2.9%) | 6897 (+7.0%) | 8.959 / 8.935 / 8.775 |
| HSET | 6150 | 6046 (-1.7%) | 6120 (-0.5%) | 9.215 / 9.215 / 9.127 |

Per-round throughput (ops/s, all 4 commands summed), to show the spread:
alone      108844 105820 101156 111516 105783 101015
replica    98471 104878 103826 100032 104522 91975
chronokey  105232 102448 103245 103113 105126 95742

Value size: 2097152 bytes, 600 requests per command, 6 rounds (INCR ignores the size).

| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |
|---|---|---|---|---|
| SET | 920 | 731 (-20.6%) | 740 (-19.6%) | 92.223 / 138.879 / 148.479 |
| LPUSH | 811 | 853 (+5.3%) | 865 (+6.6%) | 133.887 / 117.183 / 128.511 |
| HSET | 804 | 808 (+0.4%) | 806 (+0.3%) | 147.583 / 129.087 / 134.399 |

Per-round throughput (ops/s, all 4 commands summed), to show the spread:
alone      88821 88239 77514 89084 88257 88251
replica    88118 88165 88186 77395 77383 88166
chronokey  77357 77432 88114 77401 77420 88137
