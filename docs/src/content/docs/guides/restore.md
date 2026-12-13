---
title: Restore
description: Put keys on the primary back to their value at an earlier moment, safely.
---

Restore writes to your primary, so it is **off by default** and has
several guards.

## Turn it on

1. Create a second ACL user that can only read and replace values. Narrow
   `~*` to the keys it may touch:

   ```
   ACL SETUSER chronokey-restore on >PASSWORD ~* +select +dump +pexpiretime +watch +unwatch +multi +exec +restore +del
   ```

2. Start Chronokey with restore on:

   ```sh
   CHRONOKEY_RESTORE=true
   CHRONOKEY_RESTORE_PASSWORD=...
   ```

Chronokey creates a **restore token** in `<data>/restore-token` (or uses
`CHRONOKEY_RESTORE_TOKEN`). The API token can read history but can't
restore: applying a restore needs the restore token too.

## Use it

In the UI, open a key, move to a moment and choose **Restore to this
moment…**, or restore every recorded key matching a pattern from the
Keys view. From the CLI:

```sh
chronokey restore -at 10m cart:8812           # one key, as it was 10 minutes ago
chronokey restore -at 10m -match 'cart:*'     # every recorded key matching
```

## What happens

1. **Preview.** Chronokey rebuilds each key at that moment and compares it
   with the primary now. Each key is marked *restore*, *delete* (it didn't
   exist then), *same* or *skip* (that moment can't be rebuilt).
2. **Confirm.** You see the plan and type the restore token (UI) or
   `yes` (CLI).
3. **Write.** In one transaction: `WATCH` the keys, check that none changed
   since the preview, then `RESTORE … REPLACE` or `DEL` each. If any key
   changed in between, nothing is written and you're asked to preview
   again.

Values travel as `DUMP` payloads. A failed `RESTORE` inside a transaction
doesn't undo the others, so Chronokey checks the payload format against
the primary before writing anything. Run the shadow and scratch on the
same version as the primary.

Restore can't be combined with [public mode](/guides/security/#public-read-only-mode).
