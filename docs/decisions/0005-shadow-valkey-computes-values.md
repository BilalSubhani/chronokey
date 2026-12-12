# 0005. A shadow Valkey computes values

- Status: Accepted
- Date: 2026-12-12

## Context

The replication stream carries commands (`HINCRBY cart:1 qty 2`), not resulting
values. To store what a key held after each change, something must apply the
commands exactly as Redis/Valkey would, for every data type and command,
including Lua script effects and expiry.

## Decision

Chronokey acts as a primary towards a local "shadow" Valkey and forwards the
exact replication bytes to it. After a key changes, and once the shadow has
acknowledged that offset, Chronokey reads the value with `DUMP key`. A separate
"scratch" Valkey is used later to rebuild values at a past time with `RESTORE`
plus replay.

## Alternatives considered

- **Reimplement command semantics in Go**: hundreds of commands across data
  types, each with edge cases and version differences. One subtle bug means
  silently wrong history, which defeats the purpose of the tool.
- **Read values from the primary after each change**: adds load to the
  production server and races with later writes, so the value read may not
  match the change.
- **Store only commands, no values**: cheap, but answering "what was the value
  at T" then needs a full replay from the start every time.

## Consequences

- Values are exact for every type, because real Valkey computes them.
- The shadow uses as much RAM as the primary. This is stated in the README; a
  "no shadow" mode may come later.
- Chronokey must implement the primary side of the protocol too
  (answer `PSYNC`, forward the RDB, relay ACKs), which is week 1 work.
