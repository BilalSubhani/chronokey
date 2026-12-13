import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import { href, replace, useRoute } from "./router";
import { dateTime, duration, timeMs } from "./format";
import { Tape } from "./Tape";
import { ValueView } from "./ValueView";

export function KeyDetail({ db, name }: { db: number; name: string }) {
  const route = useRoute();
  const history = useQuery({ queryKey: ["history", db, name], queryFn: () => api.history(db, name) });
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

  const select = (i: number) => replace(href("keys", name, { db, pos: changes[i].position }));

  if (history.error) return <section className="empty error">{history.error.message}</section>;
  if (!c) return <section className="empty muted">{history.isPending ? "Loading history…" : "No changes recorded."}</section>;

  const first = changes[0], last = changes[changes.length - 1];
  return (
    <section className="detail" aria-labelledby="key-name">
      <div className="detail-head">
        <h1 id="key-name">{name}</h1>
        <span className="muted small">
          {changes.length} {changes.length === 1 ? "change" : "changes"} over{" "}
          {duration(new Date(last.time).getTime() - new Date(first.time).getTime())}, database {db}
          {changes.length >= 1000 && " (showing the first 1,000)"}
        </span>
      </div>

      <Tape changes={changes} index={index} onChange={select} />

      <div className="moment">
        <span className="moment-time" title={dateTime(c.time)}>{timeMs(c.time)}</span>
        <span className="moment-cmd">{c.cmd}</span>
        <span className="muted small">
          Change {index + 1} of {changes.length}
          {!c.replayable && ", read other keys, so the value comes from a snapshot"}
        </span>
        <div className="stepper">
          <button className="button" onClick={() => select(index - 1)} disabled={index === 0}>Previous change</button>
          <button className="button" onClick={() => select(index + 1)} disabled={index === changes.length - 1}>Next change</button>
        </div>
      </div>

      {value.error ? (
        <p className="error">Can't rebuild this value: {value.error.message}</p>
      ) : value.data ? (
        <ValueView value={value.data.value} before={before.data?.value} />
      ) : (
        <p className="muted">Rebuilding the value…</p>
      )}
    </section>
  );
}
