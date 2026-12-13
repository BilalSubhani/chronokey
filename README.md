# Chronokey

**A time machine for Redis and Valkey.** See what any key held at any moment,
what changed in any time window, and put keys back the way they were.

> Status: early development. Nothing is usable yet.

## How it works

Chronokey connects to your primary as a replica, so your app needs no changes.
It forwards the replication stream to a local "shadow" Valkey, which computes
every value exactly, and stores each change with its replication offset and
time. Design choices are recorded in [docs/decisions](docs/decisions/).

## Build

```sh
go build -o bin/chronokey ./cmd/chronokey
./bin/chronokey -version
```

## Development

Local Valkey servers (a primary and a shadow) run in Docker:

```sh
cp dev/.env.example dev/.env   # then set a password
docker compose -f dev/compose.yaml up -d --wait
```

The primary listens on 127.0.0.1:6379, the shadow on 127.0.0.1:6380.

## License

[Apache-2.0](LICENSE)
