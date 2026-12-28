# 0011. History store layout in Pebble

- Status: Accepted
- Date: 2026-12-13

## Context

Decision 1 in the plan chose Pebble (embedded LSM). This record fixes how
history is laid out in it. The queries that matter: all changes of one key
in order, a key's state at a past moment, and changes in a time window.

## Decision

One Pebble database with five tables, each a one-byte key prefix:

| Prefix | Key | Value |
|---|---|---|
| `g` | offset | op: time, db, command, keys, full arguments, transaction, unit end |
| `k` | db, key, offset | index entry: time, command name, replayable flag |
| `c` | db, key, offset | checkpoint: exists, absolute expiry, DUMP payload |
| `b` | offset | barrier: FLUSHDB / FLUSHALL / unknown (SWAPDB, unknown command, missed changes) |
| `t` | time, offset | nothing: maps a time to an offset |

- Integers are big-endian so byte order is numeric order, and range scans
  by offset or time are plain iterator ranges.
- Keys are escaped (`0x00` becomes `0x00 0xFF`, terminator `0x00 0x01`) so
  binary keys work and no key's entries can mix with another's.
- Full arguments are stored once (`g`); each changed key gets a small index
  entry (`k`), so a multi-key command isn't duplicated.
- Compression: Pebble's "Good" preset (fast compression on upper levels,
  zstd on the bottom two, where most history settles).
- Writes use `NoSync`: they survive a process crash; a power loss can drop
  the last moments, which a resync repairs.

## Alternatives considered

- **One store per day (planned in §4)**: makes retention a folder delete,
  but a query near midnight must look in two stores, and every key would
  need a fresh checkpoint each day. Deferred to week 5, when retention is
  built; the key layout doesn't prevent it.
- **Store each key's full value after every change**: simple reads, but a
  large hash or list changed often would be copied in full each time.
  Checkpoints plus replay store each change once (see 0012).
- **JSON or gob values**: JSON can't hold binary arguments cleanly; gob
  carries type information per value. Hand-written varint encoding is
  small and has no surprises.

## Consequences

- History of a key is one prefix scan; the value at a time is one reverse
  seek for the checkpoint plus a scan of later index entries.
- Every change costs one `g` entry, one `k` entry per key and one `t`
  entry.
- Retention (week 5) needs either range deletes per prefix or the per-day
  split.
