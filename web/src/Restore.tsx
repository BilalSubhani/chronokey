import { useEffect, useId, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError, type Plan, type PlanItem } from "./api";
import { dateTime, timeMs } from "./format";
import { ValueView } from "./ValueView";

// useRestoreEnabled says whether the server runs with -restore.
export function useRestoreEnabled() {
  const q = useQuery({ queryKey: ["restore-status"], queryFn: api.restoreStatus, staleTime: 60_000 });
  return q.data?.enabled ?? false;
}

const verb = { restore: "Restore", delete: "Delete", none: "No change", skip: "Can't restore" };

// localInput formats a time for <input type="datetime-local">.
function localInput(d: Date) {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

// RestoreDialog previews a restore and applies it with the restore token.
// With pos it restores one key to that position; without it, it asks for
// a moment first (for a pattern).
export function RestoreDialog({ db, keyName, match, pos, onClose }: {
  db: number;
  keyName?: string;
  match?: string;
  pos?: number;
  onClose: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const qc = useQueryClient();
  const [moment, setMoment] = useState(() => localInput(new Date(Date.now() - 10 * 60_000)));
  const [token, setToken] = useState("");

  useEffect(() => {
    ref.current?.showModal();
  }, []);

  const preview = useMutation({
    mutationFn: () =>
      api.restorePreview({
        db,
        ...(keyName !== undefined ? { key: keyName } : { match }),
        ...(pos !== undefined ? { pos } : { t: new Date(moment).toISOString() }),
      }),
  });
  const run = useMutation({
    mutationFn: (plan: Plan) => api.restore(plan.id, token),
    onSuccess: () => {
      // The restore is recorded like any write, a moment later.
      setTimeout(() => qc.invalidateQueries(), 1000);
    },
  });

  // One key: preview straight away.
  useEffect(() => {
    if (pos !== undefined) preview.mutate();
    // Runs once on open; later previews come from the buttons.
  }, []);

  const again = () => {
    run.reset();
    preview.mutate();
  };
  const plan = preview.data;
  const writes = plan ? (plan.counts.restore ?? 0) + (plan.counts.delete ?? 0) : 0;
  const runErr = run.error instanceof ApiError ? run.error : undefined;
  const stale = runErr && (runErr.status === 409 || runErr.status === 404);

  return (
    <dialog ref={ref} className="sheet" aria-labelledby={titleId} onClose={onClose}>
      <h2 id={titleId}>
        {keyName !== undefined ? <>Restore <code>{keyName}</code></> : <>Restore keys matching <code>{match}</code></>}
      </h2>

      {pos === undefined && !run.isSuccess && (
        <form
          className="sheet-row"
          onSubmit={(e) => {
            e.preventDefault();
            run.reset();
            preview.mutate();
          }}
        >
          <label className="small muted" htmlFor={titleId + "-at"}>Back to</label>
          <input
            id={titleId + "-at"} className="input" type="datetime-local" step={1} required
            value={moment} onChange={(e) => setMoment(e.target.value)} style={{ width: "auto" }}
          />
          <button className="button" type="submit" disabled={preview.isPending}>Preview</button>
        </form>
      )}

      {preview.isPending && <p className="muted">Working out what would change…</p>}
      {preview.error && <p className="error">{preview.error.message}</p>}

      {plan && !run.isSuccess && (
        <>
          <p className="sheet-summary">
            Back to the value at <strong>{timeMs(plan.time)}</strong>{" "}
            <span className="muted small">({dateTime(plan.time)})</span>.{" "}
            {summary(plan)}
          </p>
          {plan.items.length === 1 ? (
            <ItemView item={plan.items[0]} />
          ) : (
            <ul className="plan">
              {plan.items.map((it) => (
                <li key={it.key}>
                  <details>
                    <summary>
                      <span className={`action action-${it.action}`}>{verb[it.action]}</span>
                      <code>{it.key}</code>
                      {it.reason && <span className="muted small">{it.reason}</span>}
                    </summary>
                    <ItemView item={it} />
                  </details>
                </li>
              ))}
            </ul>
          )}

          {writes > 0 && (
            <form
              className="sheet-confirm"
              onSubmit={(e) => {
                e.preventDefault();
                run.mutate(plan);
              }}
            >
              <label htmlFor={titleId + "-token"}>Restore token</label>
              <input
                id={titleId + "-token"} className="input mono" type="password" autoComplete="off" required
                value={token} onChange={(e) => setToken(e.target.value)}
                aria-describedby={titleId + "-token-help"}
              />
              <p id={titleId + "-token-help"} className="small muted">
                Separate from the API token: it is in <code>restore-token</code> in the server's data directory.
                Everything is written at once, and only if none of these keys changed since this preview
                (it expires at {timeMs(plan.expires)}).
              </p>
              {run.error && (
                <p className="error" role="alert">
                  {runErr?.status === 403 ? "That restore token doesn't match." : run.error.message}
                  {stale && <> <button type="button" className="button small" onClick={again}>Preview again</button></>}
                </p>
              )}
              <div className="sheet-actions">
                <button type="button" className="button" onClick={() => ref.current?.close()}>Cancel</button>
                <button type="submit" className="button danger" disabled={run.isPending || !!stale}>
                  {run.isPending ? "Restoring…" : writes === 1 ? "Write 1 key" : `Write ${writes} keys`}
                </button>
              </div>
            </form>
          )}
        </>
      )}

      {run.isSuccess && (
        <p role="status">
          Done: {run.data.restored.length} restored, {run.data.deleted.length} deleted.
          {run.data.failed && Object.keys(run.data.failed).length > 0 && (
            <span className="error">
              {" "}Failed: {Object.entries(run.data.failed).map(([k, e]) => `${k} (${e})`).join(", ")}
            </span>
          )}
        </p>
      )}

      {(run.isSuccess || !plan || writes === 0) && (
        <div className="sheet-actions">
          <button type="button" className="button" onClick={() => ref.current?.close()}>Close</button>
        </div>
      )}
    </dialog>
  );
}

function summary(p: Plan) {
  const parts = [];
  const c = p.counts;
  if (c.restore) parts.push(`${c.restore} to restore`);
  if (c.delete) parts.push(`${c.delete} to delete`);
  if (c.none) parts.push(`${c.none} already ${c.none === 1 ? "has" : "have"} that value`);
  if (c.skip) parts.push(`${c.skip} can't be restored`);
  return parts.length ? parts.join(", ") + "." : "";
}

// ItemView shows one key: what restoring changes, from now to then.
function ItemView({ item }: { item: PlanItem }) {
  if (item.action === "skip") return <p className="muted small">{item.reason}</p>;
  if (item.action === "none") return <p className="muted small">It already has that value now.</p>;
  const now = item.current ?? { position: 0, time: "", exists: false, replayed: 0 };
  return (
    <div className="plan-diff">
      <p className="small muted">Red is its value now, green what it goes back to.</p>
      <ValueView value={item.target!} before={now} showReplay={false} />
    </div>
  );
}
