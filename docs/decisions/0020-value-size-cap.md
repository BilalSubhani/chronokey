# 0020. Value size cap: keep the size and a hash above it

- Status: Accepted
- Date: 2026-12-13

## Context

One large value (a cached page, a big JSON blob) changed often can fill
the disk on its own: every change stores the command's arguments, and
checkpoints store the whole value. PLAN section 6 asks for a value size
cap.

## Decision

`serve -max-value` (default 1 MiB, `0` for no cap):

- A command whose arguments add up to more than the cap is stored with its
  name only and marked not replayable, so the key gets a checkpoint right
  after it.
- A checkpoint whose `DUMP` payload is larger than the cap keeps only the
  payload's size and SHA-256. The key's next change gets a fresh
  checkpoint, so history becomes rebuildable again as soon as the value is
  small.
- Rebuilding a moment that depends on such a checkpoint fails with "value
  larger than the recording size cap: only its size (N bytes) and a hash
  were kept". The UI shows that message; restore skips the key.
- The cap applies to the stored size. `DUMP` compresses strings, so
  repetitive text can be much larger than the cap and still be kept.

## Alternatives considered

- **Truncate values**: a truncated value looks real but is wrong, which is
  worse than saying it wasn't kept.
- **Skip large keys entirely**: their change times are still useful ("the
  cache was rewritten 40 times a second"), and they cost little.
- **Store large values out of line, deduplicated**: saves disk only when
  the same value repeats, and adds a second storage path. Possible later
  if users need large values.

## Consequences

- The change history (time, command) of large keys stays complete; their
  values don't.
- The hash lets a later feature say whether two large versions were the
  same.
