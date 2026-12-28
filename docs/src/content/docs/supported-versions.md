---
title: Supported versions
description: Which Redis and Valkey versions Chronokey records, and the known limits.
---

Every change is tested in CI against these primaries, standalone:

| Primary | Status |
|---|---|
| Valkey 8.1 | supported |
| Valkey 8.0 | supported |
| Valkey 7.2 | supported |
| Redis OSS 7.2 | supported |
| Redis OSS 7.0 | supported |
| Redis OSS 6.2 | supported |
| Redis OSS 6.0 | supported |
| Redis 7.4 and later | not yet |
| Valkey 9 | not yet |

The shadow and scratch are Valkey 8.1 (the scratch needs 8.1+ for import
mode). Redis 7.4 and Valkey 9 send snapshots in newer formats (RDB 12 and
80) that Valkey 8.1 can't load; support for them is planned.

### Redis 6.x and 7.0

Nothing changes in how you run Chronokey: the shadow and scratch stay on
Valkey 8.1. Three things differ under the hood
([decision 0029](https://github.com/BilalSubhani/chronokey/blob/main/docs/decisions/0029-older-redis-primaries.md)):

- **Commands:** Redis 6.x doesn't say which arguments of a command are
  keys, so Chronokey reads that from the shadow. Following a Redis 6.x
  primary without a shadow (`chronokey tail` with no `-shadow`) stops
  with an error.
- **Expiry times:** Redis 6.x sends `EXPIRE key 60` as written, "in 60
  seconds". Chronokey replays it as the time it meant, counted from when
  the command arrived.
- **Restore:** values are rewritten in the primary's older snapshot
  format before `RESTORE`. A stream restored on Redis 6.x loses what
  6.x can't store: its consumer groups' lag and entries-read counts.
  The restore user needs `+pttl` in place of `+pexpiretime` on 6.x.

## Known limits

- **Cluster mode** isn't supported or tested yet.
- **History starts when Chronokey starts.** Keys that haven't changed
  since then have no history.
- **The shadow doubles memory**: it holds a full copy of the primary.
- **Values above the size cap** (`-max-value`, 1 MiB by default) keep
  only their size and a hash, so those moments can't be rebuilt.
