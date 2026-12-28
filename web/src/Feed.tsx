import { useEffect, useRef, useState, useDeferredValue } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { api, type FeedChange } from "./api";
import { href } from "./router";
import { timeMs, dateTime } from "./format";
import { Select, databases } from "./Select";

const anyDatabase = [{ value: "", label: "All databases" }, ...databases];

// Filter is the pattern and database inputs shared by both feeds.
function Filter({ match, setMatch, db, setDb, children }: {
  match: string; setMatch: (s: string) => void; db: string; setDb: (s: string) => void; children?: React.ReactNode;
}) {
  return (
    <div className="toolbar">
      <div className="field field-search">
        <label htmlFor="feed-match" className="field-label">Key pattern</label>
        <input id="feed-match" className="input mono" type="search" placeholder="*" value={match} spellCheck={false}
          autoComplete="off" onChange={(e) => setMatch(e.target.value)} />
      </div>
      <div className="field-db">
        <Select label="Database" value={db} options={anyDatabase} onChange={setDb} />
      </div>
      {children && <div className="toolbar-end">{children}</div>}
    </div>
  );
}

function Rows({ changes, fresh }: { changes: FeedChange[]; fresh?: number }) {
  return (
    <ol className="feed" reversed>
      {changes.map((c) => (
        <li key={c.position} className={fresh !== undefined && c.position > fresh ? "feed-new" : undefined}>
          <time className="mono" dateTime={c.time} title={dateTime(c.time)}>{timeMs(c.time)}</time>
          <span className="chip">{c.cmd}</span>
          <span className="feed-keys">
            {c.keys.map((k) => (
              <a key={k} className="mono" href={href("keys", k, { db: c.db, pos: c.position })}>{k}</a>
            ))}
          </span>
          <span className="feed-extra">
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
        <p>Everything recorded, newest first. Pick a key to see it at that moment.</p>
      </div>
      <Filter match={match} setMatch={setMatch} db={db} setDb={setDb}>
        <button className="button" onClick={() => q.refetch()} disabled={q.isFetching}>
          {q.isFetching && !q.isFetchingNextPage ? "Refreshing…" : "Refresh"}
        </button>
      </Filter>
      {q.error && <p className="error">{q.error.message}</p>}
      <Rows changes={changes} />
      {q.isSuccess && changes.length === 0 && !q.hasNextPage && (
        <p className="note">No change to a key matching <code>{pattern}</code> has been recorded.</p>
      )}
      {q.hasNextPage && (
        <button className="button" style={{ justifySelf: "start" }} onClick={() => q.fetchNextPage()} disabled={q.isFetchingNextPage}>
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
        <p>Changes as they're recorded, newest first.</p>
      </div>
      <Filter match={match} setMatch={setMatch} db={db} setDb={setDb}>
        <span className="status" data-state={state} role="status">
          {state === "open" ? `Following new changes, ${rate}/s` : state === "connecting" ? "Connecting…" : "Disconnected. Reload to try again."}
        </span>
        <button className="button" aria-pressed={paused} onClick={() => setPaused(!paused)}>
          {paused ? `Resume (${pending.current.length} waiting)` : "Pause"}
        </button>
      </Filter>
      {changes.length === 0 && state === "open" && (
        <p className="note">Waiting for the next change to a key matching <code>{pattern}</code>.</p>
      )}
      <Rows changes={changes} fresh={seenAt.current} />
      {changes.length === keep && <p className="note">Showing the latest {keep}. Older ones are under <a href={href("changes")}>Changes</a>.</p>}
    </section>
  );
}
