import { useState } from "react";

type Props = {
  models: { selector: string; name: string; inherited?: boolean }[];
  initialSelection: string[];
  onSave: (selectors: string[]) => void;
  onInherit?: () => void;
};

/** Edits a draft. Only the explicit Allow all action saves an empty list. */
export function AllowedModelChecklist({ models, initialSelection, onSave, onInherit }: Props) {
  const [checked, setChecked] = useState(() => new Set(initialSelection));
  const [filter, setFilter] = useState("");
  const shown = models.filter((m) => `${m.selector} ${m.name}`.toLowerCase().includes(filter.toLowerCase()));
  const toggle = (selector: string) => {
    const next = new Set(checked);
    if (!next.delete(selector)) next.add(selector);
    setChecked(next);
  };

  return (
    <div className="mb-2 w-full rounded border border-line bg-surface p-2">
      <div className="mb-2 flex items-center gap-2">
        <input className="bh-input min-w-0" aria-label="Filter models" placeholder="Filter models…" value={filter} onChange={(e) => setFilter(e.target.value)} autoFocus />
        <button className="bh-btn shrink-0" disabled={!checked.size} onClick={() => setChecked(new Set())}>Unselect all</button>
      </div>
      <ul className="max-h-64 overflow-y-auto text-[12px]">
        {shown.map((m) => (
          <li key={m.selector}>
            <label className="flex cursor-pointer items-center gap-2 rounded px-1 py-0.5 hover:bg-selected">
              <input type="checkbox" checked={checked.has(m.selector)} onChange={() => toggle(m.selector)} />
              <span className="font-mono">{m.selector}</span>
              <span className="truncate text-dim">{m.name}</span>
              {m.inherited === false ? <span className="ml-auto text-[10px] text-warning" title="Not allowed by the global list">outside global</span> : null}
            </label>
          </li>
        ))}
      </ul>
      {!checked.size ? <p className="mt-2 text-xs text-dim">Select models to save a list, or choose Allow all.</p> : null}
      <div className="mt-2 flex flex-wrap justify-end gap-2">
        {onInherit ? <button className="bh-btn" onClick={onInherit}>Inherit global</button> : null}
        <button className="bh-btn" onClick={() => onSave([])}>Allow all</button>
        <button className="bh-btn bh-btn-primary" disabled={!checked.size} onClick={() => onSave([...checked])}>Save {checked.size} selected</button>
      </div>
    </div>
  );
}
