# 0029. Record Redis 6.0 to 7.0 primaries with the Valkey 8.1 shadow

- Status: Accepted
- Date: 2026-12-28

## Context

Chronokey was tested against Valkey 7.2 to 8.1 and Redis 7.2. Many
production primaries still run Redis 6.x or 7.0. Their snapshots (RDB 9
and 10) load fine in the Valkey 8.1 shadow and scratch, but three things
broke when we ran the test suite against them:

1. **Key specs.** Chronokey learns which arguments are keys from the
   primary's `COMMAND INFO`. Redis 6.x has no key specs, and `COMMAND
   INFO` with no arguments returns an empty list, so nothing was recorded.
2. **Relative expiries.** Before 7.0 a primary replicates `EXPIRE k 60`,
   `SETEX` and `SET ... EX` as written. Replaying them later on the
   scratch starts the clock at the replay, so rebuilt expiry times were
   wrong by however long ago the change was.
3. **Restore.** Values come from the shadow as Valkey 8.1 `DUMP`s (RDB
   11). Redis 7.0 and 6.x refuse payloads newer than their own version.
   Redis 6.x also has no `PEXPIRETIME`.

## Decision

Keep the shadow and scratch on Valkey 8.1 for every primary, and close
each gap where it appears:

1. When the primary has no key specs, load the command table from the
   shadow. Valkey 8.1 has every command Redis 6.x has, with key specs.
2. At replay, rewrite relative expiries into the absolute time they
   meant, counted from when Chronokey received the command (`EXPIRE`,
   `PEXPIRE` → `PEXPIREAT`; `SETEX`, `PSETEX`, `SET`/`GETEX ... EX|PX` →
   `PXAT`; `RESTORE` with a TTL → `ABSTTL`). Newer primaries already send
   absolute forms, so nothing changes for them.
3. Restore asks the primary its version with `HELLO` (allowed for every
   user) and rewrites each payload into the primary's RDB version with a
   new package, `dumpfmt`. Only the encodings added after RDB 9 are
   rewritten, into the plain encodings every version reads: listpack
   sets, hashes and sorted sets, quicklist 2 lists, and the newer stream
   fields. On 6.x restore reads expiries with `PTTL`, and compares them
   with a second of slack when checking nothing changed since the preview.

## Alternatives considered

- **Shadow and scratch on the primary's version.** Payloads would match
  the primary, but the scratch needs Valkey 8.1+ import mode, and Redis
  6.x shadows lack `PEXPIRETIME`, which exact checkpoints depend on
  (decision 0012). Users would also have to pick and run matching images.
- **Older key positions from `COMMAND` (first, last, step).** They miss
  commands whose keys move (`ZUNIONSTORE`, `SORT ... STORE`, `MIGRATE`)
  and need the `+command` permission instead of `+command|info`. The
  shadow already knows the exact positions.
- **Restore with plain commands (`HSET`, `RPUSH`, ...) instead of
  `RESTORE`.** Works on any version, but streams with consumer groups
  can't be rebuilt that way, and one transaction of many commands is
  slower and larger than one `RESTORE` per key.
- **Rewriting the stored history to absolute expiries at record time.**
  The history would no longer show what the primary actually ran.

## Consequences

- CI tests every change against Redis 6.0, 6.2 and 7.0 as well.
- Following a Redis 6.x primary without a shadow (`chronokey tail`)
  stops with a clear error.
- A stream restored onto Redis 6.x loses what 6.x can't store: its
  groups' lag and entries-read counters.
- The restore user needs `+pttl` instead of `+pexpiretime` on Redis 6.x.
- Expiries on Redis 6.x are rebuilt to within a few milliseconds (the
  time between the primary running the command and Chronokey receiving
  it), not exactly.
