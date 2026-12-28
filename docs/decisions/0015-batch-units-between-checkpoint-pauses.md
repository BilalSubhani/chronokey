# 0015. Batch units between checkpoint pauses

Date: 2026-12-13. Status: accepted. Refines 0012.

## Context

0012 takes checkpoints by pausing forwarding to the shadow, waiting until
its offset matches, then running DUMP. As first built, Chronokey handled
units (a command or a whole MULTI/EXEC) one at a time, and each unit that
touched a key with no checkpoint paused the shadow twice (a ROLE poll plus a
DUMP round trip). Under a pipelined load that capped recording at about
5,000 writes/s, and a burst of new keys stalled it for seconds.

## Decision

Units that are already waiting in the read buffer (up to 1,000) are queued
and processed as one segment:

- one pause before the segment checkpoints every key changed in it that has
  no checkpoint yet. Such a key cannot have changed earlier in the segment,
  so its value at the segment start equals its value just before its first
  change: still exact;
- a unit with a change that can't be replayed still gets its checkpoint
  right after it, as before;
- periodic checkpoints (every N changes) move to the segment end. Any
  boundary is exact, so delaying them is only a few more ops to replay;
- a unit with an unknown barrier (SWAPDB, an unlisted command) is a segment
  of its own, because it resets every key's checkpoint state.

When reading fails, queued units are forwarded and committed first, so a
partial resync from the safe offset never skips them.

## Alternatives considered

- **Keep one unit at a time.** Simplest, but 10x slower under load.
- **Checkpoint asynchronously from a snapshot of the shadow** (e.g. fork a
  second shadow). Removes pauses entirely, but doubles memory and adds a
  process to manage. Kept as a later option if pauses still show up.
- **Skip checkpoints for new keys and rely on the RDB snapshot.** The
  snapshot is only taken at full resync, so keys created later would have
  no base state. Rejected: breaks exactness.

## Consequences

- Recording keeps up with about 52,000 pipelined writes/s in
  `TestRebuildUnderLoad` (20,000 INCRs, every moment rebuilt exactly).
- Checkpoints for a new key are labelled with the segment start, which can
  be slightly earlier than the key's first change. Rebuilds replay from
  there with the same result.
- Latency to the store grows by at most one batch (1,000 units).
