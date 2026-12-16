# 0027. Checkpoint big keys less often

Status: accepted
Date: 2026-12-16

## Context

A checkpoint is a DUMP of the whole key. Every key gets one per 100
changes (CheckpointEvery), which bounds a rebuild to replaying at most 100
changes. For a big key that is a lot of copying: on the benchmark server,
valkey-benchmark's HSET grows one hash to 4.5 MB, and checkpointing and
hashing it took a large share of Chronokey's CPU (SHA-256 alone was 17%).

Worse, a key over the size cap (-max-value) was checkpointed again after
*every* change, "in case it got small": each change to a 4.5 MB hash meant
another 4.5 MB DUMP and hash.

## Decision

The checkpoint interval grows with the key's size. A key whose last
checkpoint was bigger than 64 KiB waits one more stretch of 100 changes per
64 KiB, up to 100 stretches (10,000 changes). A 400 KB hash gets a
checkpoint every 700 changes, a 4.5 MB one every 7,000.

Keys over the size cap follow the same rule instead of re-checkpointing on
every change. When a command replaces such a key's whole value (SET, DEL,
RESTORE and similar), it gets a checkpoint at once, because nothing before
that command is needed any more.

## Alternatives considered

- **Keep one checkpoint per 100 changes for every key.** Rebuilds stay at
  their fastest, but recording cost grows with key size times write rate,
  which is exactly the worst case we measured.
- **Interval by bytes changed since the last checkpoint** (checkpoint when
  the logged changes add up to the key's size). Keeps log and checkpoint
  storage equal, but a big hash with tiny HINCRBYs would go 100,000+
  changes between checkpoints, making rebuilds slow without a bound.
- **Checkpoint by time** (once a minute per key). Doesn't bound rebuild
  work at all for a hot key.
- **A cheaper hash than SHA-256 for over-cap values.** Saves part of the
  CPU but none of the DUMP copying; fewer checkpoints saves both.

## Consequences

- Rebuilding a big key replays more changes. Measured: a 400 KB hash
  after 6,900 changes rebuilds in about 25 ms (small keys: about 1 ms),
  with the right value.
- Chronokey keeps one extra map entry per key over 64 KiB (or over the cap).
- A key that shrinks with commands other than the "replace" ones keeps its
  long interval until its next checkpoint measures the new size.
