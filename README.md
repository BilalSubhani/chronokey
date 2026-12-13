# Chronokey

**A time machine for Redis and Valkey.** See what any key held at any moment,
what changed in any time window, and put keys back the way they were.

> Status: early development. Nothing is usable yet.

## How it works

Chronokey connects to your primary as a replica, so your app needs no changes.
It forwards the replication stream to a local "shadow" Valkey, which computes
every value exactly, and stores each change with its replication offset and
time. Design choices are recorded in [docs/decisions](docs/decisions/).

## Primary permissions

Chronokey needs a user that can replicate and read command metadata:

```
ACL SETUSER chronokey on >PASSWORD +psync +replconf +ping +command|info
```

## Try it

```sh
export CHRONOKEY_REPL_PASSWORD=...   # never passed as a flag
chronokey tail -primary 127.0.0.1:6379 -user chronokey
```

Every change is printed as one JSON line: offset, database, command, keys,
and a transaction ID for commands inside MULTI/EXEC.

Add `-shadow 127.0.0.1:6380` to keep a shadow Valkey in sync. Chronokey
sets it up itself (`CONFIG SET masterauth` with a random per-run password,
then `REPLICAOF`), so use a dedicated, empty Valkey for it: its data is
replaced by the primary's.

## Build

```sh
go build -o bin/chronokey ./cmd/chronokey
./bin/chronokey version
```

## Development

Local Valkey servers (a primary and a shadow) run in Docker:

```sh
cp dev/.env.example dev/.env   # then set a password
docker compose -f dev/compose.yaml up -d --wait
```

The primary listens on 127.0.0.1:6379, the shadow on 127.0.0.1:6380 and the
scratch (used to rebuild past values) on 127.0.0.1:6381.

Integration tests run against them when these are set:

```sh
set -a; . dev/.env; set +a
CHRONOKEY_TEST_PRIMARY=127.0.0.1:6379 CHRONOKEY_TEST_SHADOW=127.0.0.1:6380 \
  CHRONOKEY_TEST_SCRATCH=127.0.0.1:6381 go test -p 1 ./...
```

`-p 1` runs the packages one at a time: they share the same servers, and
some tests (backlog overflow, offset checks) assume no other replica is
connected.

## License

[Apache-2.0](LICENSE)
