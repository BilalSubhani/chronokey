# 0030. Record Redis 7.4+ and Valkey 9 with a shadow on the primary's image

- Status: Accepted
- Date: 2026-12-29

## Context

Redis 7.4 and later write snapshots in RDB 12 (Redis 8.12 is at 17), and
Valkey 9 in RDB 80 and up. The Valkey 8.1 shadow refuses them, so a full
sync never completes. Every Valkey also refuses their `DUMP` payloads,
which the scratch needs to rebuild values. Testing showed:

- A payload from any of them fails `RESTORE` on Valkey 8.1 and 9 with
  "payload version or checksum are wrong", even for a plain string.
- Apart from the version number, almost every value is encoded the
  same as in RDB 11. The exceptions: hashes with per-field expiry
  (Redis type 25, Valkey type 22, laid out differently), and Redis 8.12
  streams (type 27: type 21 plus a field per consumer group and five at
  the end).

## Decision

- **The shadow runs on the primary's image**, at its version or later.
  The deploy compose takes `SHADOW_IMAGE` and `SHADOW_SERVER`. At start,
  Chronokey compares both servers' versions (`HELLO`) and stops with a
  message if the shadow can't load the primary's snapshots, instead of
  retrying forever.
- **The scratch stays Valkey 8.1.** Payloads it refuses (RDB above its
  own, or 12 to 79, which no Valkey reads) are rewritten as RDB 11 by
  `dumpfmt`. Redis 8.12 streams convert to type 21 as long as their new
  counts are zero (no idempotent producers); otherwise the value is
  refused rather than guessed at.
- **Commands the scratch doesn't know** (from its `COMMAND LIST` at
  start) are recorded as not replayable, so the key gets a checkpoint
  from the shadow right after each one.
- Restore copies values straight back: they come from the scratch in
  RDB 11, which every newer primary loads.

## Alternatives considered

- **Scratch on the primary's image too.** Redis has no import mode, so
  replaying a past expiry would delete keys that were alive at that
  moment (decision 0013).
- **Scratch on Valkey 9.** It loads Valkey 9 payloads natively, but
  still refuses Redis 7.4+ ones, so the rewriting is needed anyway; one
  scratch image for everyone is simpler to run and to test.
- **Rewriting the whole snapshot stream for a Valkey 8.1 shadow.** No
  second image to run, but it means transcoding every record type,
  opcode and module in a format that changes with each Redis release.
- **Converting hashes with per-field expiry by dropping the expiries.**
  The rebuilt value would look right but be wrong about when fields
  disappear. Better to say it can't be shown.

## Consequences

- CI tests Valkey 9.0 and 9.2 and Redis 7.4, 8.0, 8.2 and 8.12, each with
  its own shadow image.
- Hashes with per-field expiry from those versions can't be rebuilt or
  restored. Their history (commands and times) is still recorded.
- New Redis releases may add encodings again; values using them are
  refused with a clear error until `dumpfmt` learns them.
- Users of newer primaries run two images (the primary's for the
  shadow, Valkey 8.1 for the scratch).
