import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { IconDown, IconRestore, IconTarget, IconUp, IconX } from "../app/icons";
import { Markdown } from "./markdown";
import { formatCount, queueOf, type SideTurn } from "./model";
import { matches } from "../app/keybindings";
import { clampLevel, orderModels, supportedLevels, type CatalogModel } from "./modelPicker";
import { rest } from "../panels/api";
import { useAsync } from "../panels/useAsync";
import {
  abortAndSendQueued,
  clearQueue,
  closeSidePane,
  insertIntoComposer,
  loadModels,
  mutateQueued,
  openInfo,
  sendPrompt,
  setModel,
  setThinking,
  startSideQuestion,
  useChat,
} from "./store";

export function Modal({ title, onClose, children, wide }: { title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    ref.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") { e.stopPropagation(); onClose(); }
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-3 backdrop-blur-sm" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div ref={ref} tabIndex={-1} role="dialog" aria-modal="true" aria-label={title} className={`bh-fade-in flex max-h-[85vh] w-full flex-col overflow-hidden rounded-lg border border-line bg-surface shadow-2xl outline-none ${wide ? "max-w-3xl" : "max-w-xl"}`}>
        <div className="flex items-center gap-2 border-b border-line px-4 py-2.5">
          <h2 className="flex-1 text-sm font-semibold">{title}</h2>
          <button className="bh-btn !px-2 !py-0.5" onClick={onClose} aria-label="Close">✕</button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-4">{children}</div>
      </div>
    </div>
  );
}

export function InfoModal() {
  const info = useChat((s) => s.info);
  if (!info) return null;
  return (
    <Modal title={info.title} onClose={() => openInfo(null)} wide>
      {info.markdown ? <Markdown text={info.markdown} /> : <pre className="bh-pre whitespace-pre-wrap break-words text-[12px] leading-5 text-muted">{info.text}</pre>}
      <div className="mt-3 flex justify-end">
        <button className="bh-btn" onClick={() => void navigator.clipboard?.writeText(info.text ?? info.markdown ?? "")}>Copy</button>
      </div>
    </Modal>
  );
}

