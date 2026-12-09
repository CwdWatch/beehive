import { lazy, Suspense, useEffect, useRef, useState, type ReactNode } from "react";
import { formatCount, contextPercent, formatCost, modelLabel, usageTotals } from "./model";
import { ModelPicker } from "./panels";
import { abortCompaction, compactNow, cycleDetail, setThinking, useChat } from "./store";
const SessionSettings = lazy(() => import("./SessionSettings").then((m) => ({ default: m.SessionSettings })));

const LEVELS = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];


function Menu({ label, button, children, hideOnMobile }: { label: string; button: ReactNode; hideOnMobile?: boolean; children: (close: () => void) => ReactNode }) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => { if (!ref.current?.contains(e.target as Node)) setOpen(false); };
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setOpen(false); };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => { document.removeEventListener("mousedown", onDown); document.removeEventListener("keydown", onKey); };
  }, [open]);
  return (
    <div ref={ref} className={`relative ${hideOnMobile ? "max-sm:hidden" : ""}`}>
      <button type="button" aria-haspopup="menu" aria-expanded={open} aria-label={label} className="rounded px-1.5 py-0.5 text-xs hover:bg-selected" onClick={() => setOpen(!open)}>{button}</button>
      {open ? <div role="menu" className="bh-fade-in absolute bottom-full right-0 z-30 mb-1 min-w-44 rounded border border-line bg-surface p-0.5 shadow-xl sm:left-0 sm:right-auto">{children(() => setOpen(false))}</div> : null}
    </div>
  );
}

const Item = ({ active, onClick, children }: { active?: boolean; onClick: () => void; children: ReactNode }) => (
  <button type="button" role="menuitemradio" aria-checked={!!active} className={`flex w-full items-center gap-2 rounded px-2 py-0.5 text-left text-[12px] hover:bg-selected ${active ? "text-primary" : ""}`} onClick={onClick}>
    <span className="w-3">{active ? "✓" : ""}</span>{children}
  </button>
);

export function StatusBar() {
  const data = useChat((s) => s.data);
  const detail = useChat((s) => s.detail);
  const state = data.state;
  const [picker, setPicker] = useState(false);
  const [options, setOptions] = useState(false);
  const pct = contextPercent(state);
  const totals = usageTotals(data.messages);
  const levels: string[] = Array.isArray(state.availableThinkingLevels) && state.availableThinkingLevels.length ? state.availableThinkingLevels : LEVELS;
  const reasoning = !(levels.length === 1 && levels[0] === "off");
  const pctTone = pct === null ? "text-dim" : pct > 85 ? "text-error" : pct > 65 ? "text-warning" : "text-muted";

  useEffect(() => {
    const open = () => setPicker(true);
    window.addEventListener("bh:chat-model-picker", open);
    return () => window.removeEventListener("bh:chat-model-picker", open);
  }, []);

  return (
    <>
      <div className="@container relative z-20 flex min-w-0 items-center gap-x-0.5 whitespace-nowrap border-t border-line bg-bg px-1.5 py-0.5 font-mono text-[11px] text-muted">
        <button type="button" className="min-w-16 max-w-[14rem] shrink truncate rounded px-1.5 py-0.5 font-medium text-fg hover:bg-selected" title="Select model (Ctrl+L)" onClick={() => setPicker(true)}>{modelLabel(state, data.messages)}</button>
        {reasoning ? (
          <Menu hideOnMobile label="Thinking level" button={<span>Thinking <b className="font-medium text-fg">{state.thinkingLevel ?? "off"}</b></span>}>
            {(close) => levels.map((level) => <Item key={level} active={level === state.thinkingLevel} onClick={() => { void setThinking(level); close(); }}>{level}</Item>)}
          </Menu>
        ) : null}
        <span className="flex-1" />
        <span className={`px-1 ${pctTone}`} title={`${state.contextUsage ? `${formatCount(state.contextUsage.tokens)} / ${formatCount(state.contextUsage.contextWindow)} tokens` : "Context usage unknown"} · ${formatCost(totals.cost)} · tier ${state.serviceTier ?? "default"}`}>
          ctx {pct === null ? "–" : `${pct.toFixed(0)}%`}
        </span>
        <Menu label="Session settings and details" button={<span aria-hidden>⚙</span>}>
          {(close) => (
            <div className="w-56 space-y-2 p-2 text-[12px]">
              {reasoning ? <div className="flex flex-wrap gap-1 sm:hidden">{levels.map((level) => <button key={level} type="button" className="bh-btn" onClick={() => { void setThinking(level); close(); }}>{level}</button>)}</div> : null}
              <div className="text-dim">{formatCount(totals.input)} in · {formatCount(totals.output)} out · {formatCost(totals.cost)}</div>
              <button type="button" className="bh-btn" onClick={() => { close(); setOptions(true); }}>Session settings</button>
              {state.isCompacting ? <button type="button" className="bh-btn" onClick={() => { close(); void abortCompaction(); }}>Stop compaction</button> : <button type="button" className="bh-btn" onClick={() => { close(); void compactNow(); }}>Compact</button>}
              <button type="button" className="bh-btn" onClick={cycleDetail}>Detail {["▫", "◪", "▣"][detail]}</button>
            </div>
          )}
        </Menu>
      </div>
      {picker ? <ModelPicker onClose={() => setPicker(false)} /> : null}
      {options ? <Suspense fallback={null}><SessionSettings onClose={() => setOptions(false)} onPickModel={() => setPicker(true)} /></Suspense> : null}
    </>
  );
}
