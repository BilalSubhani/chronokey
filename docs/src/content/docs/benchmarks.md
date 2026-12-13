---
title: Benchmarks
description: What recording costs the primary, and how fast Chronokey answers.
---

All numbers come from one Hetzner CX23 (2 vCPU, 4 GB) running everything
at once: primary, shadow, scratch, Chronokey, the write load and the
load generator. They are a floor, not a ceiling. The scripts are in
[`bench/`](https://github.com/BilalSubhani/chronokey/tree/dev/bench), so
you can run them on your own hardware.

## How fast it answers

One request at a time, while the demo shop writes about 280 changes a
second (`go run ./bench/timing`):

| What | p50 | p95 | p99 |
|---|---:|---:|---:|
| Write on primary → visible in history | 4.5 ms | 7.3 ms | 7.7 ms |
| Value at a moment (1-9 changes replayed) | 1.4 ms | 3.6 ms | 5.0 ms |
| Value at a moment (50-99 changes replayed) | 2.5 ms | 5.6 ms | 7.1 ms |
| Key history (100 changes) | 1.6 ms | 3.7 ms | 5.2 ms |
| Changes feed (100) | 3.2 ms | 6.5 ms | 7.1 ms |

## Many people at once

Simulated visitors opening keys, scrubbing timelines, and looking at the
feed and heatmap, with human pauses (`bench/load/visitors.js`, k6):

| Visitors | Requests/s | Reads p95 | Rebuilds p95 | Errors |
|---:|---:|---:|---:|---:|
| 300 | 232 | 9 ms | 11 ms | 0% |
| 1,000 | 715 | 162 ms | 456 ms | 0% |

The first run of this test found the heatmap using 73% of the CPU at 300
visitors; sharing its answer for 5 seconds took p95 from 2 s to 9 ms
([decision 0026](/decisions/0026-share-heatmap-answers/)).

## What recording costs the primary

`valkey-benchmark` against the primary with and without Chronokey
(`bench/overhead.sh`). The first run, with everything on the same two
cores, measured about 17% lower throughput with Chronokey against about
8% with a plain replica: most of the difference is CPU contention on the
shared machine. A fair measurement, with the primary on its own machine,
is planned before 1.0; the target is under 2%.
