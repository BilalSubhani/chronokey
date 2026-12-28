#!/usr/bin/env bash
# Same pinning as overhead.sh (primary 0-1, Chronokey/replica 2-5, benchmark
# 6-7); needs the primary on host networking (bench/primary-hostnet.yaml)
# and runs on a dedicated server as root (writes to /root/il).
# Overhead with the order rotated each round, so no setup always runs first.
# usage: [D=value-bytes] interleave.sh requests rounds
set -euo pipefail
cd /root/chronokey; set -a; . dev/.env; set +a
N=$1; ROUNDS=$2; D=${D:-3}
CLI="docker compose -f dev/compose.yaml exec -T primary valkey-cli"
W=/root/il; rm -rf $W; mkdir -p $W
[ "$(docker inspect -f '{{.HostConfig.NetworkMode}}' chronokey-dev-primary-1)" = host ] || { echo "primary not on host network"; exit 1; }
docker update --cpuset-cpus 0-1 chronokey-dev-primary-1 >/dev/null
docker update --cpuset-cpus 2-5 chronokey-dev-shadow-1 chronokey-dev-scratch-1 >/dev/null
docker rm -f il-replica >/dev/null 2>&1 || true
go build -o $W/ck ./cmd/chronokey
bench() { docker run --rm --network host --cpuset-cpus 6-7 valkey/valkey:8.1 valkey-benchmark -h 127.0.0.1 -p 6379 -t set,incr,lpush,hset -n $N -d $D -c 50 -r 100000 --csv 2>/dev/null | tail -n +2; }
start() { case $1 in
  alone) ;;
  replica) docker run -d --rm --name il-replica --network host --cpuset-cpus 2-5 valkey/valkey:8.1 valkey-server --port 6399 --bind 127.0.0.1 --save "" --appendonly no --replicaof 127.0.0.1 6379 --masteruser chronokey --masterauth "$CHRONOKEY_REPL_PASSWORD" >/dev/null
    for i in $(seq 100); do docker exec il-replica valkey-cli -p 6399 INFO replication | grep -q master_link_status:up && return; sleep 0.2; done; echo "replica never synced"; exit 1 ;;
  chronokey) rm -rf $W/data; taskset -c 2-5 $W/ck serve -data $W/data -listen 127.0.0.1:0 2>$W/serve.log &
    echo $! > $W/serve.pid
    for i in $(seq 150); do grep -q "synced with primary" $W/serve.log && { sleep 1; return; }; kill -0 $(cat $W/serve.pid) || { tail -2 $W/serve.log; exit 1; }; sleep 0.2; done; echo "chronokey never synced"; exit 1 ;;
  esac; }
stop() { case $1 in
  replica) docker stop il-replica >/dev/null ;;
  chronokey) kill -INT $(cat $W/serve.pid); while kill -0 $(cat $W/serve.pid) 2>/dev/null; do sleep 0.2; done ;;
  *) ;; esac; }
orders=("alone replica chronokey" "chronokey alone replica" "replica chronokey alone")
for r in $(seq $ROUNDS); do
  order=${orders[$(( (r-1) % 3 ))]}
  echo "round $r: $order" >&2
  for m in $order; do
    $CLI FLUSHALL >/dev/null
    start $m; bench > $W/$m.$r.csv
    [ $m = chronokey ] && echo "  chronokey errors: $(grep -c level=ERROR $W/serve.log || true), syncs: $(grep -c "synced with primary" $W/serve.log), store $(du -sh $W/data | cut -f1), disk free $(df -h --output=avail / | tail -1)" >&2
    stop $m
  done
done
median() { sort -n | awk '{a[NR]=$1} END {print a[int((NR+1)/2)]}'; }
echo "Value size: $D bytes, $N requests per command, $ROUNDS rounds (INCR ignores the size)."
echo
echo "| Command | Alone (ops/s) | + plain replica | + Chronokey | p99 alone / replica / Chronokey (ms) |"
echo "|---|---|---|---|---|"
declare -A rps p99
for t in SET INCR LPUSH HSET; do
  for m in alone replica chronokey; do
    rps[$m]=$(grep -h "^\"$t\"" $W/$m.*.csv | cut -d, -f2 | tr -d '"' | median)
    p99[$m]=$(grep -h "^\"$t\"" $W/$m.*.csv | cut -d, -f7 | tr -d '"' | median)
  done
  a=${rps[alone]}; b=${rps[replica]}; c=${rps[chronokey]}
  printf "| %s | %.0f | %.0f (%+.1f%%) | %.0f (%+.1f%%) | %s / %s / %s |\n" $t $a $b $(echo "($b-$a)*100/$a" | bc -l) $c $(echo "($c-$a)*100/$a" | bc -l) ${p99[alone]} ${p99[replica]} ${p99[chronokey]}
done
echo
echo "Per-round throughput (ops/s, all 4 commands summed), to show the spread:"
for m in alone replica chronokey; do printf "%-10s" $m; for r in $(seq $ROUNDS); do awk -F, '{gsub(/"/,"",$2); s+=$2} END {printf " %.0f", s}' $W/$m.$r.csv; done; echo; done
