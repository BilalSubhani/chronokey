#!/usr/bin/env bash
# Runs the browser tests against a real chronokey and the dev servers:
# builds the UI and binary, starts "chronokey serve", records known
# changes, then runs Playwright in its Docker image (browsers included).
#
# Usage: web/e2e/run.sh [output dir for screenshots and traces]
set -euo pipefail
cd "$(dirname "$0")/../.."

OUT=$(realpath -m "${1:-web/test-results}")
mkdir -p "$OUT"
set -a; . dev/.env; set +a
CLI="docker compose -f dev/compose.yaml exec -T primary valkey-cli"
WORK=$(mktemp -d)
PORT=7391
SERVE_PID=
WRITER_PID=
trap '[ -n "$WRITER_PID" ] && kill $WRITER_PID 2>/dev/null; [ -n "$SERVE_PID" ] && kill $SERVE_PID 2>/dev/null; rm -rf "$WORK"' EXIT

(cd web && pnpm install --frozen-lockfile --silent && pnpm build >/dev/null)
go build -o "$WORK/chronokey" ./cmd/chronokey

# Start from nothing, before recording, so the deletes aren't in history.
$CLI DEL session:8812 user:42:profile leaderboard live:tick cart:e2e pat:a pat:b pat:c >/dev/null

"$WORK/chronokey" serve -restore -data "$WORK/data" -listen 127.0.0.1:$PORT 2>"$WORK/serve.log" &
SERVE_PID=$!
until grep -q "synced with primary" "$WORK/serve.log"; do
  kill -0 $SERVE_PID 2>/dev/null || { cat "$WORK/serve.log" >&2; exit 1; }
  sleep 0.2
done

# Known history. Pauses keep the changes apart on the tape.
$CLI HSET session:8812 user ada cart 3 theme dark >/dev/null; sleep 0.3
$CLI HINCRBY session:8812 cart 1 >/dev/null; sleep 0.5
$CLI HSET session:8812 theme light last_seen 1765630000 >/dev/null; sleep 0.2
$CLI HDEL session:8812 cart >/dev/null; sleep 0.8
$CLI PEXPIRE session:8812 3600000 >/dev/null
$CLI SET user:42:profile '{"name":"Ada","plan":"free","seats":1}' >/dev/null; sleep 0.3
$CLI SET user:42:profile '{"name":"Ada","plan":"team","seats":5}' >/dev/null
$CLI ZADD leaderboard 120 ada 90 linus >/dev/null; $CLI ZINCRBY leaderboard 50 linus >/dev/null
# For restore: one key, and a pattern with a moment between two states.
$CLI SET cart:e2e '{"items":1}' >/dev/null; sleep 0.3
$CLI SET cart:e2e '{"items":7}' >/dev/null
$CLI SET pat:a 1 >/dev/null; $CLI SET pat:b 1 >/dev/null; sleep 1.5
RESTORE_AT=$(date +%Y-%m-%dT%H:%M:%S); sleep 1.5
$CLI SET pat:a 2 >/dev/null; $CLI DEL pat:b >/dev/null; $CLI SET pat:c 3 >/dev/null
sleep 1

# A steady trickle for the live view, stopped on exit.
(while :; do $CLI INCR live:tick >/dev/null; sleep 0.3; done) &
WRITER_PID=$!

V=$(cd web && node -p 'require("@playwright/test/package.json").version')
docker run --rm --network host --ipc host -u "$(id -u):$(id -g)" -e HOME=/tmp \
  -v "$PWD/web:/web" -v "$OUT:/out" -w /web \
  -e CHRONOKEY_UI_URL=http://127.0.0.1:$PORT -e CHRONOKEY_API_TOKEN="$(cat "$WORK/data/api-token")" \
  -e CHRONOKEY_E2E_OUT=/out -e CHRONOKEY_RESTORE_TOKEN="$(cat "$WORK/data/restore-token")" \
  -e CHRONOKEY_E2E_RESTORE_AT="$RESTORE_AT" -e TZ="$(date +%Z)" \
  "mcr.microsoft.com/playwright:v$V-noble" npx playwright test --reporter=line
