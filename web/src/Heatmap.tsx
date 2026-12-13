import { useDeferredValue, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { api } from "./api";
import { href } from "./router";
import { duration, timeMs } from "./format";

const ranges = [
  { label: "15 minutes", ms: 15 * 60_000 },
  { label: "1 hour", ms: 3_600_000 },
  { label: "6 hours", ms: 6 * 3_600_000 },
  { label: "24 hours", ms: 24 * 3_600_000 },
];
const buckets = 60;

// shade maps a count to a colour strength. Log scale: one hot key
// shouldn't wash out everything else.
const shade = (n: number, max: number) => (n === 0 ? 0 : Math.round(12 + 88 * (Math.log1p(n) / Math.log1p(max))));

export function HeatmapView() {
  const [range, setRange] = useState(1);
  const [match, setMatch] = useState("");
  const pattern = useDeferredValue(match.trim() || "*");
  const q = useQuery({
    queryKey: ["heatmap", range, pattern],
    queryFn: () => {
      const to = new Date();
      const from = new Date(to.getTime() - ranges[range].ms);
      return api.heatmap({ match: pattern, from: from.toISOString(), to: to.toISOString(), buckets, top: 25 });
    },
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });
  const h = q.data;
  const max = Math.max(1, ...(h?.keys.flatMap((k) => k.counts) ?? []));
  const allMax = Math.max(1, ...(h?.all ?? []));
  const t0 = h ? new Date(h.from).getTime() : 0;

  return (
    <section className="page" aria-labelledby="heat-h">
      <div className="page-head">
        <h1 id="heat-h">Hot keys</h1>
        <p className="muted small">
          The keys that changed most, and when. Each column is {h ? duration(h.bucket_ms) : "…"}; darker means more changes.
        </p>
      </div>
      <div className="feed-filter">
        <label className="small muted">
          Key pattern
          <input className="input mono" type="search" placeholder="*" value={match} spellCheck={false}
            autoComplete="off" onChange={(e) => setMatch(e.target.value)} />
        </label>
        <div className="segmented" role="radiogroup" aria-label="Time range">
          {ranges.map((r, i) => (
            <button key={r.label} role="radio" aria-checked={i === range} className="button" onClick={() => setRange(i)}>
              Last {r.label}
            </button>
          ))}
        </div>
      </div>
      {q.error && <p className="error">{q.error.message}</p>}
      {h && h.keys.length === 0 && <p className="muted">No key matching <code>{pattern}</code> changed in the last {ranges[range].label}.</p>}
      {h && h.keys.length > 0 && (
        <div className="heat" style={{ "--cols": buckets } as React.CSSProperties}>
          <div className="heat-row heat-all">
            <span className="heat-key muted small">All keys</span>
            <span className="heat-cells" role="img" aria-label={`All matching keys: ${h.all.reduce((a, b) => a + b, 0)} changes`}>
              {h.all.map((n, i) => (
                <span key={i} className="heat-bar" style={{ height: `${(n / allMax) * 100}%` }}
                  title={`${timeMs(t0 + i * h.bucket_ms)}: ${n} changes`} />
              ))}
            </span>
            <span className="heat-total small muted">{h.all.reduce((a, b) => a + b, 0)}</span>
          </div>
          {h.keys.map((k) => (
            <div className="heat-row" key={`${k.db}/${k.key}`}>
              <a className="heat-key mono" href={href("keys", k.key, { db: k.db })}>
                {k.key}{k.db !== 0 && <span className="muted"> db {k.db}</span>}
              </a>
              <span className="heat-cells" role="img"
                aria-label={`${k.key}: ${k.total} changes, most at ${timeMs(t0 + k.counts.indexOf(Math.max(...k.counts)) * h.bucket_ms)}`}>
                {k.counts.map((n, i) => (
                  <span key={i} className="heat-cell" style={{ "--s": `${shade(n, max)}%` } as React.CSSProperties}
                    title={`${timeMs(t0 + i * h.bucket_ms)}: ${n} changes`} />
                ))}
              </span>
              <span className="heat-total small">{k.total}</span>
            </div>
          ))}
          <div className="heat-row heat-axis small muted" aria-hidden="true">
            <span />
            <span className="heat-axis-labels"><span>{timeMs(h.from)}</span><span>{timeMs(h.to)}</span></span>
            <span />
          </div>
        </div>
      )}
      {h && (
        <p className="muted small">
          {h.distinct_keys} {h.distinct_keys === 1 ? "key" : "keys"} changed in this range
          {h.truncated && ". Only the most recent million changes were counted; narrow the range or the pattern for exact numbers"}.
        </p>
      )}
    </section>
  );
}
