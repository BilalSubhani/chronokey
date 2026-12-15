#!/usr/bin/env bash
# Measures what recording costs the primary: valkey-benchmark against the
# dev primary without Chronokey, then with "chronokey serve" recording.
#
# Needs the dev servers (docker compose -f dev/compose.yaml up -d) and
# dev/.env. Usage: bench/overhead.sh [requests] [runs]
#
# Reports throughput and latency per command, how long Chronokey takes to
# catch up after the burst, and store bytes per change. Also measures a
# plain Valkey replica the same way, as the fair point of comparison.
#
# On a machine with enough cores, pin each part to its own so they don't
# compete; use whole physical cores (see bench/README.md):
#   PRIMARY_CPUS=0-1 CHRONOKEY_CPUS=2-5 BENCH_CPUS=6-7 bench/overhead.sh
set -euo pipefail
cd "$(dirname "$0")/.."

REQUESTS=${1:-100000}
RUNS=${2:-3}
CLIENTS=50
KEYSPACE=100000         # random keys: most writes hit a key not seen before
TESTS=set,incr,lpush,hset

set -a; . dev/.env; set +a
DC="docker compose -f dev/compose.yaml"
CLI="$DC exec -T primary valkey-cli"
PRIMARY_CPUS=${PRIMARY_CPUS:-}
CHRONOKEY_CPUS=${CHRONOKEY_CPUS:-}
BENCH_CPUS=${BENCH_CPUS:-}
if [ -n "$PRIMARY_CPUS" ]; then
  docker update --cpuset-cpus "$PRIMARY_CPUS" chronokey-dev-primary-1 >/dev/null
fi
if [ -n "$CHRONOKEY_CPUS" ]; then
  docker update --cpuset-cpus "$CHRONOKEY_CPUS" chronokey-dev-shadow-1 chronokey-dev-scratch-1 >/dev/null
