import { useRef } from "react";
import type { Change } from "./api";
import { timeMs } from "./format";

interface Props {
  changes: Change[];
  index: number;
  onChange: (i: number) => void;
}

// Tape shows one tick per change, placed by time, with a playhead on the
// selected change. It is a slider over changes: dragging snaps to the
// nearest change, and the keyboard steps one change at a time.
export function Tape({ changes, index, onChange }: Props) {
  const track = useRef<HTMLDivElement>(null);
  const t = changes.map((c) => new Date(c.time).getTime());
  const t0 = t[0];
  const span = Math.max(t[t.length - 1] - t0, 1);
  // Inset so the first and last ticks aren't on the border.
  const x = (ms: number) => (changes.length === 1 ? 50 : 2 + ((ms - t0) / span) * 96);

  const pick = (clientX: number) => {
    const r = track.current!.getBoundingClientRect();
    const pct = ((clientX - r.left) / r.width) * 100;
    let best = 0;
    for (let i = 1; i < t.length; i++) if (Math.abs(x(t[i]) - pct) < Math.abs(x(t[best]) - pct)) best = i;
    if (best !== index) onChange(best);
  };

  const onKey = (e: React.KeyboardEvent) => {
    const page = Math.max(1, Math.round(changes.length / 10));
    const next = {
      ArrowLeft: index - 1, ArrowDown: index - 1, ArrowRight: index + 1, ArrowUp: index + 1,
      PageDown: index - page, PageUp: index + page, Home: 0, End: changes.length - 1,
    }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    onChange(Math.min(changes.length - 1, Math.max(0, next)));
  };

  const c = changes[index];
  return (
    <div className="tape">
      <div
        ref={track}
        className={changes.length > 150 ? "tape-track dense" : "tape-track"}
        role="slider"
        tabIndex={0}
        aria-label="Change"
        aria-valuemin={1}
        aria-valuemax={changes.length}
        aria-valuenow={index + 1}
        aria-valuetext={`Change ${index + 1} of ${changes.length}, ${c.cmd} at ${timeMs(c.time)}`}
        onKeyDown={onKey}
        onPointerDown={(e) => {
          e.currentTarget.setPointerCapture(e.pointerId);
          pick(e.clientX);
        }}
        onPointerMove={(e) => e.currentTarget.hasPointerCapture(e.pointerId) && pick(e.clientX)}
      >
        {changes.map((ch, i) => (
          <span
            key={ch.position}
            className={`tick${i <= index ? " past" : ""}${ch.replayable ? "" : " nonreplayable"}`}
            style={{ left: `${x(t[i])}%` }}
          />
        ))}
        <span className="played" style={{ width: `${x(t[index])}%` }} />
        <span className="playhead" style={{ left: `${x(t[index])}%` }} />
      </div>
      <div className="tape-axis" aria-hidden="true">
        <span>{timeMs(changes[0].time)}</span>
        {changes.length > 2 && <span className="tape-mid">{timeMs(t0 + span / 2)}</span>}
        <span>{timeMs(changes[changes.length - 1].time)}</span>
      </div>
    </div>
  );
}
