import type { Value } from "./api";
import { keyed, lines, pretty, type Row } from "./diff";
import { dateTime } from "./format";

const sign = { added: "+", removed: "−", changed: "~", same: "" };

// asMap turns map-like types into field -> text for a keyed diff.
function asMap(v: Value): Map<string, string> | null {
  if (!(v.type! in headers)) return null; // string, list: diffed by line
  if (!v.exists) return new Map();
  const d = v.data;
  switch (v.type) {
    case "hash":
      return new Map(Object.entries(d as Record<string, string>));
    case "set":
      return new Map((d as string[]).map((m) => [m, ""]));
    case "zset":
      return new Map((d as { member: string; score: string }[]).map((z) => [z.member, z.score]));
    case "stream":
      return new Map(
        (d as { id: string; fields: Record<string, string> }[]).map((e) => [e.id, JSON.stringify(e.fields)]),
      );
  }
  return null;
}

function asLines(v: Value): string[] {
  if (!v.exists) return [];
  if (v.type === "string") return pretty(v.data as string);
  if (v.type === "list") return (v.data as string[]).map((x, i) => `${i}  ${x}`);
  return [];
}

const headers: Record<string, [string, string]> = {
  hash: ["Field", "Value"], set: ["Member", ""], zset: ["Member", "Score"], stream: ["ID", "Fields"],
};

// ValueView shows the value after a change, marking what the change did
// compared with the value before it.
export function ValueView({ value, before, showReplay = true }: { value: Value; before?: Value; showReplay?: boolean }) {
  const type = value.exists ? value.type! : before?.exists ? before.type! : "";
  const expiryChanged = !!before?.exists && value.exists && before.expire_at !== value.expire_at;
  const meta = (
    <div className="value-meta">
      {value.exists ? <span className="chip type">{type}</span> : <span>Key doesn't exist at this moment</span>}
      {value.expire_at !== undefined && (
        <span className={expiryChanged ? "d-added" : undefined}>
          {expiryChanged ? "Expiry set: " : "Expires "}
          {dateTime(value.expire_at)}
        </span>
      )}
      {expiryChanged && value.exists && value.expire_at === undefined && <span className="d-added">Expiry removed</span>}
      {showReplay && <span>Rebuilt by replaying {value.replayed} {value.replayed === 1 ? "change" : "changes"}</span>}
    </div>
  );
  if (!value.exists && !before?.exists) return meta;
  if (value.exists && value.data == null) {
    return (
      <>
        {meta}
        <p className="muted">This type ({type}) has no readable form; the raw DUMP is available from the API.</p>
      </>
    );
  }

  const typeChanged = before?.exists && value.exists && before.type !== value.type;
  const prev = before && !typeChanged ? before : undefined;

  const m = asMap(value.exists ? value : { ...value, type });
  if (m) {
    const rows: Row[] = keyed(prev ? asMap(prev) ?? new Map() : new Map(), m);
    const [h1, h2] = headers[type];
    return (
      <>
        {meta}
        <div className="value">
          <table>
            <thead>
              <tr><th className="d-mark" aria-label="Change" /><th>{h1}</th>{h2 && <th>{h2}</th>}</tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.mark + r.key} className={prev && r.mark !== "same" ? `d-${r.mark === "changed" ? "added" : r.mark}` : ""}>
                  <td className="d-mark">{prev ? sign[r.mark] : ""}</td>
                  <td>{r.key}</td>
                  {h2 && (
                    <td>
                      {r.old !== undefined && <span className="d-old">{r.old}</span>}
                      {r.value}
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </>
    );
  }

  const diff = lines(prev ? asLines(prev) : [], asLines(value));
  return (
    <>
      {meta}
      <div className="value">
        <pre>
          {diff.map((l, i) => (
            <span key={i} className={`line${prev && l.mark !== "same" ? ` d-${l.mark}` : ""}`}>
              <span className="d-mark" aria-label={prev ? l.mark : undefined}>{prev ? sign[l.mark] : ""}</span>
              <span className="d-text">{l.text}</span>
            </span>
          ))}
        </pre>
      </div>
    </>
  );
}
