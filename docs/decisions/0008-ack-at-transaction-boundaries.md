# 0008. Acknowledge and resume only at transaction boundaries

- Status: Accepted
- Date: 2026-12-13

## Context

A replica reports a replication offset to the primary (`REPLCONF ACK`) and
sends it again in `PSYNC` after a reconnect. The primary then resends
everything after that offset. If the offset points inside a `MULTI ... EXEC`
block, the resent stream starts with the middle of a transaction and no
`MULTI`, so the transaction can't be grouped or applied as one unit.

## Decision

Chronokey keeps two offsets:

- the stream offset: just after the last command read;
- the safe offset: just after the last command that is not inside an open
  transaction.

ACKs report the safe offset, and resuming will use it. Changes inside a
transaction are held back and emitted together at `EXEC`, each tagged with
the same transaction ID (the offset just after `MULTI`).

## Alternatives considered

- **Acknowledge the stream offset**: simpler, but a reconnect mid-transaction
  would replay half a transaction.
- **Emit transaction commands immediately and fix up on reconnect**:
  consumers could see a partial transaction that never completes.

## Consequences

- The change log never contains part of a transaction.
- Inside a very large transaction, ACKs pause until `EXEC`; the primary sees
  this as a short lag. Real Valkey replicas behave the same way.
