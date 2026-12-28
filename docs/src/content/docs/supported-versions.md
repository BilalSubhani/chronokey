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
| Redis 7.4 and later | not yet |
| Valkey 9 | not yet |

The shadow and scratch are Valkey 8.1 (the scratch needs 8.1+ for import
mode). Redis 7.4 and Valkey 9 send snapshots in newer formats (RDB 12 and
80) that Valkey 8.1 can't load; support for them is planned.

## Known limits

- **Cluster mode** isn't supported or tested yet.
- **History starts when Chronokey starts.** Keys that haven't changed
  since then have no history.
- **The shadow doubles memory**: it holds a full copy of the primary.
- **Values above the size cap** (`-max-value`, 1 MiB by default) keep
  only their size and a hash, so those moments can't be rebuilt.
