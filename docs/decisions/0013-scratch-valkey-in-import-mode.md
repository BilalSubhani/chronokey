# 0013. Rebuild values in a scratch Valkey running in import mode

- Status: Accepted
- Date: 2026-12-13

## Context

A value at a past moment is rebuilt by restoring the nearest earlier
checkpoint and replaying the key's later commands (0012). Running those
commands on real Valkey keeps every data type exact (0005). But replayed
commands carry absolute expiry times (`SET ... PXAT`, `PEXPIREAT`) that are
now in the past, so a normal Valkey deletes the key the moment it is
restored or touched, even though it was alive at the moment being rebuilt.

## Decision

Rebuilds run on a dedicated scratch Valkey 8.1+ with `import-mode yes`.
Chronokey's connection marks itself `CLIENT IMPORT-SOURCE ON`; such a
connection can read and change keys whose expiry has passed, and the server
never expires keys by itself. A rebuild is one pipeline:
`FLUSHALL`, `RESTORE ... ABSTTL` of the checkpoint, the replayed commands
(and `FLUSHALL` for FLUSHDB/FLUSHALL barriers), then `DUMP`, `PEXPIRETIME`,
`TYPE` and a type-specific read. Expiry is then judged against the time of
the rebuilt moment: a key whose expiry had passed by then is reported as
not existing.

Positions inside a transaction are moved to its end: a transaction is one
moment, and checkpoints exist only at unit boundaries.

## Alternatives considered

- **Strip or rewrite expiry arguments before replay**: means parsing and
  changing commands, i.e. reimplementing command semantics, which 0005
  avoids. Expiry hides in many commands (`SET` options, `GETEX`,
  `PEXPIREAT`, `RESTORE`).
- **Replay into the scratch as a replica (replicas don't expire keys)**:
  replicas still hide logically expired keys from reads, so the result
  can't be read back.
- **Rebuild in the shadow**: the shadow must stay identical to the primary;
  restoring old values into it would corrupt it.
- **Reimplement data types in Go**: exactly what the shadow design avoids.

## Consequences

- Rebuilds are exact for every type and for keys with expiry, tested on
  841 moments of keys changed 100+ times each.
- The scratch must be Valkey 8.1 or newer, even when the primary is Redis
  or older Valkey. It is Chronokey's own instance, so this doesn't limit
  users' primaries. DUMP payloads from much newer servers (e.g. Redis 7.4
  RDB 12) may not RESTORE into it; to be checked when CI tests all targets.
- Rebuilds take turns on one scratch connection; a pool of scratch
  instances can come later if rebuilds become a bottleneck.
