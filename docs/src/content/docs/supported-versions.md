---
title: Supported versions
description: Which Redis and Valkey versions Chronokey records, and the known limits.
---

Every change is tested in CI against these primaries, standalone:

| Primary | Shadow | Status |
|---|---|---|
| Valkey 9.0, 9.2 | the primary's image | supported, with limits below |
| Valkey 7.2, 8.0, 8.1 | Valkey 8.1 | supported |
| Redis 7.4, 8.0, 8.2, 8.12 | the primary's image | supported, with limits below |
| Redis OSS 6.0, 6.2, 7.0, 7.2 | Valkey 8.1 | supported |

The scratch is Valkey 8.1 for all of them (it needs 8.1+ for import
mode). Chronokey checks at start that the shadow can load the primary's
snapshots, and stops with a message if it can't.

### Redis 7.4 and later, Valkey 9

Their snapshots use newer formats (RDB 12 to 17 for Redis, 80 and up
for Valkey) that only the same server, at the same version or later,
can load. So the shadow runs on the primary's image: set
`SHADOW_IMAGE` and `SHADOW_SERVER` in `deploy/.env`.

The scratch stays Valkey 8.1. Values are rewritten for it, which works
for every type except these, which can't be shown or rebuilt yet
([decision 0030](https://github.com/BilalSubhani/chronokey/blob/main/docs/decisions/0030-newer-redis-and-valkey.md)):

- **Hashes with per-field expiry** (`HEXPIRE`, `HSETEX`): no Valkey 8.1
  can hold them, and their encodings differ between Redis and Valkey.
- **Redis 8 streams that use its newest stream features** (idempotent
  producers). Ordinary streams work.

Commands the scratch doesn't know (newer than Valkey 8.1) aren't
replayed: the key gets a checkpoint from the shadow right after each one.

History is recorded for every value either way, and restore works for
everything the scratch can rebuild.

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
