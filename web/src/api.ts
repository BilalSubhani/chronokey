// Typed calls to Chronokey's API. The browser sends the session cookie;
// a 401 means "log in".

export class Unauthorized extends Error {}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { "Content-Type": "application/json", ...init?.headers },
  });
  if (res.status === 401) throw new Unauthorized();
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, body.error ?? `HTTP ${res.status}`);
  return body as T;
}

const qs = (p: Record<string, string | number | undefined>) => {
  const u = new URLSearchParams();
  for (const [k, v] of Object.entries(p)) if (v !== undefined && v !== "") u.set(k, String(v));
  return u.toString();
};

export interface KeyInfo {
  db: number;
  key: string;
  last_position: number;
  last_time: string;
  last_cmd: string;
}

export interface Change {
  position: number;
  unit_end: number;
  time: string;
  cmd: string;
  replayable: boolean;
}

export interface FeedChange {
  position: number;
  unit_end: number;
  time: string;
  db: number;
  cmd: string;
  keys: string[];
  txn_id?: number;
}

export type ValueData =
  | string
  | string[]
  | Record<string, string>
  | { member: string; score: string }[]
  | { id: string; fields: Record<string, string> }[]
  | null;

export interface Value {
  position: number;
  time: string;
  exists: boolean;
  type?: string;
  expire_at?: number;
  data?: ValueData;
  replayed: number;
}

export interface Heatmap {
  from: string;
  to: string;
  bucket_ms: number;
  all: number[];
  keys: { db: number; key: string; total: number; counts: number[] }[];
  distinct_keys: number;
  truncated: boolean;
}

export type Action = "restore" | "delete" | "none" | "skip";

export interface PlanItem {
  key: string;
  action: Action;
  reason?: string;
  current: Value | null;
  target: Value | null;
}

export interface Plan {
  id: string;
  db: number;
  position: number;
  time: string;
  expires: string;
  counts: Partial<Record<Action, number>>;
  items: PlanItem[];
}

export interface DiskStatus {
  state: "ok" | "warn" | "paused";
  reason?: string;
  store_bytes: number;
  disk_total?: number;
  disk_free?: number;
  disk_used_pct?: number;
  checked: string;
}

const keyPath = (key: string) => `/api/keys/${encodeURIComponent(key)}`;

export const api = {
  session: () => call<{ authenticated: boolean; public?: boolean }>("/api/session"),
  login: (token: string) =>
    call<{ authenticated: boolean }>("/api/session", { method: "POST", body: JSON.stringify({ token }) }),
  logout: () => call<{ authenticated: boolean }>("/api/session", { method: "DELETE" }),

  keys: (p: { db: number; match: string; after?: string; limit?: number }) =>
    call<{ keys: KeyInfo[]; more: boolean; next?: string }>(`/api/keys?${qs(p)}`),
  // history returns up to limit changes: the latest, or a window around a
  // position.
  history: (db: number, key: string, around?: number, limit = 1000) =>
    call<{ changes: Change[] }>(
      `${keyPath(key)}/history?${qs({ db, limit, ...(around === undefined ? { latest: 1 } : { around }) })}`,
    ),
  at: (db: number, key: string, pos: number) =>
    call<{ value: Value }>(`${keyPath(key)}/at?${qs({ db, pos })}`),
  changes: (p: { db?: number; match?: string; before?: number; limit?: number }) =>
    call<{ changes: FeedChange[]; next?: number }>(`/api/changes?${qs(p)}`),
  heatmap: (p: { db?: number; match?: string; from?: string; to?: string; buckets?: number; top?: number }) =>
    call<Heatmap>(`/api/heatmap?${qs(p)}`),
  status: () => call<{ restore: boolean; disk?: DiskStatus }>("/api/status"),
  restoreStatus: () => call<{ enabled: boolean }>("/api/restore"),
  restorePreview: (req: { db: number; key?: string; match?: string; pos?: number; t?: string }) =>
    call<Plan>("/api/restore/preview", { method: "POST", body: JSON.stringify(req) }),
  restore: (plan: string, token: string) =>
    call<{ restored: string[]; deleted: string[]; failed?: Record<string, string> }>("/api/restore", {
      method: "POST",
      body: JSON.stringify({ plan, restore_token: token }),
    }),
  streamURL: (p: { db?: number; match?: string }) => `/api/stream?${qs(p)}`,
};
