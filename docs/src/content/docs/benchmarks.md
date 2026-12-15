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
visitors; sharing its answer for 5 seconds took p95 from 2 s to 9 ms.

## What recording costs the primary

`valkey-benchmark` against the primary alone, with a plain Valkey replica,
and with Chronokey (`bench/overhead.sh`), on a dedicated 8-vCPU server with
the primary, Chronokey and the benchmark each on their own physical cores:

| Command | + plain replica | + Chronokey |
|---|---:|---:|
| SET | +1.2% | 0% |
| INCR | +2.1% | 0% |
| LPUSH | +2.0% | -0.3% |
| HSET (one 100,000-field hash) | +1.0% | -0.8% |

The target is under 2%. Differences of about 2% either way are run-to-run
noise (here the plain replica even measured faster than the primary
alone). p99 latency rose by at most 0.02 ms against the plain replica.

A first run through Docker's port proxy showed 3-7%: the proxy, not the
primary, was the bottleneck. The benchmark now runs the primary on host
networking.