fi
WORK=$(mktemp -d)
cleanup() {
  status=$?
  kill $SERVE_PID 2>/dev/null || true
  docker stop chronokey-bench-replica >/dev/null 2>&1 || true
  if [ $status -ne 0 ] && [ -f "$WORK/serve.log" ]; then
    echo "failed; last lines of the chronokey log:" >&2
    tail -20 "$WORK/serve.log" >&2
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT
SERVE_PID=

go build -o "$WORK/chronokey" ./cmd/chronokey

bench() { # prints CSV lines: "test","rps","avg","min","p50","p95","p99","max"
  # Its own container, so it doesn't share the primary's cores.
  docker run --rm --network host ${BENCH_CPUS:+--cpuset-cpus "$BENCH_CPUS"} valkey/valkey:8.1 \
    valkey-benchmark -h 127.0.0.1 -p 6379 \
    -t "$TESTS" -n "$REQUESTS" -c "$CLIENTS" -r "$KEYSPACE" --csv 2>/dev/null | tail -n +2
}

# median of the numbers on stdin
median() { sort -n | awk '{a[NR]=$1} END {print a[int((NR+1)/2)]}'; }

run_set() { # $1 = label; runs the benchmark $RUNS times, one CSV file per run
  for i in $(seq "$RUNS"); do
    $CLI FLUSHALL >/dev/null
    bench >"$WORK/$1.$i.csv"
  done
}

summary() { # $1 = label -> "test rps p50 p99" medians per test
  for t in SET INCR LPUSH HSET; do
    rps=$(grep -h "^\"$t" "$WORK"/$1.*.csv | cut -d, -f2 | tr -d '"' | median)
    p50=$(grep -h "^\"$t" "$WORK"/$1.*.csv | cut -d, -f5 | tr -d '"' | median)
    p99=$(grep -h "^\"$t" "$WORK"/$1.*.csv | cut -d, -f7 | tr -d '"' | median)
    echo "$t $rps $p50 $p99"
  done
}

echo "baseline: $RUNS runs without Chronokey" >&2
run_set base

# A plain replica on Chronokey's cores: what any replica costs the primary.
echo "replica: $RUNS runs with a plain Valkey replica" >&2
docker run -d --rm --name chronokey-bench-replica --network host \
  ${CHRONOKEY_CPUS:+--cpuset-cpus "$CHRONOKEY_CPUS"} valkey/valkey:8.1 \
  valkey-server --port 6399 --bind 127.0.0.1 --save "" --appendonly no \
  --replicaof 127.0.0.1 6379 --masteruser chronokey --masterauth "$CHRONOKEY_REPL_PASSWORD" >/dev/null
until docker exec chronokey-bench-replica valkey-cli -p 6399 INFO replication | grep -q "master_link_status:up"; do sleep 0.2; done
run_set repl
docker stop chronokey-bench-replica >/dev/null

echo "recording: $RUNS runs with chronokey serve" >&2
SERVE=("$WORK/chronokey" serve -data "$WORK/data" -listen 127.0.0.1:0)
# taskset execs chronokey, so $! is chronokey itself.
[ -n "$CHRONOKEY_CPUS" ] && SERVE=(taskset -c "$CHRONOKEY_CPUS" "${SERVE[@]}")
CHRONOKEY_REPL_PASSWORD=$CHRONOKEY_REPL_PASSWORD "${SERVE[@]}" 2>"$WORK/serve.log" &
SERVE_PID=$!
until grep -q "synced with primary" "$WORK/serve.log"; do
  kill -0 $SERVE_PID 2>/dev/null || { cat "$WORK/serve.log" >&2; exit 1; }
  sleep 0.2
done
sleep 1

catchup=()
for i in $(seq "$RUNS"); do
  $CLI FLUSHALL >/dev/null
  bench >"$WORK/rec.$i.csv"
  # Time until Chronokey's acknowledged offset reaches the primary's. ACKs
  # are sent once a second, so this has 1 s granularity.
  start=$(date +%s.%N)
  target=$($CLI INFO replication | tr -d '\r' | awk -F: '/^master_repl_offset/ {print $2}')
  while :; do
    off=$($CLI INFO replication | tr -d '\r' | grep -o 'offset=[0-9]*' | head -1 | cut -d= -f2 || true)
    kill -0 $SERVE_PID 2>/dev/null || { echo "chronokey exited" >&2; exit 1; }
    [ "${off:-0}" -ge "$target" ] && break
    sleep 0.1
  done
  catchup+=("$(echo "$(date +%s.%N) - $start" | bc)")
done

kill -INT $SERVE_PID; wait $SERVE_PID || true
SERVE_PID=
store_bytes=$(du -sb "$WORK/data/history" | cut -f1)
changes=$((RUNS * REQUESTS * 4 + RUNS))   # 4 tests per run, plus FLUSHALLs

echo
echo "## Overhead: $REQUESTS requests x 4 commands, $CLIENTS clients, $KEYSPACE random keys, median of $RUNS runs"
echo
echo "Cores: primary ${PRIMARY_CPUS:-shared}, chronokey/replica ${CHRONOKEY_CPUS:-shared}, benchmark ${BENCH_CPUS:-shared} (of $(nproc))."
echo
echo "| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |"
echo "|---|---|---|---|---|"
paste -d' ' <(summary base) <(summary repl) <(summary rec) | while read -r t r1 _ b1 _ r2 _ b2 _ r3 _ b3; do
  p2=$(echo "scale=1; ($r2 - $r1) * 100 / $r1" | bc)
  p3=$(echo "scale=1; ($r3 - $r1) * 100 / $r1" | bc)
  printf "| %s | %.0f | %.0f (%s%%) | %.0f (%s%%) | %s / %s / %s |\n" "$t" "$r1" "$r2" "$p2" "$r3" "$p3" "$b1" "$b2" "$b3"
done
echo
echo "Catch-up after each burst (s, 1 s ACK granularity): ${catchup[*]}"
echo "Store: $store_bytes bytes for about $changes changes ($((store_bytes / changes)) bytes/change, before compaction)"
