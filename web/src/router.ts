// Routes live in the URL hash (#/keys/<key>?db=0&pos=123), so links can be
// shared and the server needs no routing of its own.
import { useSyncExternalStore } from "react";

export interface Route {
  view: string;
  arg?: string;
  params: URLSearchParams;
}

function parse(): Route {
  const h = location.hash.replace(/^#\/?/, "");
  const [path, query = ""] = h.split("?", 2);
  const [view, ...rest] = path.split("/");
  const arg = rest.length ? decodeURIComponent(rest.join("/")) : undefined;
  return { view: view || "keys", arg, params: new URLSearchParams(query) };
}

let current = parse();
const listeners = new Set<() => void>();
addEventListener("hashchange", () => {
  current = parse();
  listeners.forEach((l) => l());
});

export function useRoute(): Route {
  return useSyncExternalStore(
    (l) => (listeners.add(l), () => listeners.delete(l)),
    () => current,
  );
}

export function href(view: string, arg?: string, params?: Record<string, string | number | undefined>): string {
  let h = `#/${view}`;
  if (arg !== undefined) h += `/${encodeURIComponent(arg)}`;
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params ?? {})) if (v !== undefined && v !== "") q.set(k, String(v));
  const s = q.toString();
  return s ? `${h}?${s}` : h;
}

// replace updates the URL without adding a history entry (for the
// playhead, which moves often).
export function replace(h: string) {
  history.replaceState(null, "", h);
  current = parse();
  listeners.forEach((l) => l());
}
