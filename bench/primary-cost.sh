#!/usr/bin/env bash
# What recording costs the primary under steady traffic: the demo shop
# writes at a fixed rate while we sample the primary's own counters, three
# ways: alone, with a plain Valkey replica, and with Chronokey recording.
#
# Reports per setup and rate: the primary's CPU (share of one core, from
# used_cpu_user + used_cpu_sys), its memory (used_memory, and the buffer it
# keeps for replicas, mem_clients_slaves) and the writes per second it
# served. With Chronokey it also reports how long a write takes to show up
# in history (bench/timing), which is the lag a user sees.
#
# Needs the dev servers (docker compose -f dev/compose.yaml up -d) and
# dev/.env. Usage: bench/primary-cost.sh [seconds per run] [rates...]
# Rates are shopper actions per second (about 3 writes each).
set -euo pipefail
cd "$(dirname "$0")/.."

SECONDS_PER_RUN=${1:-60}
shift || true
if [ $# -gt 0 ]; then RATES=("$@"); else RATES=(300 1500); fi
declare -A lag
WARMUP=10

set -a; . dev/.env; set +a
CLI="docker compose -f dev/compose.yaml exec -T primary valkey-cli"
WORK=$(mktemp -d)
SERVE_PID=
LOAD_PID=
cleanup() {
  [ -n "$LOAD_PID" ] && kill "$LOAD_PID" 2>/dev/null || true
  [ -n "$SERVE_PID" ] && kill "$SERVE_PID" 2>/dev/null || true
  docker stop chronokey-bench-replica >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

go build -o "$WORK/chronokey" ./cmd/chronokey
go build -o "$WORK/demo" ./demo
go build -o "$WORK/timing" ./bench/timing

info() { $CLI INFO "$1" | tr -d '\r'; }
field() { awk -F: -v k="$1" '$1 == k {print $2}'; }

# measure LABEL RATE: run the shop at RATE, sample for SECONDS_PER_RUN and
# print one line: label rate cpu% mem_mb replbuf_kb writes_per_s
measure() {
  local label=$1 rate=$2
  $CLI FLUSHALL >/dev/null
  "$WORK/demo" -addr 127.0.0.1:6379 -rate "$rate" >/dev/null 2>&1 &
  LOAD_PID=$!
  sleep "$WARMUP"
  local c0 c1 n0 n1 t0 t1 mem=0 buf=0 samples=0
  c0=$(info cpu | awk -F: '/^used_cpu_(user|sys):/ {s += $2} END {printf "%.3f", s}')
  n0=$(info stats | field total_commands_processed)
  t0=$(date +%s.%N)
  for _ in $(seq "$SECONDS_PER_RUN"); do
    sleep 1
    m=$(info memory)
    mem=$((mem + $(echo "$m" | field used_memory)))
    b=$(echo "$m" | field mem_clients_slaves)
    [ "${b:-0}" -gt "$buf" ] && buf=$b
    samples=$((samples + 1))
  done
  c1=$(info cpu | awk -F: '/^used_cpu_(user|sys):/ {s += $2} END {printf "%.3f", s}')
  n1=$(info stats | field total_commands_processed)
  t1=$(date +%s.%N)
  kill "$LOAD_PID"; wait "$LOAD_PID" 2>/dev/null || true
  LOAD_PID=
  echo "$label $rate $(echo "scale=1; ($c1 - $c0) * 100 / ($t1 - $t0)" | bc) \
$(echo "scale=1; $mem / $samples / 1048576" | bc) $((buf / 1024)) \
$(echo "scale=0; ($n1 - $n0) / ($t1 - $t0)" | bc)"
}

results=()
for rate in "${RATES[@]}"; do
  echo "rate $rate: primary alone" >&2
  results+=("$(measure alone "$rate")")

  echo "rate $rate: with a plain replica" >&2
  docker run -d --rm --name chronokey-bench-replica --network host valkey/valkey:8.1 \
    valkey-server --port 6399 --bind 127.0.0.1 --save "" --appendonly no \
    --replicaof 127.0.0.1 6379 --masteruser chronokey --masterauth "$CHRONOKEY_REPL_PASSWORD" >/dev/null
  until docker exec chronokey-bench-replica valkey-cli -p 6399 INFO replication | grep -q "master_link_status:up"; do sleep 0.2; done
  results+=("$(measure replica "$rate")")
  docker stop chronokey-bench-replica >/dev/null

  echo "rate $rate: with Chronokey" >&2
  rm -rf "$WORK/data"
  CHRONOKEY_API_TOKEN=bench "$WORK/chronokey" serve -data "$WORK/data" -listen 127.0.0.1:7398 2>"$WORK/serve.log" &
  SERVE_PID=$!
  until grep -q "synced with primary" "$WORK/serve.log"; do
    kill -0 "$SERVE_PID" 2>/dev/null || { cat "$WORK/serve.log" >&2; exit 1; }
    sleep 0.2
  done
  # The visibility probes run inside the measured window, under the load.
  (sleep $((WARMUP + 5)); CHRONOKEY_API_TOKEN=bench "$WORK/timing" -api http://127.0.0.1:7398 \
    -primary 127.0.0.1:6379 -probes 100 -rebuilds 1 -reads 1 >"$WORK/timing.$rate" 2>&1) &
  timing_pid=$!
  results+=("$(measure chronokey "$rate")")
  wait "$timing_pid" || true
  # Row: | name | writes | p50 | p95 | p99 | max |
  lag[$rate]=$(grep "SET on primary" "$WORK/timing.$rate" | head -1 | awk -F'|' '{gsub(/ /, ""); print $4 " / " $5 " / " $6}')
  kill -INT "$SERVE_PID"; wait "$SERVE_PID" 2>/dev/null || true
  SERVE_PID=
done

echo
echo "## Primary cost under steady load, $SECONDS_PER_RUN s per run"
echo
echo "Host: $(nproc) vCPU, everything on one machine. CPU is the primary's own time, as a share of one core."
echo
echo "| Commands/s | Setup | Primary CPU | Primary memory | Replica buffer (max) |"
echo "|---:|---|---:|---:|---:|"
for r in "${results[@]}"; do
  read -r label rate cpu mem buf wps <<<"$r"
  echo "| $wps | $label | $cpu% | $mem MB | $buf KB |"
done
echo
echo "Write to visible in history with Chronokey, under the same load (p50 / p95 / p99):"
for rate in "${RATES[@]}"; do echo "- $rate shop actions/s: ${lag[$rate]}"; done
