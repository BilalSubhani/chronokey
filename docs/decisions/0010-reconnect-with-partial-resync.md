# 0010. Reconnect with partial resync, retry only network errors

- Status: Accepted
- Date: 2026-12-13

## Context

Connections to the primary drop: restarts, network blips, `CLIENT KILL`,
timeouts. A full resync after every drop would make the primary fork and
send a whole snapshot, and would leave a gap in the history. The primary
keeps a backlog of recent stream bytes so a replica can resume with
`PSYNC <replid> <offset>` and get `+CONTINUE`.

## Decision

- On a network error (EOF, reset, timeout, refused) Chronokey reconnects
  with exponential backoff (0.5 s doubling to 30 s, reset after a
  successful sync) and sends `PSYNC <replid> <safe offset>`.
- On `+CONTINUE` the parser keeps its state: it drops an unfinished
  transaction and restores the database selected at the safe offset
  (decision 0008), and the command table is reloaded.
- Stream bytes go to the shadow only up to the safe offset, so after a
  resume the shadow never receives a transaction twice.
- If the primary answers `+FULLRESYNC` instead (backlog overwritten), the
  shadow is rebuilt from the new snapshot and a warning says that changes
  made while disconnected are missing.
- If the shadow connection fails, the next attempt is a full resync, because
  a shadow can only be rebuilt from a snapshot.
- Refused logins, missing permissions, protocol errors and errors from the
  change consumer are not retried: they would fail the same way forever.

## Alternatives considered

- **Always full resync on reconnect**: simple, but forks the primary and
  sends the whole dataset on every blip, and loses history in the gap.
- **Retry every error**: hides configuration mistakes (wrong password,
  missing ACL permission) behind an endless reconnect loop.
- **Keep Chronokey's own backlog to resume the shadow**: would avoid full
  resyncs when only the shadow drops, but adds memory and code before it is
  needed. A candidate for later.

## Consequences

- Short drops cost nothing: no snapshot, no gap, no duplicates. A test cuts
  the connection between commands and in the middle of a transaction and
  checks the log and the shadow afterwards.
- A drop longer than the primary's backlog (`repl-backlog-size`) leaves a
  gap; the docs should recommend a backlog sized for expected outages.
- Losing the shadow costs a full resync of the primary.
