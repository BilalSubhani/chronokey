---
title: Configuration
description: Every serve setting, as a flag and as an environment variable.
---

Every flag can also be set in the environment: `-max-value` is
`CHRONOKEY_MAX_VALUE`, and so on. A flag on the command line wins. Flags
you can repeat take a space-separated list in the environment.

## Connections

| Flag | Environment | Default | What it does |
|---|---|---|---|
| `-primary` | `CHRONOKEY_PRIMARY` | `127.0.0.1:6379` | The primary to record |
| `-user` | `CHRONOKEY_USER` | `chronokey` | Its replication ACL user (empty: default user) |
| `-shadow` | `CHRONOKEY_SHADOW` | `127.0.0.1:6380` | Dedicated shadow Valkey; its data is replaced |
| `-shadow-listen` | `CHRONOKEY_SHADOW_LISTEN` | `127.0.0.1:0` | Where the shadow connects to Chronokey |
| `-shadow-advertise` | `CHRONOKEY_SHADOW_ADVERTISE` | the listen address | Address given to the shadow (containers: `chronokey:7380`) |
| `-scratch` | `CHRONOKEY_SCRATCH` | `127.0.0.1:6381` | Dedicated scratch Valkey 8.1+ with import mode |
| `-listen` | `CHRONOKEY_LISTEN` | `127.0.0.1:7379` | API and UI address |
| `-data` | `CHRONOKEY_DATA` | `chronokey-data` | Data directory |

## What to keep

| Flag | Environment | Default | What it does |
|---|---|---|---|
| `-track` | `CHRONOKEY_TRACK` | every key | Record only keys matching these patterns |
| `-skip` | `CHRONOKEY_SKIP` | none | Don't record keys matching these (wins over track) |
| `-retain` | `CHRONOKEY_RETAIN` | `7d` | How long to keep history; `pattern=period` per pattern; `forever` |
| `-max-value` | `CHRONOKEY_MAX_VALUE` | `1MiB` | Largest value or change stored in full (`0`: no cap) |
| `-checkpoint-every` | `CHRONOKEY_CHECKPOINT_EVERY` | `100` | Changes to a key between checkpoints |
| `-disk-warn` | `CHRONOKEY_DISK_WARN` | `85` | Warn at this disk use (percent; `0`: off) |
| `-disk-stop` | `CHRONOKEY_DISK_STOP` | `95` | Pause recording at this disk use (percent; `0`: off) |
| `-max-store` | `CHRONOKEY_MAX_STORE` | none | Pause recording when the store reaches this size |

## Access

| Flag | Environment | Default | What it does |
|---|---|---|---|
| `-restore` | `CHRONOKEY_RESTORE` | `false` | Allow restoring keys on the primary |
| `-restore-user` | `CHRONOKEY_RESTORE_USER` | `chronokey-restore` | ACL user for restore writes |
| `-public` | `CHRONOKEY_PUBLIC` | `false` | Anyone can read without logging in (demos only) |
| `-max-streams` | `CHRONOKEY_MAX_STREAMS` | `200` | With `-public`, live streams at once |

## Secrets

Only ever from the environment (or the files Chronokey creates):

| Variable | What it is |
|---|---|
| `CHRONOKEY_REPL_PASSWORD` | The replication user's password |
| `CHRONOKEY_SHADOW_PASSWORD` | The shadow's default user, if it has one |
| `CHRONOKEY_SCRATCH_PASSWORD` | The scratch's default user, if it has one |
| `CHRONOKEY_API_TOKEN` | API token (default: generated in `<data>/api-token`) |
| `CHRONOKEY_RESTORE_PASSWORD` | The restore user's password |
| `CHRONOKEY_RESTORE_TOKEN` | Restore token (default: generated in `<data>/restore-token`) |

Sizes take units: `512KiB`, `1MiB`, `50GiB` (or `KB`, `MB`, `GB` for
powers of 1000). Periods: `12h`, `90m`, `7d`, `forever`.
