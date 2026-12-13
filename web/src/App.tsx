import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, Unauthorized } from "./api";
import { href, useRoute } from "./router";
import { Login } from "./Login";
import { KeysView } from "./KeysView";
import { ChangesView, LiveView } from "./Feed";
import { HeatmapView } from "./Heatmap";

const views = [
  { id: "keys", label: "Keys" },
  { id: "changes", label: "Changes" },
  { id: "live", label: "Live" },
  { id: "heatmap", label: "Hot keys" },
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
        <span className="brand">
          <span className="brand-mark" aria-hidden="true" />
          Chronokey
        </span>
        <nav className="nav" aria-label="Views">
          {views.map((v) => (
            <a key={v.id} href={href(v.id)} aria-current={route.view === v.id ? "page" : undefined}>
              {v.label}
            </a>
          ))}
        </nav>
        <div className="bar-end">
          <button className="button" onClick={logout}>Log out</button>
        </div>
      </header>
      {route.view === "changes" ? <ChangesView /> : route.view === "live" ? <LiveView /> : route.view === "heatmap" ? <HeatmapView /> : <KeysView />}
    </div>
  );
}
