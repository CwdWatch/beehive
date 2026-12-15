import { useEffect, useId, useRef, useState } from "react";
import { IconDown, IconSearch } from "../app/icons";
import { rest, type GlobalModels } from "./api";
import { errorText } from "./toasts";

const defaultModel = { selector: "", name: "Default model", allowed: true };

export function NewSessionModel({ value, onChange }: { value: string; onChange: (selector: string) => void }) {
  const [catalog, setCatalog] = useState<GlobalModels>();
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const popup = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const id = useId();
  useEffect(() => {
    void rest.globalModels().then(setCatalog, reason => setError(errorText(reason)));
  }, []);

  const models = [defaultModel, ...(catalog?.models ?? []).filter(m => catalog?.unrestricted || m.allowed)];
  const selected = models.find(m => m.selector === value) ?? defaultModel;
  const term = query.trim().toLowerCase();
  const matches = models.filter(m => `${m.name} ${m.selector}`.toLowerCase().includes(term));
  const choose = (selector: string) => {
    onChange(selector);
    popup.current?.hidePopover();
    trigger.current?.focus();
  };

  return <>
    <button ref={trigger} type="button" aria-label="Model" aria-haspopup="listbox" title={value || defaultModel.name}
      popoverTarget={id} className="flex min-w-0 items-center justify-between gap-2 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs text-muted hover:bg-selected hover:text-fg">
      <span className="truncate">{selected.name || selected.selector}</span><IconDown />
    </button>
    <div ref={popup} id={id} popover="auto" className="fixed inset-auto z-50 m-0 w-96 max-w-[calc(100vw-24px)] overflow-hidden rounded-xl border border-line bg-panel text-fg shadow-2xl"
      onBeforeToggle={event => {
        if (event.newState !== "open") return;
        const rect = trigger.current!.getBoundingClientRect();
        const above = rect.top >= window.innerHeight - rect.bottom;
        const style = event.currentTarget.style;
        style.left = `clamp(12px, ${rect.left}px, calc(100vw - 24rem - 12px))`;
        style.bottom = above ? `${window.innerHeight - rect.top + 6}px` : "auto";
        style.top = above ? "auto" : `${rect.bottom + 6}px`;
        style.maxHeight = `${(above ? rect.top : window.innerHeight - rect.bottom) - 18}px`;
      }}
      onToggle={event => {
        if (event.newState === "open") {
          search.current?.focus();
          event.currentTarget.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
        } else setQuery("");
      }}
      onKeyDown={event => {
        if (event.key === "Escape") event.stopPropagation();
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
        event.preventDefault();
        const options = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>("[role=option]"));
        const index = options.indexOf(document.activeElement as HTMLButtonElement);
        const next = event.key === "ArrowDown" ? index + 1 : index - 1;
        (options[next] ?? search.current)?.focus();
      }}>
      <div className="flex max-h-[inherit] flex-col">
        <div className="flex shrink-0 items-center gap-2 border-b border-line px-3 py-2 text-muted">
          <IconSearch />
          <input ref={search} aria-label="Search models" placeholder="Search models or providers…" className="min-w-0 flex-1 bg-transparent text-sm text-fg focus-visible:!outline-none"
            value={query} onChange={event => setQuery(event.target.value)} onKeyDown={event => {
              if (event.key === "Enter") {
                event.preventDefault();
                if (matches.length && !event.nativeEvent.isComposing) choose(matches[0].selector);
              }
            }} />
        </div>
        <div role="listbox" aria-label="Available models" className="max-h-72 overflow-y-auto p-1">
          {matches.map(m => (
            <button key={m.selector} type="button" role="option" aria-selected={m.selector === value} onClick={() => choose(m.selector)}
              className="flex w-full items-center gap-2 rounded-lg px-2 py-2 text-left hover:bg-selected focus-visible:bg-selected aria-selected:bg-primary-muted">
              <span className="w-3 text-primary">{m.selector === value ? "✓" : ""}</span>
              <span className="min-w-0">
                <span className="block truncate text-sm">{m.name || m.selector}</span>
                {m.selector && <span className="block truncate font-mono text-[11px] text-muted">{m.selector}</span>}
              </span>
            </button>
          ))}
          {error || !catalog || !matches.length ? <div className="p-3 text-xs text-muted">{error || (!catalog ? "Loading models…" : "No matching models")}</div> : null}
        </div>
      </div>
    </div>
  </>;
}
