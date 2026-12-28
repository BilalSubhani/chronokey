# First overhead measurement (2026-12-13)

**Setup:** one 2 vCPU / 4 GB VM. Primary, shadow and scratch are Valkey 8.1
in Docker; Chronokey runs on the host. `valkey-benchmark` runs inside the
primary's container: `-t set,incr,lpush,hset -n 100000 -c 50 -r 100000`.
With 100k random keys nearly every write touches a key Chronokey hasn't
seen, so each batch needs a "before first change" checkpoint: the worst
case for checkpoints.

## 1. Everything sharing both cores (`bench/overhead.sh 100000 3`, before the memtable change)

| Command | Without (ops/s) | With (ops/s) | Change | p99 without / with (ms) |
|---|---|---|---|---|
| SET | 33557 | 16062 | -52% | 3.0 / 6.5 |
| INCR | 32584 | 13980 | -57% | 3.1 / 7.4 |
| LPUSH | 33322 | 16700 | -50% | 2.8 / 6.6 |
| HSET | 33772 | 13280 | -61% | 3.1 / 10.4 |

The two cores are already full without Chronokey (benchmark client about
one core, primary about one core). A plain Valkey replica on the same VM
already costs 22-30%. This mostly measures CPU contention, not what
Chronokey costs a primary on its own hardware.

## 2. Pinned: primary and client on core 0, the rest on core 1 (64 MB memtable)

| Setup | Throughput (median of 4 commands x 3 runs) | vs. no replica |
|---|---|---|
| No replica | ~20,000 ops/s | - |
| Plain Valkey replica | ~18,500 ops/s | ~-8% |
| Chronokey + shadow + scratch | ~16,600 ops/s | ~-17% |

Run-to-run spread is about 15%, so these are rough. Unpinned processes
(docker-proxy, kernel network work) still share core 0.

## Where Chronokey's CPU goes (`serve -cpuprofile`)

- Before tuning, 62% was Pebble compaction (three entries per change, 4 MB
  memtable). A 64 MB memtable cut Chronokey's total CPU by 39% (21.8 s to
  13.3 s per run) and compaction from 13.5 s to 3.4 s.
- Batching units (one checkpoint pause per batch instead of per unit) raised
  recording from about 5k to about 52k pipelined writes/s in
  `TestRebuildUnderLoad`.
- Catch-up after a 400k-write burst: about 3 s (ACKs have 1 s granularity).
- Store: 163 bytes per change before compaction (100k keys, small values).

## Bug found by this benchmark

While the shadow loads a large snapshot it sends `\n` keepalives to its
primary. Chronokey treated them as a protocol error and dropped the shadow.
Fixed, with a regression test.

## Next

- Measure on separate hardware (or a VM with 4+ cores and pinning) for
  numbers worth publishing; the plan's target is < 2% on the primary.
- Cut store work per change: a sparse time index (one entry per ms instead
  of per change), and fewer checkpoint round trips.
