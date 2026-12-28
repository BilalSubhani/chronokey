# 0009. Chronokey controls the shadow and authenticates it per run

- Status: Accepted
- Date: 2026-12-13

## Context

The shadow Valkey (see 0005) must replicate from Chronokey, not from the
primary. Chronokey therefore listens for a replication connection, and
whoever completes that handshake receives a full copy of the primary's
data: a sensitive endpoint, even when it only listens locally.

## Decision

On each run Chronokey:

1. listens on `127.0.0.1:0` by default (a free local port);
2. generates a random 256-bit password and sets it on the shadow with
   `CONFIG SET masterauth`;
3. sends the shadow `REPLICAOF <host> <port>`;
4. refuses `PSYNC` from any connection that hasn't sent `AUTH` with that
   password (constant-time compare), closes it, and keeps waiting for the
   real shadow. Each handshake must finish within 10 seconds.

The shadow gets the primary's own replication ID and offsets, and the
snapshot is streamed into it with an EOF mark, so nothing is stored on disk.

## Alternatives considered

- **No authentication, rely on localhost**: any local process, or any
  container on the same network in a compose deployment, could take a copy
  of the data.
- **A fixed password in config**: one more secret to store and rotate; a
  per-run password exists only in memory and in the shadow's runtime config.
- **Allow only the shadow's IP**: containers can share addresses and IPs
  can be spoofed on shared networks; a password is simpler and stronger.
- **TLS with client certificates**: right for a shadow on another host, but
  heavy for the default local setup. It can be added later.
- **Have the user configure the shadow by hand**: error-prone; a wrong
  `REPLICAOF` silently breaks history.

## Consequences

- The shadow is set up automatically; users only give its address.
- Chronokey needs `CONFIG SET` and `REPLICAOF` on the shadow, which is a
  dedicated instance, so this is acceptable.
- After a Chronokey restart the shadow does a full resync (new password,
  new port). Partial resync for the shadow can come later.
