# 0021. Retention: a background sweep that keeps later moments exact

- Status: Accepted
- Date: 2026-12-13

## Context

History grows without end (PLAN section 6: about 4 GB a day at 1,000
writes a second). Users need to say how long it is kept, overall and per
key pattern (`session:*` for 30 days, everything else for 7). Deleting
old history is not just deleting old rows: a value is rebuilt from the
last checkpoint before a moment plus the changes after it, so deleting
the wrong thing breaks moments that are still inside the window.

PLAN section 4 suggested one Pebble store per day, so retention means
deleting day folders. Decision 0011 chose one store; this decision keeps
it.

## Decision

`serve -retain 7d` (the default; `12h`, `30d`, `forever` also work) sets
the period for every key; `-retain 'session:*=30d'` (repeatable, first
match wins) sets it per pattern.

A **sweep** runs at start and then every hour. For each key with history,
with `cutoff` = the position at (now - its period):

- **No change at or after the cutoff:** the key's whole history goes, and
  the recorder forgets it, so its next change starts from a fresh
  checkpoint.
- **Otherwise:** everything before the last checkpoint that comes before
  the first change at or after the cutoff goes. That checkpoint, and the
  few changes between it and the cutoff, stay. So every moment from the
  cutoff on still rebuilds exactly, and a key keeps at most one
  checkpoint interval (default 100 changes) beyond its period.
- An op is deleted with the last index entry that refers to it, so an
  op shared by two keys with different periods stays while either needs
  it.
- After a full pass, ops, barriers and time entries below the lowest
  position any key still needs (and below the shortest period's cutoff)
  are range-deleted.
- Before deleting, the sweep records how far trimming reaches. Below
  that, rebuilds no longer assume a key had its first checkpoint's value
  before its first change, because the changes that would disprove it
  may be gone.

The sweep and the recorder share a lock: the recorder holds it from the
start of a batch until its commit, and the sweep takes it for 500 keys at
a time. The sweep never sees half-recorded changes, and recording waits
at most a few milliseconds.

## Alternatives considered

- **One store per day, delete old days** (PLAN's first idea): cheap
  deletes, but every day then needs a checkpoint of every live key at its
  start (or a rebuild across days), and per-pattern periods don't fit
  day folders at all.
- **Pebble's TTL-style compaction filter**: deletes entries by age
  without knowing which checkpoint later moments depend on.
- **Rebuild a fresh checkpoint at the cutoff for every key**: removes
  exactly up to the cutoff, but needs the scratch for every key on every
  sweep. Keeping the existing checkpoint costs at most one checkpoint
  interval of extra history.
- **Keep forever by default**: the disk fills silently on a busy primary.
  Seven days covers the usual "what happened last week" question; users
  who want more say so.

## Consequences

- With the default, history older than 7 days is deleted. Disk space
  comes back as Pebble compacts, not instantly.
- A key unchanged for longer than its period disappears from Chronokey
  (its current value is still on the primary).
- Moments shortly before a key's kept history may still be visible (up
  to one checkpoint interval). Moments before the shortest period's
  cutoff no longer get the "unchanged before its first change" answer.
- A sweep reads every key with history; with millions of keys it takes
  seconds to minutes in the background.
