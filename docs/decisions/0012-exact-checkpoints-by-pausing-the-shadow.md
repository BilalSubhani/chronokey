# 0012. Exact checkpoints by pausing the shadow

- Status: Accepted
- Date: 2026-12-13

## Context

Values are rebuilt from a checkpoint (a `DUMP` of the key) plus a replay of
the key's later commands (0011). That only works if each checkpoint is the
key's state at a known offset. The shadow applies the stream on its own, so
a `DUMP` taken "soon after" a change may already include later changes.
Replaying from a checkpoint is also only correct for commands that touch
nothing but that key: `SINTERSTORE dst a b` depends on `a` and `b`.

## Decision

Chronokey decides what the shadow receives, so it pauses forwarding at a
unit boundary (a command, or a whole MULTI/EXEC), waits until the shadow's
`ROLE` offset equals that boundary, and `DUMP`s (with `PEXPIRETIME`) over a
separate control connection. The checkpoint is labelled with that exact
offset.

A key gets a checkpoint:

- before its first change since the last barrier, at the boundary just
  before that unit, so every later change can be replayed from it;
- right after a unit that changes it with a command that isn't
  self-contained (names more than one key, or reads other keys; decided
  from the key specs, 0007);
- after every 100 replayable changes (configurable), to bound rebuild work.

Store positions are primary offsets plus a shift that changes only at a
full resync, so positions keep increasing even if the primary restarts and
its offsets start over. Every full resync writes an "unknown" barrier;
`SWAPDB` and commands missing from the command table do too.

## Alternatives considered

- **DUMP after every change, no replay**: no pausing needed, but the
  `DUMP` is still not tied to an exact offset, and large values are copied
  in full on every change.
- **`MULTI` + `DUMP` + `INFO replication` on the shadow**: tells which
  offset a `DUMP` reflects, but that offset is wherever the shadow happened
  to be, not the point we need (just before a key's first change).
- **Inject `REPLCONF GETACK` into the shadow stream**: gets an immediate
  ACK, but the injected bytes shift the shadow's offsets away from the
  primary's. `ROLE` polling needs no stream changes.
- **Parse the primary's RDB to get starting values**: reimplements the RDB
  format, which 0005 set out to avoid.

## Consequences

- Rebuilds are exact for every data type: the checkpoint is exact and
  replayed commands are run by real Valkey (scratch instance, 0013).
- A pause costs one or two round trips to the local shadow. It happens
  once per unit that touches a never-seen key, a non-self-contained
  command, or every 100th change of a key; the overhead benchmark must
  measure it.
- The set of keys with a checkpoint is kept in memory and grows with the
  number of distinct keys. To be bounded with an LRU backed by store
  lookups.
