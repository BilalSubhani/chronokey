import { useEffect, useRef, useState, useDeferredValue } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { api, type FeedChange } from "./api";
import { href } from "./router";
import { timeMs, dateTime } from "./format";

// Filter is the pattern and database inputs shared by both feeds.
function Filter({ match, setMatch, db, setDb, children }: {
  match: string; setMatch: (s: string) => void; db: string; setDb: (s: string) => void; children?: React.ReactNode;
}) {
  return (
    <div className="feed-filter">
      <label className="small muted">
        Key pattern
        <input className="input mono" type="search" placeholder="*" value={match} spellCheck={false}
          autoComplete="off" onChange={(e) => setMatch(e.target.value)} />
      </label>
      <label className="small muted">
        Database
        <input className="input" type="number" min={0} max={15} placeholder="all" value={db}
          onChange={(e) => setDb(e.target.value)} style={{ width: "5.5rem" }} />
      </label>
      {children}
    </div>
  );
}

function Rows({ changes, fresh }: { changes: FeedChange[]; fresh?: number }) {
  return (
    <ol className="feed" reversed>
      {changes.map((c) => (
        <li key={c.position} className={fresh !== undefined && c.position > fresh ? "feed-new" : undefined}>
          <time className="mono" dateTime={c.time} title={dateTime(c.time)}>{timeMs(c.time)}</time>
          <span className="moment-cmd">{c.cmd}</span>
          <span className="feed-keys">
            {c.keys.map((k) => (
              <a key={k} className="mono" href={href("keys", k, { db: c.db, pos: c.position })}>{k}</a>
            ))}
          </span>
          <span className="small muted">
            {c.db !== 0 && `db ${c.db}`}
            {c.txn_id ? `${c.db !== 0 ? ", " : ""}in a transaction` : ""}
          </span>
        </li>
      ))}
    </ol>
  );
}

// ChangesView lists recorded changes, newest first.
export function ChangesView() {
  const [match, setMatch] = useState("");
  const [db, setDb] = useState("");
  const pattern = useDeferredValue(match.trim() || "*");
  const q = useInfiniteQuery({
    queryKey: ["changes", pattern, db],
    queryFn: ({ pageParam }) =>
      api.changes({ match: pattern, db: db === "" ? undefined : Number(db), before: pageParam, limit: 200 }),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next,
  });
  const changes = q.data?.pages.flatMap((p) => p.changes) ?? [];
  return (
    <section className="page" aria-labelledby="changes-h">
      <div className="page-head">
        <h1 id="changes-h">Changes</h1>
        <p className="muted small">Everything recorded, newest first. Pick a key to see it at that moment.</p>
      </div>
      <Filter match={match} setMatch={setMatch} db={db} setDb={setDb}>
        <button className="button" onClick={() => q.refetch()}>Refresh</button>
      </Filter>
      {q.error && <p className="error">{q.error.message}</p>}
      <Rows changes={changes} />
      {q.isSuccess && changes.length === 0 && !q.hasNextPage && (
        <p className="muted">No change to a key matching <code>{pattern}</code> has been recorded.</p>
      )}
      {q.hasNextPage && (
        <button className="button" onClick={() => q.fetchNextPage()} disabled={q.isFetchingNextPage}>
          {changes.length ? "Show older changes" : "Keep searching"}
        </button>
      )}
    </section>
  );
}

const keep = 500;

// Most new rows per quarter second that still get highlighted.
const calmBatch = 10;

// LiveView follows new changes as they're recorded.
export function LiveView() {
  const [match, setMatch] = useState("");
  const [db, setDb] = useState("");
  const pattern = useDeferredValue(match.trim() || "*");
  const [paused, setPaused] = useState(false);
  const [changes, setChanges] = useState<FeedChange[]>([]);
  const [state, setState] = useState<"connecting" | "open" | "error">("connecting");
  const [rate, setRate] = useState(0);
  const pending = useRef<FeedChange[]>([]);
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const seenAt = useRef(0);

  useEffect(() => {
    setChanges([]);
    pending.current = [];
    const es = new EventSource(api.streamURL({ match: pattern, db: db === "" ? undefined : Number(db) }));
    let count = 0;
    es.onopen = () => setState("open");
    es.onerror = () => setState(es.readyState === EventSource.CLOSED ? "error" : "connecting");
    es.addEventListener("change", (e) => {
      pending.current.push(JSON.parse((e as MessageEvent).data));
      count++;
    });
    // Render at most a few times a second, however fast changes arrive.
    const flush = setInterval(() => {
      if (pausedRef.current || pending.current.length === 0) return;
      const batch = pending.current.reverse();
      pending.current = [];
      setChanges((cur) => {
        // Highlight arrivals only while they can be told apart: at hundreds
        // a second every row would be lit all the time.
        seenAt.current = batch.length > calmBatch ? Infinity : (cur[0]?.position ?? 0);
        return [...batch, ...cur].slice(0, keep);
      });
    }, 250);
    const rater = setInterval(() => {
      setRate(count);
      count = 0;
    }, 1000);
    return () => {
      es.close();
      clearInterval(flush);
      clearInterval(rater);
    };
  }, [pattern, db]);

  return (
    <section className="page" aria-labelledby="live-h">
      <div className="page-head">
        <h1 id="live-h">Live</h1>
        <p className="muted small" role="status">
          {state === "open" ? `Following new changes, ${rate} per second` : state === "connecting" ? "Connecting…" : "Disconnected. Reload to try again."}
        </p>
      </div>
      <Filter match={match} setMatch={setMatch} db={db} setDb={setDb}>
        <button className="button" aria-pressed={paused} onClick={() => setPaused(!paused)}>
          {paused ? `Resume (${pending.current.length} waiting)` : "Pause"}
        </button>
      </Filter>
      {changes.length === 0 && state === "open" && (
        <p className="muted">Waiting for the next change to a key matching <code>{pattern}</code>.</p>
      )}
      <Rows changes={changes} fresh={seenAt.current} />
      {changes.length === keep && <p className="muted small">Showing the latest {keep}. Older ones are under Changes.</p>}
    </section>
  );
}
