import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import { href, replace, useRoute } from "./router";
import { dateTime, duration, timeMs } from "./format";
import { Tape } from "./Tape";
import { ValueView } from "./ValueView";
import { RestoreDialog, useRestoreEnabled } from "./Restore";

export function KeyDetail({ db, name }: { db: number; name: string }) {
  const route = useRoute();
  // The window of changes is fixed when the page opens: around the
  // position in the link, or the latest ones.
  const [anchor] = useState(() => {
    const p = route.params.get("pos");
    return p === null ? undefined : Number(p);
  });
  const history = useQuery({
    queryKey: ["history", db, name, anchor],
    queryFn: () => api.history(db, name, anchor),
  });
  const changes = history.data?.changes ?? [];

  const wanted = Number(route.params.get("pos"));
  let index = changes.findIndex((c) => c.position === wanted);
  if (index < 0) index = changes.length - 1;
  const c = changes[index];

  // Values are immutable for a position, so cache them forever.
  const value = useQuery({
    queryKey: ["at", db, name, c?.unit_end],
    queryFn: () => api.at(db, name, c!.unit_end),
    enabled: !!c,
    staleTime: Infinity,
  });
  const beforePos = index > 0 ? changes[index - 1].unit_end : c ? c.position - 1 : 0;
  const before = useQuery({
    queryKey: ["at", db, name, beforePos],
    queryFn: () => api.at(db, name, beforePos),
    enabled: !!c,
    staleTime: Infinity,
  });

  const restoreEnabled = useRestoreEnabled();
  const [restoring, setRestoring] = useState(false);
  const select = (i: number) => replace(href("keys", name, { db, pos: changes[i].position }));

  if (history.error) return <section className="empty error">{history.error.message}</section>;
  if (!c) return <section className="empty muted">{history.isPending ? "Loading history…" : "No changes recorded."}</section>;

  const first = changes[0], last = changes[changes.length - 1];
  return (
    <section className="detail" aria-labelledby="key-name">
      <a className="back" href={href("keys", undefined, { db })}>
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M10 3 5 8l5 5" /></svg>
        All keys
      </a>
      <div className="detail-head">
        <h1 id="key-name">{name}</h1>
        <p>
          {changes.length} {changes.length === 1 ? "change" : "changes"} over{" "}
          {duration(new Date(last.time).getTime() - new Date(first.time).getTime())} in database {db}
          {changes.length >= 1000 && (anchor === undefined ? " (the latest 1,000)" : " (1,000 around the linked moment)")}
        </p>
      </div>

      <Tape changes={changes} index={index} onChange={select} />

      <div className="moment">
        <span className="moment-time" title={dateTime(c.time)}>{timeMs(c.time)}</span>
        <span className="chip">{c.cmd}</span>
        <span className="moment-of">
          Change {index + 1} of {changes.length}
          {!c.replayable && ", read other keys, so the value comes from a snapshot"}
        </span>
        <div className="stepper">
          <button className="button" onClick={() => select(index - 1)} disabled={index === 0} aria-label="Previous change">
            <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M10 3 5 8l5 5" /></svg>
            Previous
          </button>
          <button className="button" onClick={() => select(index + 1)} disabled={index === changes.length - 1} aria-label="Next change">
            Next
            <svg viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="m6 3 5 5-5 5" /></svg>
          </button>
          {restoreEnabled && (
            <button className="button restore" onClick={() => setRestoring(true)}>Restore to this moment…</button>
          )}
        </div>
      </div>

      {value.error ? (
        <p className="error">Can't rebuild this value: {value.error.message}</p>
      ) : value.data ? (
        <ValueView value={value.data.value} before={before.data?.value} />
      ) : (
        <p className="note">Rebuilding the value…</p>
      )}
      {restoring && <RestoreDialog db={db} keyName={name} pos={c.unit_end} onClose={() => setRestoring(false)} />}
    </section>
  );
}
