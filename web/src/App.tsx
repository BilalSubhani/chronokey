import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, Unauthorized } from "./api";
import { href, useRoute } from "./router";
import { Login } from "./Login";
import { KeysView } from "./KeysView";
import { ChangesView, LiveView } from "./Feed";
import { HeatmapView } from "./Heatmap";

// Icons for the phone tab bar: plain strokes, drawn at 18px.
const icon = (d: string) => (
  <svg viewBox="0 0 18 18" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={d} />
  </svg>
);
const views = [
  { id: "keys", label: "Keys", icon: icon("M7 11a4 4 0 1 1 3-3l5 5v2h-2v-1.5h-1.5V12L10 10.5M5.5 9.5h.01") },
  { id: "changes", label: "Changes", icon: icon("M3 4.5h12M3 9h12M3 13.5h7") },
  { id: "live", label: "Live", icon: icon("M2 9h3l2-5 4 10 2-5h3") },
  { id: "heatmap", label: "Hot keys", icon: icon("M3 3h3v3H3zM7.5 3h3v3h-3zM12 3h3v3h-3zM3 7.5h3v3H3zM7.5 7.5h3v3h-3zM3 12h3v3H3z") },
];

export function App() {
  const qc = useQueryClient();
  const session = useQuery({ queryKey: ["session"], queryFn: api.session, retry: false });
  const route = useRoute();

  if (session.isPending) return null;
  if (session.error instanceof Unauthorized) return <Login />;
  if (session.error) return <p className="empty error">Can't reach Chronokey: {session.error.message}</p>;

  const logout = async () => {
    await api.logout();
    qc.clear();
    qc.invalidateQueries({ queryKey: ["session"] });
  };

  return (
    <div className="frame">
      <header className="bar">
        <a className="brand" href={href("keys")}>
          <span className="brand-mark" aria-hidden="true" />
          Chronokey
        </a>
        <nav className="nav" aria-label="Views">
          {views.map((v) => (
            <a key={v.id} href={href(v.id)} aria-current={route.view === v.id ? "page" : undefined}>
              {v.icon}
              {v.label}
            </a>
          ))}
        </nav>
        <div className="bar-end">
          {session.data.public ? (
            <span className="badge" title="Anyone can look around; nothing can be changed">Read-only demo</span>
          ) : (
            <button className="button quiet" onClick={logout}>Log out</button>
          )}
        </div>
      </header>
      <DiskBanner />
      {route.view === "changes" ? <ChangesView /> : route.view === "live" ? <LiveView /> : route.view === "heatmap" ? <HeatmapView /> : <KeysView />}
    </div>
  );
}

// DiskBanner warns when the disk is filling up, and says plainly when
// recording has paused. Empty (and zero height) otherwise.
function DiskBanner() {
  const status = useQuery({ queryKey: ["status"], queryFn: api.status, refetchInterval: 60_000 });
  const d = status.data?.disk;
  return (
    <div aria-live="polite" className={d && d.state !== "ok" ? `banner banner-${d.state}` : undefined}>
      {d?.state === "paused" && (
        <>
          <strong>Recording is paused:</strong> {d.reason}. New changes aren't being kept. It resumes by
          itself when there is room again; shorten <code>-retain</code> or free up space.
        </>
      )}
      {d?.state === "warn" && (
        <>
          <strong>Running out of space:</strong> {d.reason}. Shorten <code>-retain</code>, record fewer keys,
          or add disk before recording pauses.
        </>
      )}
    </div>
  );
}
