# Benchmarks

| Script | Measures |
|---|---|
| `overhead.sh [requests] [runs]` | What recording costs the primary: valkey-benchmark alone, with a plain replica, with Chronokey |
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
docker compose -f dev/compose.yaml up -d --wait
set -a; . dev/.env; set +a              # passwords for serve and the benchmark
sudo apt-get install -y golang-go bc   # or Go 1.27 from go.dev

# 1. Fair overhead: each part on its own cores
PRIMARY_CPUS=0-1 CHRONOKEY_CPUS=2-4 BENCH_CPUS=5-7 bench/overhead.sh 200000 5 | tee bench/results/$(date +%F)-overhead.md

# 2. Timing and load, with the demo shop writing
go run ./demo -rate 300 &
CHRONOKEY_API_TOKEN=bench go run ./cmd/chronokey serve &   # wait for "synced"
CHRONOKEY_API_TOKEN=bench go run ./bench/timing -primary 127.0.0.1:6379 | tee bench/results/$(date +%F)-timing.md
docker run --rm --network host -v "$PWD/bench/load:/load" -e BASE=http://127.0.0.1:7379 \
  -e TOKEN=bench -e VUS=1000 grafana/k6 run /load/visitors.js | tee bench/results/$(date +%F)-load.txt
```

Bring back the `bench/results/` files, then delete the server. If Chronokey
costs the primary clearly more than the plain replica, profile it
(`serve -cpuprofile`) on that machine before changing anything.
