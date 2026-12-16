import { useId } from "react";

export interface Option {
  value: string;
  label: string;
}

// Select is a labelled native <select>, styled to match the rest of the UI.
// Where the browser supports it (appearance: base-select), the open list
// is styled too; elsewhere only the closed control is. Native keeps
// keyboard, screen reader and touch behaviour for free.
export function Select({ label, value, options, onChange, hideLabel = false }: {
  label: string;
  value: string;
  options: Option[];
  onChange: (value: string) => void;
  hideLabel?: boolean;
}) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id} className={hideLabel ? "visually-hidden" : "field-label"}>{label}</label>
      <select id={id} className="select" value={value} onChange={(e) => onChange(e.target.value)}>
        {options.map((o) => (
          <option key={o.value} value={o.value}>{o.label}</option>
        ))}
      </select>
    </div>
  );
}

// databases lists the 16 databases a primary has by default.
export const databases: Option[] = Array.from({ length: 16 }, (_, i) => ({ value: String(i), label: `Database ${i}` }));
