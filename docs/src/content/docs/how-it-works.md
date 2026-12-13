---
title: How it works
description: A fake replica, a shadow that computes values, checkpoints, and a scratch that rebuilds the past.
---

```
 your primary
      │  replication stream (Chronokey is a replica)
      ▼
 Chronokey ─────── same stream ──────▶ shadow Valkey
      │                                computes every value
      ▼
 history store: every change + checkpoints
      │
      ▼  "value at 14:03?"
 scratch Valkey: checkpoint + replay ──▶ UI / API / CLI
```

## 1. Join as a replica

Chronokey speaks the replication protocol: it sends `PSYNC`, receives the
primary's snapshot and then every write command, in order, with its
replication offset. Your app and the primary don't change. Chronokey only
needs an ACL user with `+psync +replconf +ping +command|info`.

If the connection drops, it resumes with a partial resync from where it
stopped. When that isn't possible (after a restart, or when the primary's
backlog has moved on), it does a full resync and marks a gap, so no value
is ever rebuilt across missing data.

## 2. Let a real Valkey compute values

Re-implementing Redis semantics for every command and type would be
endless and never exact. Instead Chronokey forwards the stream, unchanged,
to a **shadow** Valkey that it makes its own replica. The shadow holds
the same data as the primary at the same offset.

## 3. Store changes and checkpoints

For each command, Chronokey works out which keys it touched (from the
server's own key specs, `COMMAND INFO`) and stores the change under each
key with its offset and time. Every so many changes to a key (100 by
default), it pauses the shadow's stream at an exact offset and stores a
`DUMP` of the key: a **checkpoint**. Transactions and scripts stay
together as one unit.

## 4. Rebuild any moment

To show a key at a past moment, Chronokey takes the nearest checkpoint
before it, `RESTORE`s it into the **scratch** Valkey, replays the key's
changes up to that moment, and reads the result. The scratch runs in
import mode, so replayed keys don't expire on their own halfway through.

## 5. Put it back (optional)

[Restore](/guides/restore/) previews what would change, then writes the
rebuilt `DUMP`s to the primary in one transaction, only if no key changed
since the preview.

The reasoning behind each piece, with the alternatives that were rejected,
is in the [design decisions](/decisions/0005-shadow-valkey-computes-values/).
