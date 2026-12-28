// Load test: simulated visitors browsing the UI's API the way a person
// does: list keys, open one, scrub its timeline, look at changes and the
// heatmap. Run with k6 (in Docker, no install):
//
//   docker run --rm --network host -v "$PWD/bench/load:/load" \
//     -e BASE=http://127.0.0.1:7379 -e TOKEN=... -e VUS=100 \
//     grafana/k6 run /load/visitors.js
//
// TOKEN is not needed for a -public server. Aim it at Chronokey directly,
// not through Caddy: the proxy's per-IP rate limit would turn one load
// generator away.
import http from "k6/http";
import { check, sleep } from "k6";
import { Trend } from "k6/metrics";

const BASE = __ENV.BASE || "http://127.0.0.1:7379";
const VUS = Number(__ENV.VUS || 100);
const HOLD = __ENV.HOLD || "2m";
const params = __ENV.TOKEN ? { headers: { Authorization: `Bearer ${__ENV.TOKEN}` } } : {};

const rebuild = new Trend("rebuild_ms", true);

export const options = {
  stages: [
    { duration: "30s", target: VUS },
    { duration: HOLD, target: VUS },
    { duration: "15s", target: 0 },
  ],
  thresholds: {
    http_req_failed: ["rate<0.01"],
    "http_req_duration{kind:read}": ["p(95)<500"],
    rebuild_ms: ["p(95)<1000"],
  },
  summaryTrendStats: ["med", "p(95)", "p(99)", "max"],
};

function get(path, kind) {
  const r = http.get(BASE + path, Object.assign({ tags: { kind, name: path.split("?")[0].replace(/keys\/[^/]+/, "keys/{key}") } }, params));
  check(r, { "status 200": (x) => x.status === 200 });
  return r;
}

export default function () {
  get("/", "page");
  get("/api/session", "read");
  const keys = get("/api/keys?limit=100", "read").json("keys") || [];
  sleep(1 + Math.random() * 2);
  if (keys.length > 0) {
    const key = encodeURIComponent(keys[Math.floor(Math.random() * keys.length)].key);
    const changes = get(`/api/keys/${key}/history?limit=200`, "read").json("changes") || [];
    // Scrub the timeline: a few moments, a little apart.
    for (let i = 0; i < 5 && changes.length > 0; i++) {
      const c = changes[Math.floor(Math.random() * changes.length)];
      const r = get(`/api/keys/${key}/at?pos=${c.unit_end}`, "rebuild");
      rebuild.add(r.timings.duration);
      sleep(0.3 + Math.random() * 0.7);
    }
  }
  get("/api/changes?limit=100", "read");
  sleep(1 + Math.random() * 2);
  // Like the UI: the last hour, with the visitor's own "now".
  const to = new Date(), from = new Date(to - 3600e3);
  get(`/api/heatmap?from=${from.toISOString()}&to=${to.toISOString()}&buckets=60&top=25`, "read");
  sleep(2 + Math.random() * 3);
}
