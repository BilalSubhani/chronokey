import { useDeferredValue, useEffect, useState } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { api } from "./api";
import { href, useRoute } from "./router";
import { ago } from "./format";
import { KeyDetail } from "./KeyDetail";
import { RestoreDialog, useRestoreEnabled } from "./Restore";
import { Select, databases } from "./Select";

export function KeysView() {
  const route = useRoute();
  const db = Number(route.params.get("db") ?? 0);
  const [match, setMatch] = useState(route.params.get("match") ?? "");
  const pattern = useDeferredValue(match.trim() || "*");

  const keys = useInfiniteQuery({
    queryKey: ["keys", db, pattern],
    queryFn: ({ pageParam }) => api.keys({ db, match: pattern, after: pageParam, limit: 200 }),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => (last.more ? last.next : undefined),
  });
  const list = keys.data?.pages.flatMap((p) => p.keys) ?? [];
  const busiest = useBusiest(db, route.arg === undefined);
  const session = useQuery({ queryKey: ["session"], queryFn: api.session, retry: false });

  // On the public demo, a visitor's first look opens the busiest key, so
  // they land on a full timeline instead of an empty page. Once per visit,
  // so going back to the list doesn't bounce them again.
  const top = busiest.data?.[0];
  useEffect(() => {
    if (!session.data?.public || route.arg !== undefined || !top) return;
    if (sessionStorage.getItem("ck-demo-opened")) return;
    sessionStorage.setItem("ck-demo-opened", "1");
    location.replace(href("keys", top.key, { db }));
  }, [session.data?.public, route.arg, top, db]);

  const restoreEnabled = useRestoreEnabled();
  const [restoring, setRestoring] = useState(false);

  return (
    <div className={route.arg !== undefined ? "keys has-key" : "keys"}>
      <aside className="rail" aria-label="Keys">
        <div className="rail-search">
          <div className="field">
            <label htmlFor="match" className="field-label">Find keys (patterns like <code>session:*</code>)</label>
            <input
              id="match" className="input mono" type="search" placeholder="*" value={match}
              onChange={(e) => setMatch(e.target.value)} spellCheck={false} autoComplete="off"
            />
          </div>
          <Select
            label="Database" hideLabel value={String(db)} options={databases}
            onChange={(v) => (location.hash = href("keys", undefined, { db: v }))}
          />
          {keys.isSuccess && (
            <span className="rail-count" aria-live="polite">
              {list.length}{keys.hasNextPage ? "+" : ""} {list.length === 1 ? "key" : "keys"}
            </span>
          )}
          {restoreEnabled && list.length > 0 && (
            <button className="button small" style={{ justifySelf: "start" }} onClick={() => setRestoring(true)}>
              Restore matching keys…
            </button>
          )}
        </div>
        {restoring && <RestoreDialog db={db} match={pattern} onClose={() => setRestoring(false)} />}
        <ul className="rail-list">
          {list.map((k) => (
            <li key={k.key}>
              <a href={href("keys", k.key, { db })} aria-current={route.arg === k.key ? "true" : undefined}>
                <span className="rail-key">{k.key}</span>
                <span className="rail-meta"><b>{k.last_cmd}</b> {ago(k.last_time)}</span>
              </a>
            </li>
          ))}
          {keys.isSuccess && list.length === 0 && !keys.hasNextPage && (
            <li className="rail-note">
              No key matching <code>{pattern}</code> has changed since recording started.
            </li>
          )}
          {keys.hasNextPage && (
            <li className="rail-more">
              <button className="button small" onClick={() => keys.fetchNextPage()} disabled={keys.isFetchingNextPage}>
                {list.length ? "Show more keys" : "Keep searching"}
              </button>
            </li>
          )}
          {keys.error && <li className="rail-note error">{keys.error.message}</li>}
        </ul>
      </aside>
      {route.arg !== undefined ? (
        <KeyDetail key={`${db}/${route.arg}`} db={db} name={route.arg} />
      ) : (
        <section className="empty key-empty">
          <h2>Pick a key to see its history</h2>
          <p>
            Every change Chronokey recorded shows up on a timeline. Drag along it, or use the arrow keys,
            to see the value at that moment and what the change did.
          </p>
          {!match.trim() && busiest.data && busiest.data.length > 0 && (
            <>
              <h3 className="busiest-title" id="busiest-title">Busiest in the last hour</h3>
              <ul className="busiest" aria-labelledby="busiest-title">
                {busiest.data.map((k) => (
                  <li key={k.key}>
                    <a href={href("keys", k.key, { db })}>
                      <span className="mono">{k.key}</span>
                      <span className="muted">{k.total.toLocaleString()} {k.total === 1 ? "change" : "changes"}</span>
                    </a>
                  </li>
                ))}
              </ul>
            </>
          )}
        </section>
      )}
    </div>
  );
}

// The five keys that changed most in the last hour. The window is rounded to
// the minute so visitors share the server's cached answer, and split into
// minute buckets because the server aligns buckets to their own size (one
// hour-long bucket would start at the top of the hour and miss the latest
// minutes).
function useBusiest(db: number, enabled: boolean) {
  // Rounded up to the next minute: one query key per minute, and writes
  // from the current minute still count (rounding down hid them, so a
  // fresh instance showed an empty list for up to a minute).
  const to = new Date(Math.ceil(Date.now() / 60_000) * 60_000);
  const from = new Date(to.getTime() - 3_600_000);
  return useQuery({
    queryKey: ["busiest", db, to.toISOString()],
    queryFn: () => api.heatmap({ db, from: from.toISOString(), to: to.toISOString(), buckets: 60, top: 5 }),
    select: (h) => h.keys.filter((k) => k.total > 0),
    enabled,
    staleTime: 60_000,
  });
}
