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

| Command | Chronokey vs a plain replica | p99 vs a plain replica |
|---|---:|---:|
| SET | -0.3% | +0.016 ms |
| INCR | -0.2% | 0 |
| LPUSH | -0.9% | +0.008 ms |
| HSET (one 100,000-field hash) | -1.1% | +0.016 ms |

The target is under 2%. The order of the runs rotated over 6 rounds, and
an earlier run in fixed order agreed.

A first run through Docker's port proxy showed 3-7%: the proxy, not the
primary, was the bottleneck. The benchmark now runs the primary on host
networking.

## CPU, memory and lag under steady traffic

The demo shop writing at a fixed rate for 60 seconds, the primary measured
by its own counters: alone, with a plain Valkey replica, and with
Chronokey (`bench/primary-cost.sh`). CPU is the primary's own time, as a
share of one core.

| Commands/s | Primary | CPU | Memory | Replica buffer (max) |
|---:|---|---:|---:|---:|
| 1,000 | alone | 3.3% | 10.1 MB | 0 KB |
| 1,000 | + plain replica | 3.6% | 11.9 MB | 52 KB |
| 1,000 | + Chronokey | 3.4% | 12.0 MB | 52 KB |
| 5,000 | alone | 5.7% | 12.5 MB | 0 KB |
| 5,000 | + plain replica | 6.4% | 12.5 MB | 52 KB |
| 5,000 | + Chronokey | 5.8% | 12.5 MB | 52 KB |

To the primary, Chronokey costs what any replica costs: the CPU to send the
stream and a small output buffer. Both stay within run-to-run noise of a
plain replica. This run shared 2 vCPU with everything else, so read the
CPU as a comparison between setups, not as a limit.

The lag a user sees, from a write on the primary to it being in history
(measured under the same load):

| Commands/s | p50 | p95 | p99 |
|---:|---:|---:|---:|
| 1,000 | 4.5 ms | 11.1 ms | 21.2 ms |
| 5,000 | 5.2 ms | 11.8 ms | 50.3 ms |
