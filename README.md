# Chronokey

**A time machine for Redis and Valkey.** See what any key held at any moment,
what changed in any time window, and put keys back the way they were.

> Status: early, before 1.0. It records, rebuilds and restores end to end
> and is tested against real servers in CI, but hasn't run in anyone's
> production yet. Docs: `docs/` (Astro Starlight; `pnpm dev` there).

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

The quickest way is Docker: this starts Chronokey, a throwaway primary
and a demo shop writing about 300 changes a second to it.

```sh
docker compose -f deploy/compose.yaml -f deploy/try.yaml up -d
docker compose -f deploy/compose.yaml exec chronokey chronokey token
```

Open http://127.0.0.1:7379 and log in with the token. To record your own
primary, copy `deploy/.env.example` to `deploy/.env`, fill it in, and
start `deploy/compose.yaml` alone. The shadow holds a full copy of the
primary, so the host needs about as much memory as the primary uses.

### Without Docker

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

### Choosing what to record

By default every key's history is kept. To keep less:

```sh
chronokey serve -track 'session:*' -track 'cart:*' -skip 'session:tmp:*' ...
```

`-track` records only matching keys; `-skip` leaves matching keys out and
wins over `-track`. Both take Redis patterns and can repeat. The shadow
still receives every write, so recorded keys stay exact even when a
command also reads an unrecorded one.

Values larger than `-max-value` (default `1MiB`, `0` for no cap) keep only
their size and a hash: their changes still show up, but those moments
can't be rebuilt or restored.

History is kept for 7 days by default. Change it overall or per pattern
(the first matching pattern wins):

```sh
chronokey serve -retain 30d ...                                # every key
chronokey serve -retain 'session:*=90d' -retain 'cache:*=1d' ...  # per pattern, 7d for the rest
chronokey serve -retain forever ...
```

An hourly sweep removes older history. Every moment inside the period
still rebuilds exactly; a key with no change inside it disappears.

Chronokey watches the disk holding its data directory. At 85% full
(`-disk-warn`) it warns in the log and the UI; at 95% (`-disk-stop`), or
when the store reaches `-max-store`, it pauses recording until there is
room again. The gap is marked, so no value is rebuilt across it.
`GET /api/status` reports disk and store usage.

### Configuring with environment variables

Every flag can also come from the environment, which is easier in Docker
Compose or systemd: `-retain` is `CHRONOKEY_RETAIN`, `-max-value` is
`CHRONOKEY_MAX_VALUE`, and so on. A flag on the command line wins. Flags
you can repeat take a space-separated list:

```sh
CHRONOKEY_RETAIN="30d session:*=90d cache:*=1d" \
CHRONOKEY_SKIP="ratelimit:*" chronokey serve
```

### Health check

`GET /api/health` needs no login and answers 200 once Chronokey has
synced with the primary (503 before). `chronokey health` checks it and
exits 0 or 1, for container health checks.

### Public demo mode

`chronokey serve -public` lets anyone read the history without logging
in: every recorded value becomes readable by whoever can reach the API.
It exists for public demos. Writes still need the token, `-public` can't
be combined with `-restore`, and at most `-max-streams` (default 200)
live streams run at once. Put it behind a proxy that rate-limits per IP.

## Restore

Restore puts keys on the primary back to their value at an earlier moment.
It is **off by default**. To turn it on, create a second ACL user that can
only read and replace values (narrow `~*` to the keys it may touch):

```
ACL SETUSER chronokey-restore on >PASSWORD ~* +select +dump +pexpiretime +watch +unwatch +multi +exec +restore +del
```

On Redis 6.x, which has no `PEXPIRETIME`, use `+pttl` in its place.

```sh
export CHRONOKEY_RESTORE_PASSWORD=...
chronokey serve -restore ...
```

`serve -restore` creates a **restore token** in `chronokey-data/restore-token`
(or uses `CHRONOKEY_RESTORE_TOKEN`). The API token can read history but
can't restore; applying a restore needs the restore token too.

```sh
chronokey restore -at 10m cart:8812           # one key
chronokey restore -at 10m -match 'cart:*'     # every recorded key matching
```

It first shows what would change (restore, delete, already the same, or
unknown), then asks before writing. Everything is written in one
transaction, and only if none of the keys changed since the preview.
Values are copied with `DUMP`/`RESTORE`; for an older primary (Redis 6.x
or 7.0) they are rewritten in its own snapshot format first. Details in
[decision 0018](docs/decisions/0018-restore.md) and
[decision 0029](docs/decisions/0029-older-redis-primaries.md).

## Benchmarks

On one 2 vCPU / 4 GB server running everything at once (primary, shadow,
scratch, Chronokey, ~280 writes/s and the load generator):

- A write shows up in history **4.5 ms** (p50) after it hits the primary.
- A past value rebuilds in **1.4-2.5 ms** (p50), depending on how many
  changes are replayed on top of the nearest checkpoint.
- **1,000 simulated visitors** browsing the UI: 715 requests/s, reads p95
  162 ms, rebuilds p95 456 ms, no errors.

Method and full tables: [bench/results/2026-12-13-load.md](bench/results/2026-12-13-load.md).
On a dedicated 8-vCPU server with each part on its own physical cores,
recording costs the primary **at most 1.1%** throughput against a plain
replica (target: under 2%), confirmed over two runs
([results](bench/results/2026-12-15-dedicated.md)).

## Supported primaries

Tested in CI on every change, standalone: **Valkey 7.2 to 9.2** and
**Redis 6.0 to 8.12**. For Redis 7.4+ and Valkey 9, run the shadow on the
primary's image (`SHADOW_IMAGE` in `deploy/.env`): their snapshots load
only there. Hashes with per-field expiry from those versions can't be
rebuilt yet. Details: [supported versions](https://chronokey.dev/supported-versions/).

## Releases

Versions follow [Semantic Versioning](https://semver.org): a **patch**
release only fixes bugs, a **minor** one adds features without breaking
flags, the API or stored history, and a **major** one says in its notes
what to change. Binaries are on the GitHub releases page; images are
`ghcr.io/bilalsubhani/chronokey:X.Y.Z` (also `:X.Y` and `:latest`).
See [decision 0025](docs/decisions/0025-versioning-and-releases.md).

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

### Smoke, timing and load tests

```sh
bench/smoke.sh https://demo.example.com              # every endpoint answers; exits 1 if not
go run ./bench/timing -api http://127.0.0.1:7379 -primary 127.0.0.1:6379
docker run --rm --network host -v "$PWD/bench/load:/load" \
  -e BASE=http://127.0.0.1:7379 -e TOKEN=... -e VUS=100 grafana/k6 run /load/visitors.js
```

`timing` prints a Markdown report: how long a write takes to show up in
history, value-at-a-moment latency by changes replayed, and read latency.
`visitors.js` simulates people browsing the UI (open a key, scrub its
timeline, look at changes and the heatmap); aim it at Chronokey directly,
since a proxy's per-IP limit would turn one load generator away.

### Demo traffic

`demo/` is a fake shop that writes realistic traffic to a primary:
sessions, carts, stock, orders, best sellers, rate limiters and the odd
price change. Use it to try Chronokey with data worth looking at:

```sh
go run ./demo -addr 127.0.0.1:6379 -rate 100   # about 300 writes/sec
```

## License

[Apache-2.0](LICENSE)
