// Diffs between two versions of a value, by data type.

export type Mark = "same" | "added" | "removed" | "changed";

export interface Row {
  mark: Mark;
  key: string; // field, member, index or stream id
  value: string;
  old?: string; // for "changed"
}

// lines diffs two lists of lines with a longest-common-subsequence table.
// Lists past maxCells fall back to "everything removed, then added", which
// is still correct, just less precise.
export function lines(a: string[], b: string[], maxCells = 4_000_000): { mark: Mark; text: string }[] {
  if (a.length * b.length > maxCells) {
    return [...a.map((text) => ({ mark: "removed" as Mark, text })), ...b.map((text) => ({ mark: "added" as Mark, text }))];
  }
  const n = a.length, m = b.length;
  const lcs = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--)
    for (let j = m - 1; j >= 0; j--)
      lcs[i][j] = a[i] === b[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
  const out: { mark: Mark; text: string }[] = [];
  let i = 0, j = 0;
  while (i < n && j < m) {
    if (a[i] === b[j]) out.push({ mark: "same", text: a[i++] }), j++;
    else if (lcs[i + 1][j] >= lcs[i][j + 1]) out.push({ mark: "removed", text: a[i++] });
    else out.push({ mark: "added", text: b[j++] });
  }
  while (i < n) out.push({ mark: "removed", text: a[i++] });
  while (j < m) out.push({ mark: "added", text: b[j++] });
  return out;
}

// keyed diffs maps (hash fields, set members, sorted-set scores, stream
// entries), in the new value's order, with removed entries at the end.
export function keyed(before: Map<string, string>, after: Map<string, string>): Row[] {
  const rows: Row[] = [];
  for (const [k, v] of after) {
    if (!before.has(k)) rows.push({ mark: "added", key: k, value: v });
    else if (before.get(k) !== v) rows.push({ mark: "changed", key: k, value: v, old: before.get(k) });
    else rows.push({ mark: "same", key: k, value: v });
  }
  for (const [k, v] of before) if (!after.has(k)) rows.push({ mark: "removed", key: k, value: v });
  return rows;
}

// pretty returns a string's lines, pretty-printing JSON so a changed field
// shows as one changed line instead of one long changed line.
export function pretty(s: string): string[] {
  const t = s.trim();
  if ((t.startsWith("{") || t.startsWith("[")) && t.length < 1_000_000) {
    try {
      return JSON.stringify(JSON.parse(t), null, 2).split("\n");
    } catch {
      /* not JSON */
    }
  }
  return s.split("\n");
}
