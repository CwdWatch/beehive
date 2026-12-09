import { useEffect, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { wire } from "../wire";
import { jsonBody, send } from "../wire/http";
import { Modal } from "../panels/ui/Modal";
import { Sheet } from "../panels/ui/Sheet";
import { SettingRow as Row } from "../panels/ui/SettingRow";
import { Disclosure } from "../panels/ui/Disclosure";
import { Badge, ErrorLine, Spinner, Toggle } from "../panels/ui/bits";
import { useAsync } from "../panels/useAsync";
import { toast, errorText } from "../panels/toasts";
import { formatCost, formatCount, modelLabel, usageTotals } from "./model";
import { abortCompaction, compactNow, cycleDetail, setServiceTier, setSessionOption, setThinking, useChat } from "./store";

const LEVELS = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
const TIERS: [string, string][] = [["default", "Default"], ["auto", "Auto"], ["flex", "Flex"], ["priority", "Priority (fast)"]];

type ChildModel = { selector: string; name: string; allowed: boolean; inherited: boolean };
type ChildPolicy = { modelRules: number | null; inherited: "all" | "unreadable" | number; effort: string | null; models: ChildModel[] };

async function childPolicyCall(method: "GET" | "PUT", sessionFile: string, body?: Record<string, unknown>): Promise<ChildPolicy> {
  return method === "GET"
    ? send<ChildPolicy>(`/child-policy?sessionFile=${encodeURIComponent(sessionFile)}`)
    : send<ChildPolicy>("/child-policy", jsonBody("PUT", { sessionFile, ...body }));
}

const Group = ({ title, children }: { title: string; children: ReactNode }) => (
  <section className="border-b border-line py-2 last:border-0">
    <h3 className="bh-section-title mb-1">{title}</h3>
    {children}
  </section>
);

const Select = ({ label, value, options, onChange }: { label: string; value: string; options: [string, string][]; onChange: (v: string) => void }) => (
  <select className="bh-input !w-auto min-w-40" aria-label={label} value={value} onChange={(e) => onChange(e.target.value)}>
    {options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
  </select>
);

/** Everything that applies only to the open session (and, for subagent policy, its family). Global settings live in the sidebar. */
export function SessionSettings({ onClose, onPickModel }: { onClose: () => void; onPickModel: () => void }) {
  const activeSessionId = useChat((s) => s.activeSessionId) ?? "";
  const state = useChat((s) => s.data.state);
  const messages = useChat((s) => s.data.messages);
  const detail = useChat((s) => s.detail);
  const totals = usageTotals(messages);
  const [segments, setSegments] = useState(false);
  const [advancedTarget, setAdvancedTarget] = useState<HTMLDivElement | null>(null);
  const levels: string[] = Array.isArray(state.availableThinkingLevels) && state.availableThinkingLevels.length ? state.availableThinkingLevels : LEVELS;
  const option = (command: Parameters<typeof setSessionOption>[0], payload: Record<string, unknown>) => setSessionOption(command, payload);

  return (
    <Sheet title="Session settings" onClose={onClose}>
      <div className="flex items-center gap-2 border-b border-line pb-2 text-xs text-dim">
        <span className="flex-1">{formatCount(totals.input)} in · {formatCount(totals.output)} out · {formatCost(totals.cost)}</span>
        {state.isCompacting ? <button type="button" className="bh-btn" onClick={() => void abortCompaction()}>Stop compaction</button> : <button type="button" className="bh-btn" onClick={() => { onClose(); void compactNow(); }}>Compact</button>}
        <button type="button" className="bh-btn" title="Transcript detail" onClick={cycleDetail}>Detail {["▫", "◪", "▣"][detail]}</button>
      </div>
      <Group title="Model">
        <Row label="Model"><button className="bh-btn font-mono" onClick={() => { onClose(); onPickModel(); }}>{modelLabel(state)}</button></Row>
        <Row label="Thinking">{(save) => <Select label="Thinking" value={state.thinkingLevel ?? "off"} options={levels.map((l) => [l, l])} onChange={(level) => save(setThinking(level))} />}</Row>
        <Row label="Service tier">{(save) => <Select label="Service tier" value={state.serviceTier ?? "default"} options={TIERS} onChange={(tier) => save(setServiceTier(tier))} />}</Row>
      </Group>
      <Group title="Subagents">
        <RlmDepth activeSessionId={activeSessionId} />
        {state.sessionFile ? <ChildPolicyRows sessionFile={String(state.sessionFile)} levels={levels} advancedTarget={advancedTarget} /> : null}
      </Group>
      <Disclosure label="Advanced" storageKey="bh.sessionAdvanced">
        <div ref={setAdvancedTarget} />
        <Group title="Model">
        <Row label="Transport">{(save) => <Select label="Transport" value={state.transport ?? "auto"} options={[["auto", "Auto"], ["sse", "SSE"], ["websocket", "WebSocket"], ["websocket-cached", "WebSocket (cached)"]]} onChange={(transport) => save(option("set_transport", { transport }))} />}</Row>
      </Group>
      <Group title="Prompt">
        <Row label="System prompt"><button className="bh-btn" onClick={() => setSegments(true)}>Open editor…</button></Row>
      </Group>
      <Group title="Messages">
        <Row label="Steering delivery">{(save) => <Select label="Steering delivery" value={state.steeringMode ?? "one-at-a-time"} options={[["one-at-a-time", "One at a time"], ["all", "All at once"]]} onChange={(mode) => save(option("set_steering_mode", { mode }))} />}</Row>
        <Row label="Follow-up delivery">{(save) => <Select label="Follow-up delivery" value={state.followUpMode ?? "one-at-a-time"} options={[["one-at-a-time", "One at a time"], ["all", "All at once"]]} onChange={(mode) => save(option("set_follow_up_mode", { mode }))} />}</Row>
        <Row label="Auto-compaction">{(save) => <Toggle label="Auto-compaction" checked={!!state.autoCompactionEnabled} onChange={(enabled) => save(option("set_auto_compaction", { enabled }))} />}</Row>
        <Row label="Auto-retry">{(save) => <Toggle label="Auto-retry" checked={state.autoRetryEnabled !== false} onChange={(enabled) => save(option("set_auto_retry", { enabled }))} />}</Row>
      </Group>
      </Disclosure>
      {segments && <PromptSegmentsDialog activeSessionId={activeSessionId} onClose={() => setSegments(false)} />}
    </Sheet>
  );
}

function RlmDepth({ activeSessionId }: { activeSessionId: string }) {
  const status = useAsync(() => wire.call<{ maxDepth?: number; source?: string }>({ type: "get_rlm_max_depth_status", activeSessionId }), [activeSessionId]);
  const [depth, setDepth] = useState("");
  const [global, setGlobal] = useState(false);
  useEffect(() => setDepth(status.data?.maxDepth === undefined ? "" : String(status.data.maxDepth)), [status.data]);
  const save = async () => {
    await wire.call({ type: "set_rlm_max_depth", activeSessionId, maxDepth: Number(depth), global });
    status.reload();
  };
  const changed = depth !== "" && depth !== String(status.data?.maxDepth ?? "");
  return (
    <Row label="Max subagent depth">{(saveRow) =>
      <div className="flex flex-col items-end gap-1">
        <div className="flex items-center gap-2"><input className="bh-input !w-16" type="number" min={0} aria-label="Max subagent depth" value={depth} onChange={(e) => setDepth(e.target.value)} onBlur={() => { if (changed) saveRow(save()); }} onKeyDown={(e) => { if (e.key === "Enter") e.currentTarget.blur(); }} /></div>
        <label className="flex items-center gap-1 text-xs text-dim"><input type="checkbox" checked={global} onChange={(e) => { setGlobal(e.target.checked); if (e.target.checked && depth !== "") { saveRow(wire.call({ type: "set_rlm_max_depth", activeSessionId, maxDepth: Number(depth), global: true })); } }} /> Make default for new sessions</label>
      </div>}
    </Row>
  );
}

function ChildPolicyRows({ sessionFile, levels, advancedTarget }: { sessionFile: string; levels: string[]; advancedTarget: HTMLDivElement | null }) {
  const [policy, setPolicy] = useState<ChildPolicy>();
  const [error, setError] = useState("");
  const [editing, setEditing] = useState(false);
  const [checked, setChecked] = useState<Set<string>>(new Set());
  const [filter, setFilter] = useState("");
  const run = async (method: "GET" | "PUT", body?: Record<string, unknown>) => {
    try {
      const next = await childPolicyCall(method, sessionFile, body);
      setPolicy(next);
      setError("");
      return next;
    } catch (reason) {
      setError(errorText(reason));
      return undefined;
    }
  };
  useEffect(() => void run("GET"), [sessionFile]); // eslint-disable-line react-hooks/exhaustive-deps

  if (error && !policy) return <ErrorLine>{error}</ErrorLine>;
  if (!policy) return <Spinner label="Loading subagent policy" />;

  const inheritedText = policy.inherited === "all" ? "all models" : policy.inherited === "unreadable" ? "the global list (unreadable)" : `the global list (${policy.inherited} rule${policy.inherited === 1 ? "" : "s"})`;
  const summary = policy.modelRules === null ? `Inherits ${inheritedText}` : policy.modelRules === 0 ? "All models" : `${policy.modelRules} selected`;
  const startEdit = () => {
    setChecked(new Set(policy.models.filter((m) => m.allowed).map((m) => m.selector)));
    setFilter("");
    setEditing(true);
  };
  const shown = policy.models.filter((m) => `${m.selector} ${m.name}`.toLowerCase().includes(filter.toLowerCase()));
  const saveModels = async (models: string[] | null) => {
    if (await run("PUT", { models })) {
      setEditing(false);
      toast.success("Subagent models saved for this session family");
    }
  };

  return (
    <>
      <Row label="Allowed subagent models">
        <div className="flex items-center gap-2"><Badge>{summary}</Badge><button className="bh-btn" onClick={() => (editing ? setEditing(false) : startEdit())}>{editing ? "Cancel" : "Edit…"}</button></div>
      </Row>
      {editing ? (
        <div className="mb-2 rounded border border-line bg-surface p-2">
          <input className="bh-input mb-2" placeholder="Filter models…" value={filter} onChange={(e) => setFilter(e.target.value)} autoFocus />
          <ul className="max-h-64 overflow-y-auto text-[12px]">
            {shown.map((m) => (
              <li key={m.selector}>
                <label className="flex cursor-pointer items-center gap-2 rounded px-1 py-0.5 hover:bg-selected">
                  <input type="checkbox" checked={checked.has(m.selector)} onChange={(e) => setChecked((prev) => { const next = new Set(prev); if (e.target.checked) next.add(m.selector); else next.delete(m.selector); return next; })} />
                  <span className="font-mono">{m.selector}</span>
                  <span className="truncate text-dim">{m.name}</span>
                  {!m.inherited ? <span className="ml-auto text-[10px] text-warning" title="Not allowed by the global list">outside global</span> : null}
                </label>
              </li>
            ))}
          </ul>
          <div className="mt-2 flex flex-wrap justify-end gap-2">
            <button className="bh-btn" onClick={() => void saveModels(null)}>Inherit global</button>
            <button className="bh-btn" onClick={() => void saveModels([])}>Allow all</button>
            <button className="bh-btn bh-btn-primary" disabled={checked.size === 0} onClick={() => void saveModels([...checked])}>Save {checked.size} selected</button>
          </div>
        </div>
      ) : null}
      {advancedTarget ? createPortal(<Row label="Subagent thinking level">{(save) =>
        <Select
          label="Subagent thinking level"
          value={policy.effort ?? ""}
          options={[["", "Inherit"], ...levels.map((l): [string, string] => [l, l])]}
          onChange={(effort) => save(run("PUT", { effort: effort || null }).then((result) => { if (!result) throw new Error("Could not save subagent thinking level"); }))}
        />}
      </Row>, advancedTarget) : null}
      <ErrorLine>{error}</ErrorLine>
    </>
  );
}

type Segment = { name: string; body: string; state: "default" | "modified" | "removed" | "added" };

const segmentName = (raw: string) => raw.toLowerCase().replace(/[^a-z0-9_]+/g, "_").replace(/^_+/, "").slice(0, 80);

/** The session's system prompt in reading order: one labeled, editable block per named part. Edits are saved per part and apply to this session only. */
function PromptSegmentsDialog({ activeSessionId, onClose }: { activeSessionId: string; onClose: () => void }) {
  const [segments, setSegments] = useState<Segment[]>();
  const [error, setError] = useState("");
  const [addError, setAddError] = useState("");
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const [open, setOpen] = useState<Set<string>>(new Set());
  const toggle = (name: string) => setOpen((prev) => { const next = new Set(prev); if (!next.delete(name)) next.add(name); return next; });
  const [added, setAdded] = useState({ name: "", body: "" });
  const call = async (edit?: Record<string, unknown>): Promise<string | undefined> => {
    try {
      const data = await wire.call({ type: "session_prompt_segments", activeSessionId, edit });
      setSegments(Array.isArray(data) ? data : data?.segments ?? []);
      return undefined;
    } catch (reason) {
      return errorText(reason);
    }
  };
  const edit = async (op: Record<string, unknown>) => {
    const failure = await call(op);
    setError(failure ?? "");
    return !failure;
  };
  useEffect(() => void call().then((failure) => setError(failure ?? "")), []); // eslint-disable-line react-hooks/exhaustive-deps
  const addName = segmentName(added.name);
  const add = async () => {
    const failure = await call({ op: "add", name: addName, body: added.body });
    setAddError(failure ?? "");
    if (!failure) setAdded({ name: "", body: "" });
  };
  const changed = segments?.filter((segment) => segment.state !== "default").length ?? 0;
  return (
    <Modal title="System prompt" subtitle="Parts in the order the model reads them. Edits apply to this session only." size="lg" onClose={onClose}>
      <div className="flex flex-col gap-3">
        <ErrorLine>{error}</ErrorLine>
        {!segments && !error && <Spinner />}
        {segments ? (
          <div className="flex items-center gap-2 text-xs text-dim">
            <span>{segments.length} parts · {segments.reduce((n, segment) => n + (segment.state === "removed" ? 0 : segment.body.length), 0).toLocaleString()} characters{changed ? ` · ${changed} changed from the default` : ""}</span>
            <button className="bh-btn ml-auto px-2! py-1!" onClick={() => setOpen(open.size ? new Set() : new Set(segments.map((segment) => segment.name)))}>{open.size ? "Collapse all" : "Expand all"}</button>
          </div>
        ) : null}
        {segments?.map((segment, index) => {
          const draft = drafts[segment.name];
          const dirty = draft !== undefined && draft !== segment.body;
          const removed = segment.state === "removed";
          const isOpen = open.has(segment.name) || dirty;
          return (
            <section key={segment.name} className={`bh-card flex flex-col gap-2 p-3 ${removed ? "opacity-60" : ""}`}>
              <div className="flex items-center gap-2">
                <button type="button" className="flex min-w-0 flex-1 items-center gap-2 text-left" aria-expanded={isOpen} onClick={() => toggle(segment.name)}>
                  <span className="w-4 text-xs text-dim tabular-nums">{index + 1}</span>
                  <span className="text-dim">{isOpen ? "▾" : "▸"}</span>
                  <span className="truncate font-mono text-sm">{segment.name}</span>
                  <span className="shrink-0 text-xs text-dim max-sm:hidden">{segment.body.length.toLocaleString()} chars</span>
                </button>
                {segment.state !== "default" ? <Badge tone={removed ? "error" : "warning"}>{segment.state === "removed" ? "removed from prompt" : segment.state}</Badge> : null}
                <span className="ml-auto flex shrink-0 gap-1">
                  {segment.state === "modified" || removed ? <button className="bh-btn px-2! py-1!" onClick={() => void edit({ op: "reset", name: segment.name }).then((ok) => ok && setDrafts(({ [segment.name]: _, ...rest }) => rest))}>{removed ? "Restore" : "Reset to default"}</button> : null}
                  {!removed ? <button className="bh-btn bh-btn-danger px-2! py-1!" onClick={() => void edit({ op: "remove", name: segment.name })}>Remove</button> : null}
                </span>
              </div>
              {isOpen ? <textarea
                className="bh-input min-h-20! font-mono text-xs"
                rows={Math.min(24, Math.max(3, (draft ?? segment.body).split("\n").length))}
                aria-label={`${segment.name} body`}
                readOnly={removed}
                value={draft ?? segment.body}
                onChange={(e) => setDrafts((prev) => ({ ...prev, [segment.name]: e.target.value }))}
              /> : <button type="button" className="truncate text-left font-mono text-xs text-dim" onClick={() => toggle(segment.name)}>{(() => { const lines = segment.body.split("\n").filter((line) => line.trim()); return lines.find((line) => !line.startsWith("#")) ?? lines[0] ?? ""; })()}</button>}
              {dirty ? (
                <div className="flex justify-end gap-2">
                  <button className="bh-btn" onClick={() => setDrafts(({ [segment.name]: _, ...rest }) => rest)}>Discard</button>
                  <button className="bh-btn bh-btn-primary" onClick={() => void edit({ op: "replace", name: segment.name, body: draft }).then((ok) => ok && setDrafts(({ [segment.name]: _, ...rest }) => rest))}>Save</button>
                </div>
              ) : null}
            </section>
          );
        })}
        <section className="bh-card flex flex-col gap-2 p-3">
          <span className="text-sm">Add a part at the end of the prompt</span>
          <input className="bh-input font-mono" aria-label="New part name" placeholder="name, e.g. project_rules" value={added.name} onChange={(e) => setAdded({ ...added, name: e.target.value })} />
          {added.name && addName !== added.name ? <span className="text-xs text-dim">Saved as <span className="font-mono">{addName || "…"}</span> (lowercase letters, digits, underscores)</span> : null}
          <textarea className="bh-input min-h-16! font-mono text-xs" aria-label="New part body" placeholder="Text the model should read" value={added.body} onChange={(e) => setAdded({ ...added, body: e.target.value })} />
          <ErrorLine>{addError}</ErrorLine>
          <button className="bh-btn bh-btn-primary self-end" disabled={!addName || !added.body.trim()} onClick={() => void add()}>Add part</button>
        </section>
      </div>
    </Modal>
  );
}

/** Session-scoped model rows: thinking level and service tier straight from the attached session. */
