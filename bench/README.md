# Benchmarks

| Script | Measures |
|---|---|
| `overhead.sh [requests] [runs]` | What recording costs the primary: valkey-benchmark alone, with a plain replica, with Chronokey |
| `primary-cost.sh [seconds] [rates...]` | The primary's CPU, memory and replica buffer under steady shop traffic, alone, with a plain replica and with Chronokey, plus write-to-history lag |
| `timing/` | Write-to-visible latency, value-at-a-moment latency, read latency |
| `load/visitors.js` | Many people browsing the UI at once (k6) |
| `smoke.sh <url>` | Every endpoint answers (after a deploy) |

Results go in `results/YYYY-MM-DD-*.md`, with the machine and setup.

## The one-day benchmark server

The overhead target (under 2% on the primary) can only be checked when
the primary, Chronokey and the load generator don't share cores. Rent a
machine with **dedicated** vCPUs for a day (e.g. Hetzner CCX33: 8
dedicated vCPU, 32 GB; billed by the hour), Ubuntu, Docker installed.

```sh
git clone https://github.com/BilalSubhani/chronokey.git && cd chronokey
cp dev/.env.example dev/.env    # set two random passwords
docker compose -f dev/compose.yaml -f bench/primary-hostnet.yaml up -d --wait   # primary without docker-proxy
set -a; . dev/.env; set +a              # passwords for serve and the benchmark
sudo apt-get install -y golang-go bc   # or Go 1.27 from go.dev

# 1. Fair overhead: each part on its own physical cores (see below)
PRIMARY_CPUS=0-1 CHRONOKEY_CPUS=2-5 BENCH_CPUS=6-7 bench/overhead.sh 200000 5 | tee bench/results/$(date +%F)-overhead.md

# 2. Timing and load, with the demo shop writing
go run ./demo -rate 300 &
CHRONOKEY_API_TOKEN=bench go run ./cmd/chronokey serve &   # wait for "synced"
CHRONOKEY_API_TOKEN=bench go run ./bench/timing -primary 127.0.0.1:6379 | tee bench/results/$(date +%F)-timing.md
docker run --rm --network host -v "$PWD/bench/load:/load" -e BASE=http://127.0.0.1:7379 \
  -e TOKEN=bench -e VUS=1000 grafana/k6 run /load/visitors.js | tee bench/results/$(date +%F)-load.txt
```

Pin by whole physical cores. On most cloud machines each physical core
runs two hardware threads that Linux numbers as neighbours (check with
`lscpu -e=CPU,CORE`: on a CCX33, CPUs 0-1 are core 0, 2-3 core 1, and so
on). Two threads of one core share its execution units and caches, so a
split like 2-4 / 5-7 would put Chronokey and the load generator on the
same core (CPUs 4 and 5) and make them slow each other down, which
then looks like overhead. Hence 0-1 / 2-5 / 6-7.

The primary must run on host networking (bench/primary-hostnet.yaml).
Through Docker's published port, every byte passes docker-proxy, an
unpinned process that the benchmark and Chronokey compete for; on
2026-12-15 that alone made Chronokey look like 3-7% overhead instead of
0-0.8%.

Bring back the `bench/results/` files, then delete the server. If Chronokey
costs the primary clearly more than the plain replica, profile it
(`serve -cpuprofile`) on that machine before changing anything.