export function ModelPicker({ onClose }: { onClose: () => void }) {
  const models = useChat((s) => s.models);
  const state = useChat((s) => s.data.state);
  const providers = useChat((s) => s.configuredProviders);
  const [query, setQuery] = useState("");
  const [onlyConfigured, setOnlyConfigured] = useState(true);
  const [highlight, setHighlight] = useState(0);
  const [navigated, setNavigated] = useState(false);
  const [edited, setEdited] = useState<Record<string, string>>({});
  const recent = useAsync(async () => (((await rest.settings()).recentModels ?? []) as string[]), []);
  useEffect(() => { void loadModels(true); }, []);
  const current = state.model ?? {};
  const scopedKeys = useMemo(() => ((state.scopedModels ?? []) as { model?: { provider?: string; id?: string } }[]).flatMap((e) => (e.model ? [`${e.model.provider}/${e.model.id}`] : [])), [state.scopedModels]);
  const [scoped, setScoped] = useState(scopedKeys.length > 0);
  useEffect(() => {
    if (!scopedKeys.length) return;
    const onKey = (e: KeyboardEvent) => { if (matches(e, "app.model.toggleScope")) { e.preventDefault(); setScoped((v) => !v); } };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [scopedKeys.length]);
  const list = useMemo(() => {
    const q = query.toLowerCase();
    const shown = (models ?? []).filter((m: CatalogModel) => (!scoped || scopedKeys.includes(`${m.provider}/${m.id}`)) && (!onlyConfigured || providers.includes(m.provider)) && `${m.provider}/${m.id} ${m.name ?? ""}`.toLowerCase().includes(q));
    return orderModels(shown, current, recent.data ?? []).slice(0, 200);
  }, [models, query, onlyConfigured, providers, scoped, scopedKeys, recent.data, current.id, current.provider]);
  useEffect(() => { setHighlight(0); setNavigated(false); }, [query, scoped, onlyConfigured]);

  const levelOf = (m: CatalogModel): string => {
    const levels = supportedLevels(m);
    return edited[`${m.provider}/${m.id}`] ?? clampLevel(levels, state.thinkingLevel ?? "off");
  };
  const choose = (m: CatalogModel) => {
    const key = `${m.provider}/${m.id}`;
    void setModel(m.provider, m.id).then(() => (edited[key] ? setThinking(edited[key]) : undefined));
    onClose();
  };
  const stepLevel = (m: CatalogModel, delta: number) => {
    const levels = supportedLevels(m);
    const next = levels[Math.min(levels.length - 1, Math.max(0, levels.indexOf(levelOf(m)) + delta))];
    setEdited({ ...edited, [`${m.provider}/${m.id}`]: next });
  };
  const onKeyDown = (e: React.KeyboardEvent) => {
    const m = list[highlight];
    if (e.key === "ArrowDown" || e.key === "ArrowUp") { e.preventDefault(); setNavigated(true); setHighlight((h) => Math.min(list.length - 1, Math.max(0, h + (e.key === "ArrowDown" ? 1 : -1)))); }
    else if (e.key === "Enter" && m) { e.preventDefault(); choose(m); }
    else if ((e.key === "ArrowLeft" || e.key === "ArrowRight") && m && (query === "" || navigated)) { e.preventDefault(); stepLevel(m, e.key === "ArrowRight" ? 1 : -1); }
  };
  return (
    <Modal title="Select model" onClose={onClose}>
      <p className="mb-2 text-xs text-dim">↑/↓ choose, ←/→ thinking level, Enter applies.</p>
      <div className="mb-3 flex items-center gap-2">
        <input autoFocus className="bh-input" placeholder="Search models…" value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={onKeyDown} />
        {scopedKeys.length ? <label className="flex items-center gap-1.5 whitespace-nowrap text-xs text-muted" title="Alt+S"><input type="checkbox" checked={scoped} onChange={(e) => setScoped(e.target.checked)} /> scoped</label> : null}
        <label className="flex items-center gap-1.5 whitespace-nowrap text-xs text-muted"><input type="checkbox" checked={onlyConfigured} onChange={(e) => setOnlyConfigured(e.target.checked)} /> signed in</label>
      </div>
      {!models ? <div className="text-muted">Loading…</div> : null}
      <ul className="space-y-0.5">
        {list.map((m, i) => {
          const active = m.id === current.id && m.provider === current.provider;
          const levels = supportedLevels(m);
          return (
            <li key={`${m.provider}/${m.id}`}>
              <button ref={(el) => { if (el && i === highlight) el.scrollIntoView({ block: "nearest" }); }} className={`flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm hover:bg-selected ${i === highlight ? "bg-selected" : ""}`} onMouseEnter={() => setHighlight(i)} onClick={() => choose(m)}>
                <span className="w-24 shrink-0 truncate text-xs text-dim">{m.provider}</span>
                <span className="min-w-0 flex-1 truncate">{m.name ?? m.id}</span>
                {levels.length > 1 ? <span className="text-[11px] text-primary" title="←/→ changes the thinking level">{levelOf(m)}</span> : null}
                {m.contextWindow ? <span className="text-[11px] text-dim">{Math.round(m.contextWindow / 1000)}k</span> : null}
                {m.cost && (m.cost.input || m.cost.output) ? <span className="text-[11px] text-dim">${m.cost.input ?? 0}/${m.cost.output ?? 0}</span> : null}
                {active ? <span className="text-success">✓</span> : null}
              </button>
            </li>
          );
        })}
        {models && !list.length ? <li className="px-3 py-6 text-center text-muted">No models match.</li> : null}
      </ul>
    </Modal>
  );
}

export function QueuePanel() {
  const state = useChat((s) => s.data.state);
  const queue = queueOf(state);
  const count = queue.steering.length + queue.followUps.length;
  if (!count && !queue.starting) return null;
  const lanes: { lane: "steering" | "followUp"; label: string; hint: string; items: string[] }[] = [
    { lane: "steering", label: "Steer", hint: "Delivered after the current tool call", items: queue.steering },
    { lane: "followUp", label: "Next", hint: "Sent when the agent finishes this turn", items: queue.followUps },
  ];
  return (
    <div className="bh-queue border-t border-line bg-surface px-2 pt-1.5">
      <div className="max-h-28 w-full overflow-y-auto rounded-t border border-b-0 border-line bg-panel px-1 py-0.5 text-[12px]">
        <div className="flex items-center gap-2 px-1.5 text-[11px] text-dim">
          <span className="font-medium text-muted">Queued · {count}</span>
          {queue.starting ? <span className="truncate">starting: {queue.starting}</span> : null}
          <span className="flex-1" />
          <button className="bh-ghost" title="Interrupt the agent and deliver the queue now" onClick={() => void abortAndSendQueued()}>Send now</button>
          <button className="bh-ghost bh-ghost-danger" title="Discard every queued message" onClick={() => void clearQueue()}>Clear queue</button>
        </div>
        {lanes.map(({ lane, label, hint, items }) =>
          items.map((text, index) => {
            return (
              <div key={`${lane}-${index}-${text}`} className="group flex items-center gap-2 rounded px-1.5 hover:bg-selected focus-within:bg-selected">
                <span title={hint} className={`w-10 shrink-0 font-mono text-[10px] uppercase ${lane === "steering" ? "text-warning" : "text-info"}`}>{label}</span>
                <span className="min-w-0 flex-1 truncate" title={text}>{text}</span>
                <span className="flex shrink-0 opacity-0 transition-opacity focus-within:opacity-100 group-hover:opacity-100 max-sm:opacity-100">
                  <IconBtn label="Move earlier" disabled={index === 0} onClick={() => void mutateQueued(lane, index, text, { type: "move", direction: -1 })}><IconUp /></IconBtn>
                  <IconBtn label="Move later" disabled={index === items.length - 1} onClick={() => void mutateQueued(lane, index, text, { type: "move", direction: 1 })}><IconDown /></IconBtn>
                  <IconBtn label="Move back into the composer" onClick={async () => { if ((await mutateQueued(lane, index, text, { type: "delete" })) === "applied") insertIntoComposer(text); }}><IconRestore /></IconBtn>
                  <IconBtn label="Delete" danger onClick={() => void mutateQueued(lane, index, text, { type: "delete" })}><IconX /></IconBtn>
                </span>
              </div>
            );
          }),
        )}
      </div>
    </div>
  );
}

const IconBtn = ({ label, onClick, children, disabled, danger }: { label: string; onClick: () => void; children: ReactNode; disabled?: boolean; danger?: boolean }) => (
  <button type="button" aria-label={label} title={label} disabled={disabled} onClick={onClick} className={`grid h-6 w-6 place-items-center rounded text-muted hover:bg-grid/40 disabled:opacity-30 ${danger ? "hover:text-error" : "hover:text-fg"} [&>svg]:h-3.5 [&>svg]:w-3.5`}>{children}</button>
);

export function GoalBar() {
  const goal = useChat((s) => s.data.state.goal);
  const [open, setOpen] = useState(false);
  if (!goal || (!goal.objective && !goal.active)) return null;
  const budget = goal.tokenBudget ? Math.min(100, Math.round((goal.tokensUsed / goal.tokenBudget) * 100)) : null;
  const tone = goal.status === "active" ? "text-success" : goal.status === "paused" ? "text-warning" : goal.status === "error" || goal.status === "budget_limited" ? "text-error" : "text-muted";
  const act = (text: string) => void sendPrompt(text, "steer");
  const usage = budget !== null ? `${budget}% of ${formatCount(goal.tokenBudget)} tokens` : `${formatCount(goal.tokensUsed ?? 0)} tokens`;
  const actions = (
    <>
      {goal.status === "active" ? <button className="bh-ghost" title="Pause the goal (/goal pause)" onClick={() => act("/goal pause")}>Pause goal</button> : null}
      {goal.status === "paused" || goal.status === "budget_limited" ? <button className="bh-ghost" title="Resume the goal (/goal resume)" onClick={() => act("/goal resume")}>Resume goal</button> : null}
      <button className="bh-ghost bh-ghost-danger" title="Remove the goal (/goal clear)" onClick={() => act("/goal clear")}>Clear goal</button>
    </>
  );
  return (
    <div className="border-b border-line/70 px-3 py-1 text-[11px]">
      <div className="flex w-full items-center gap-2">
        <button type="button" className={`flex shrink-0 items-center gap-1 font-medium ${tone}`} aria-expanded={open} title="Goal details" onClick={() => setOpen(!open)}>
          <IconTarget /> goal · {String(goal.status).replace("_", " ")}
        </button>
        <span className="hidden min-w-0 flex-1 truncate text-muted sm:block" title={goal.objective}>{goal.objective}</span>
        <span className="hidden shrink-0 text-dim sm:block">{usage}</span>
        <span className="hidden shrink-0 items-center sm:flex">{actions}</span>
        <span className="flex-1 sm:hidden" />
        <button type="button" className="bh-ghost sm:hidden" aria-label="Goal details" onClick={() => setOpen(!open)}>{open ? "Hide" : "Details"}</button>
      </div>
      {open ? (
        <div className="mt-1 space-y-1 sm:hidden">
          <div className="text-muted">{goal.objective}</div>
          <div className="text-dim">{usage}</div>
          <div className="-ml-1 flex gap-1">{actions}</div>
        </div>
      ) : null}
      {goal.lastError ? <div className="mt-1 w-full text-error">{goal.lastError}</div> : null}
    </div>
  );
}

export function SidePane() {
  const side = useChat((s) => s.side);
  const open = useChat((s) => s.sideOpen);
  const [question, setQuestion] = useState("");
  if (!open) return null;
  const running = side.some((t: SideTurn) => t.status === "running");
  return (
    <div className="border-t border-primary/40 bg-panel px-2.5 py-1.5">
      <div className="w-full">
        <div className="mb-1 flex items-center text-xs text-primary">
          <span className="flex-1 font-medium">/btw — side conversation (not added to the session)</span>
          <button className="bh-btn !px-2 !py-0.5" onClick={() => void closeSidePane()}>Close (Esc)</button>
        </div>
        <div className="max-h-64 space-y-2 overflow-auto">
          {side.map((turn) => (
            <div key={turn.id}>
              <div className="text-sm font-medium">{turn.question}</div>
              {turn.answer ? <Markdown text={turn.answer} className="text-sm" /> : null}
              {turn.status === "running" ? <span className="bh-pulse text-xs text-dim">thinking…</span> : null}
              {turn.errorMessage ? <div className="text-sm text-error">{turn.errorMessage}</div> : null}
            </div>
          ))}
        </div>
        <form className="mt-2 flex gap-2" onSubmit={(e) => { e.preventDefault(); if (question.trim() && !running) { void startSideQuestion(question.trim()); setQuestion(""); } }}>
          <input className="bh-input" placeholder="Follow-up question…" value={question} onChange={(e) => setQuestion(e.target.value)} onKeyDown={(e) => { if (e.key === "Escape") { e.stopPropagation(); void closeSidePane(); } }} />
          <button className="bh-btn bh-btn-primary" disabled={running || !question.trim()}>Ask</button>
        </form>
      </div>
    </div>
  );
}
