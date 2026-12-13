# 0018. Restore: preview, then an all-or-nothing write to the primary

- Status: Accepted
- Date: 2026-12-13

## Context

Restore is the one feature that writes to production data: put one key,
or every recorded key matching a pattern, back to its value at an earlier
moment. A mistake here destroys data, so the design must make it hard to
restore the wrong thing, impossible to overwrite a change made after you
looked, and off unless someone turns it on (plan decision 9).

## Decision

**Off by default.** `chronokey serve -restore` turns it on. It then needs:

- a separate ACL user on the primary (`-restore-user`, default
  `chronokey-restore`, password in `CHRONOKEY_RESTORE_PASSWORD`) allowed
  to run only `SELECT DUMP PEXPIRETIME WATCH UNWATCH MULTI EXEC RESTORE
  DEL`. Its key patterns can limit what restore may touch
  (`~session:*`);
- a **restore token**, separate from the API token:
  `CHRONOKEY_RESTORE_TOKEN`, or `<data>/restore-token` created (mode 0600)
  on first start with `-restore`.

**Two steps.**

1. `POST /api/restore/preview` with a key or a pattern and a moment.
   Chronokey rebuilds each key's value at that moment, reads its current
   value from the primary (`DUMP`, `PEXPIRETIME`) and returns a plan: for
   every key, restore / delete / nothing to do / can't (and why), with
   both values so the UI can show the difference. The plan remembers a
   hash of every current value. It lives 10 minutes in memory and can be
   used once.
2. `POST /api/restore` with the plan id and the restore token. Chronokey
   `WATCH`es every key in the plan, checks each current value still has
   the hash seen in the preview, then writes everything in one
   `MULTI`/`EXEC`: `RESTORE key ttl payload REPLACE ABSTTL` (the exact
   `DUMP` payload, so every type comes back exactly, expiry included) or
   `DEL`. If any key changed after the preview, nothing is written and the
   answer is "changed since the preview, preview again".

**Checked before writing.** `MULTI` doesn't undo the commands before a
failing one, so a payload the primary can't load must be caught before
`EXEC`: the preview compares the RDB version in the payloads with the
version in the primary's own `DUMP` replies and refuses if ours is newer.

**Limits.** At most 1,000 keys and 64 MB of values per plan; only keys
Chronokey has recorded in that database; one restore at a time. Every
restore is logged, and it also appears in the key's history like any
other write.

## Alternatives considered

- **Rewrite values with ordinary commands** (`HSET`, `RPUSH`, ...): works
  across versions, but it is not exact (stream consumer groups, encodings,
  expiry races) and needs code per type. `DUMP`/`RESTORE` is exact by
  construction, and our payloads already come from a Valkey replica of
  this primary.
- **One step with a `confirm` flag**: easy to call by mistake from a
  script, and nothing pins what you agreed to overwrite.
- **Overwrite without the `WATCH` check**: a write made by the application
  between preview and confirm would be lost silently.
- **One key at a time** (no transaction): a pattern restore that fails
  halfway leaves a mix of old and new values.
- **A Lua script**: same no-rollback behaviour as `MULTI`, and `EVAL` is a
  much broader permission to grant.
- **Reuse the replication user or the API token**: reading history is
  common (dashboards, people browsing); writing must be rarer and
  separately revocable. Removing the ACL user or the token turns restore
  off without touching anything else.

## Consequences

- Run the shadow and scratch on the same Valkey or Redis version as the
  primary (they produce the payloads); a newer one is refused at preview.
- The version check needs at least one key in the plan to exist on the
  primary now. When none does there is nothing to compare with, and a
  payload the primary rejects at `EXEC` would leave the earlier keys of
  the transaction written. The result then lists exactly which keys were
  written and which failed.
- Keys that exist on the primary but were never recorded aren't part of
  a pattern restore: Chronokey doesn't know their past.
- Plans live in memory, so a server restart drops open previews.
