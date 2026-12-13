# 0019. Key filters: decided when recording, set by flags

- Status: Accepted
- Date: 2026-12-13

## Context

Recording every key can cost a lot of disk (PLAN section 6), and many
keys aren't worth a history: rate-limit counters, locks, caches. Users
need to say which keys to keep (`session:*`) and which to leave out
(`ratelimit:*`).

## Decision

- `serve -track <pattern>` (repeatable) records only matching keys;
  `-skip <pattern>` (repeatable) leaves keys out and wins over `-track`.
  Redis glob patterns, matched on the key name in every database.
- The recorder drops unrecorded keys from each change before anything is
  stored: no op, index entry or checkpoint for them. A change left with no
  keys stores nothing, except barriers (`FLUSHDB`, `SWAPDB`, unknown
  commands), which are always kept because they affect recorded keys too.
- The shadow still receives every byte. A recorded key changed by a
  command that read an unrecorded one (`SUNIONSTORE kept other`) is exact,
  because its checkpoint comes from the shadow.
- Filters only change when `serve` restarts, and every start records a
  "recording started" barrier, so a key that was skipped for a while is
  never rebuilt across the gap.

## Alternatives considered

- **Filter in the shadow too** (forward only some keys): the shadow would
  no longer match the primary, and checkpoints of recorded keys that depend
  on unrecorded ones would be wrong.
- **Record everything, filter when reading**: saves no disk, which is the
  point.
- **Settings in SQLite, editable in the UI** (PLAN decision 2): the right
  home once there are users and settings screens; until then a flag is
  simpler, visible in the service definition and needs no migration. The
  same patterns can move into SQLite later.

## Consequences

- Changing filters means restarting `serve`; history before the restart
  is untouched.
- Keys that were never recorded can't be browsed or restored.
