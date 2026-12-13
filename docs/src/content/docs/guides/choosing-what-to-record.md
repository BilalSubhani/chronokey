---
title: Choosing what to record
description: Key filters, retention per pattern, the value size cap and disk alerts.
---

History grows with your write rate. With small values, expect roughly 50
to 160 bytes per change (more when most writes hit new keys, since each
new key gets a checkpoint), so 1,000 writes a second is about 4 to 14 GB
a day. These settings keep
it to what you need. Each is a flag or an environment variable (see
[Configuration](/reference/configuration/)).

## Which keys

```sh
CHRONOKEY_TRACK="session:* cart:*"      # only these
CHRONOKEY_SKIP="ratelimit:* cache:*"    # everything but these (wins over track)
```

The shadow still receives every write, so recorded keys stay exact even
when a command also reads a key you don't record.

## How long

History is kept for **7 days** by default. Change it overall, per pattern
(first match wins), or turn the limit off:

```sh
CHRONOKEY_RETAIN=30d
CHRONOKEY_RETAIN="7d session:*=90d cache:*=1d"
CHRONOKEY_RETAIN=forever
```

An hourly sweep removes older history. Every moment inside the period
still rebuilds exactly; a key with no change inside it disappears.

## How big

`CHRONOKEY_MAX_VALUE` (default `1MiB`, `0` for no cap) limits what is
stored per change and per checkpoint, measured after compression. Larger
values keep only their size and a hash: the change still shows up, but
that moment can't be rebuilt or restored.

## How full

Chronokey watches the disk holding its data directory. At 85% full
(`CHRONOKEY_DISK_WARN`) it warns in the log and the UI; at 95%
(`CHRONOKEY_DISK_STOP`), or when the store reaches `CHRONOKEY_MAX_STORE`,
it pauses recording until there is room again. The gap is marked, so no
value is rebuilt across it.
