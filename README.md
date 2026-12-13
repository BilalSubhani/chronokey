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

Chronokey needs three Valkey instances besides your primary: the primary
itself, a **shadow** (an empty, dedicated Valkey that Chronokey keeps
identical to the primary) and a **scratch** (Valkey 8.1+ with
`import-mode yes`, flushed on every rebuild). `dev/compose.yaml` starts all
of them.

```sh
export CHRONOKEY_REPL_PASSWORD=...   # never passed as a flag
chronokey serve -primary 127.0.0.1:6379 -shadow 127.0.0.1:6380 -scratch 127.0.0.1:6381
```

Then, from the same directory:

```sh
chronokey history -values session:8812     # every change, with the value after it
chronokey get -at 5m session:8812          # the value 5 minutes ago
chronokey get -at 2026-12-13T14:03:22Z session:8812
```

The API listens on 127.0.0.1:7379 under `/api/` and needs a token. Unless
`CHRONOKEY_API_TOKEN` is set, `serve` creates one in
`chronokey-data/api-token` (owner-only), and the CLI reads it there.

Open http://127.0.0.1:7379 for the web UI and log in with the same token.
Pick a key, then drag along its timeline (or use the arrow keys) to see the
value after each change and what that change did.

`chronokey tail` prints every change as one JSON line without storing it.

## Build

```sh
(cd web && pnpm install && pnpm build)   # the UI, embedded into the binary
go build -o bin/chronokey ./cmd/chronokey
./bin/chronokey version
```

Without the first step the binary still works; the UI page then says how
to build it. For UI work, run `pnpm dev` in `web/` next to a running
`chronokey serve`: Vite proxies `/api` to it.

Browser tests: `web/e2e/run.sh` builds everything, starts `serve` against
the dev servers, records known changes and runs Playwright in Docker.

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
