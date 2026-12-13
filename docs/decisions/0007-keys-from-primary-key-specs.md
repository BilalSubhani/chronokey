# 0007. Find keys with the primary's own key specs

- Status: Accepted
- Date: 2026-12-13

## Context

Each replicated command must be turned into "these keys changed". Commands
put keys in different places: `SET k v`, `MSET k1 v1 k2 v2`,
`ZUNIONSTORE dst 2 a b`, `GEORADIUS ... STORE dst`, `XGROUP CREATE stream ...`.
Some name keys they only read (`SINTERSTORE dst a b` changes `dst` only).

## Decision

At startup Chronokey runs `COMMAND INFO` on the primary and builds a table
from its key specs (Redis/Valkey 7+). For each command it applies the same
begin_search / find_keys algorithm the server uses, and keeps only key specs
flagged `OW`, `RW` or `RM` (keys that may change). Specs flagged as not keys
(shard channels) or with unknown search types are skipped.

The replication user therefore needs `+command|info` in addition to
`+psync +replconf +ping`. It only reads command metadata.

## Alternatives considered

- **A hand-written table of commands**: hundreds of entries to keep in step
  with every server version, and blind to module commands.
- **Ask the shadow Valkey instead of the primary**: avoids the extra
  permission, but the shadow may run a different version or lack the
  primary's modules, so key positions could differ.
- **`COMMAND GETKEYS` per command**: one round trip per write, which can't
  keep up with 20k+ writes/sec, and it doesn't say which keys are written.
- **Legacy first/last/step fields**: can't describe keyword- or count-based
  key positions and don't separate read keys from written keys.

## Consequences

- Key extraction is exact for the primary's version and loaded modules.
- A module loaded after Chronokey starts is unknown until restart; its
  changes are logged with `unknown: true` and no keys.
- Users must grant one more read-only permission; the docs must say so.
