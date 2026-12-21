#!/usr/bin/env bash
# Smoke test for a running Chronokey: every read endpoint answers, a value
# rebuilds, the live stream sends a change, and the UI loads.
#
#   bench/smoke.sh https://demo.example.com          # public demo
#   CHRONOKEY_API_TOKEN=... bench/smoke.sh http://127.0.0.1:7379
#
# Exits non-zero on the first failure.
set -euo pipefail
BASE=${1:?usage: smoke.sh base-url}
AUTH=()
[ -n "${CHRONOKEY_API_TOKEN:-}" ] && AUTH=(-H "Authorization: Bearer $CHRONOKEY_API_TOKEN")
pass() { printf '  ok    %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1" >&2; exit 1; }
get() { curl -fsS --max-time 15 "${AUTH[@]}" "$BASE$1"; }
json() { python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"; }

echo "smoke test: $BASE"
[ "$(get /api/health | json 'd["status"]')" = ok ] && pass health || fail health
get /api/session >/dev/null && pass session || fail "session (no token for a non-public server?)"

key=$(get "/api/keys?limit=50" | json 'd["keys"][len(d["keys"])//2]["key"] if d["keys"] else ""')
[ -n "$key" ] && pass "keys ($key)" || fail "keys: nothing recorded yet"
enc=$(python3 -c "import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1], safe=''))" "$key")

n=$(get "/api/keys/$enc/history?limit=100" | json 'len(d["changes"])')
[ "$n" -gt 0 ] && pass "history ($n changes)" || fail history
# Ask for the value at the key's last change, not "now": after a restart the
# history has a gap, and Chronokey won't rebuild a value across it until the
# key changes again.
at=$(get "/api/keys?limit=50" | json 'd["keys"][len(d["keys"])//2]["last_time"]')
r=$(get "/api/keys/$enc/at?t=$(python3 -c "import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))" "$at")" | json '"exists" if d["value"]["exists"] else "deleted"') \
  && pass "value at its last change ($r)" || fail "value at a moment"
get "/api/changes?limit=20" | json 'len(d["changes"])' >/dev/null && pass changes || fail changes
get "/api/heatmap" >/dev/null && pass heatmap || fail heatmap
get /api/status >/dev/null && pass status || fail status

ev=$(curl -sN --max-time 5 "${AUTH[@]}" "$BASE/api/stream" | grep -m1 '^event: change' || true)
[ -n "$ev" ] && pass "live stream" || fail "live stream: no change within 5 s"

html=$(curl -fsS --max-time 15 "$BASE/")
echo "$html" | grep -q '<div id="root">' && pass "UI page" || fail "UI page"
asset=$(echo "$html" | grep -o '/assets/[^"]*\.js' | head -1)
curl -fsS --max-time 15 -o /dev/null "$BASE$asset" && pass "UI script" || fail "UI script $asset"
echo "all good"
