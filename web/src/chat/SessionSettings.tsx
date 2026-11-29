import { useEffect, useState, type ReactNode } from "react";
import { wire } from "../wire";
import { Modal } from "../panels/ui/Modal";
import { Badge, ErrorLine, Spinner, Toggle } from "../panels/ui/bits";
import { useAsync } from "../panels/useAsync";
import { toast, errorText } from "../panels/toasts";
import { modelLabel } from "./model";
import { setServiceTier, setSessionOption, setThinking, useChat } from "./store";

const LEVELS = ["off", "minimal", "low", "medium", "high", "xhigh", "max"];
const TIERS: [string, string][] = [["default", "Default"], ["auto", "Auto"], ["flex", "Flex"], ["priority", "Priority (fast)"]];

type ChildModel = { selector: string; name: string; allowed: boolean; inherited: boolean };
type ChildPolicy = { modelRules: number | null; inherited: "all" | "unreadable" | number; effort: string | null; models: ChildModel[] };

async function childPolicyCall(method: "GET" | "PUT", sessionFile: string, body?: Record<string, unknown>): Promise<ChildPolicy> {
  const response = await fetch(method === "GET" ? `/api/child-policy?sessionFile=${encodeURIComponent(sessionFile)}` : "/api/child-policy", {
    method,
    credentials: "same-origin",
    headers: { "content-type": "application/json" },
    body: method === "PUT" ? JSON.stringify({ sessionFile, ...body }) : undefined,
  });
  const text = await response.text();
  if (!response.ok) throw new Error(text || response.statusText);
  return JSON.parse(text);
}

const Group = ({ title, children }: { title: string; children: ReactNode }) => (
  <section className="border-b border-line py-2 last:border-0">
    <h3 className="bh-section-title mb-1">{title}</h3>
    {children}
  </section>
);

const Row = ({ label, hint, children }: { label: string; hint?: string; children: ReactNode }) => (
  <div className="flex items-center justify-between gap-4 py-1.5 text-sm">
    <div className="min-w-0">
      <div>{label}</div>
      {hint ? <div className="text-xs text-dim">{hint}</div> : null}
    </div>
    <div className="shrink-0">{children}</div>
  </div>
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
  const [segments, setSegments] = useState(false);
  const thinkingOn = (state.thinkingLevel ?? "off") !== "off";
  // Turning thinking back on restores the level it had before, else medium (or the highest offered).
  const lastLevelKey = `bh.lastThinking.${String(state.sessionId ?? "")}`;
  const setThinkingOn = (on: boolean) => {
    if (!on) {
      if (state.thinkingLevel && state.thinkingLevel !== "off") localStorage.setItem(lastLevelKey, state.thinkingLevel);
      void setThinking("off");
      return;
    }
    const remembered = localStorage.getItem(lastLevelKey);
    const fallback = levels.includes("medium") ? "medium" : levels.filter((l) => l !== "off").pop();
    const level = remembered && levels.includes(remembered) ? remembered : fallback;
    if (level) void setThinking(level);
  };
  const levels: string[] = Array.isArray(state.availableThinkingLevels) && state.availableThinkingLevels.length ? state.availableThinkingLevels : LEVELS;
  const option = (command: Parameters<typeof setSessionOption>[0], payload: Record<string, unknown>) => void setSessionOption(command, payload);

  return (
    <Modal title="Session settings" subtitle="These apply to this session only. Global settings are under Settings at the bottom of the sidebar." size="lg" onClose={onClose}>
      <Group title="Model">
        <Row label="Model"><button className="bh-btn font-mono" onClick={() => { onClose(); onPickModel(); }}>{modelLabel(state)}</button></Row>
        {levels.some((l) => l !== "off") ? (
          <Row label="Thinking" hint="Turn the model's reasoning on or off for this session"><Toggle label="Thinking" checked={thinkingOn} onChange={setThinkingOn} /></Row>
        ) : null}
        <Row label="Thinking level"><Select label="Thinking level" value={state.thinkingLevel ?? "off"} options={levels.map((l) => [l, l])} onChange={(level) => void setThinking(level)} /></Row>
        <Row label="Service tier" hint="Priority is the fast tier, when the model supports it"><Select label="Service tier" value={state.serviceTier ?? "default"} options={TIERS} onChange={(tier) => void setServiceTier(tier === "default" ? null : tier)} /></Row>
        <Row label="Transport"><Select label="Transport" value={state.transport ?? "auto"} options={[["auto", "Auto"], ["sse", "SSE"], ["websocket", "WebSocket"], ["websocket-cached", "WebSocket (cached)"]]} onChange={(transport) => option("set_transport", { transport })} /></Row>
      </Group>
      <Group title="Prompt">
        <Row label="System prompt" hint="The full text the model is told, part by part; edits stay in this session"><button className="bh-btn" onClick={() => setSegments(true)}>Open editor…</button></Row>
      </Group>
      <Group title="Messages">
        <Row label="Steering delivery" hint="Messages sent while the agent works"><Select label="Steering delivery" value={state.steeringMode ?? "one-at-a-time"} options={[["one-at-a-time", "One at a time"], ["all", "All at once"]]} onChange={(mode) => option("set_steering_mode", { mode })} /></Row>
        <Row label="Follow-up delivery" hint="Messages queued until the agent stops"><Select label="Follow-up delivery" value={state.followUpMode ?? "one-at-a-time"} options={[["one-at-a-time", "One at a time"], ["all", "All at once"]]} onChange={(mode) => option("set_follow_up_mode", { mode })} /></Row>
        <Row label="Auto-compaction"><Toggle label="Auto-compaction" checked={!!state.autoCompactionEnabled} onChange={(enabled) => option("set_auto_compaction", { enabled })} /></Row>
        <Row label="Auto-retry"><Toggle label="Auto-retry" checked={state.autoRetryEnabled !== false} onChange={(enabled) => option("set_auto_retry", { enabled })} /></Row>
      </Group>
      <Group title="Subagents">
        <RlmDepth activeSessionId={activeSessionId} />
        {state.sessionFile ? <ChildPolicyRows sessionFile={String(state.sessionFile)} levels={levels} /> : <p className="py-1.5 text-xs text-dim">Subagent policy is available once the session is saved.</p>}
      </Group>
      {segments && <PromptSegmentsDialog activeSessionId={activeSessionId} onClose={() => setSegments(false)} />}
    </Modal>
  );
}

function RlmDepth({ activeSessionId }: { activeSessionId: string }) {
  const status = useAsync(() => wire.call<{ maxDepth?: number; source?: string }>({ type: "get_rlm_max_depth_status", activeSessionId }), [activeSessionId]);
  const [depth, setDepth] = useState("");
  const [global, setGlobal] = useState(false);
  useEffect(() => setDepth(status.data?.maxDepth === undefined ? "" : String(status.data.maxDepth)), [status.data]);
  const save = async () => {
    try {
      await wire.call({ type: "set_rlm_max_depth", activeSessionId, maxDepth: Number(depth), global });
      toast.success(global ? "Max depth set for this session and saved as the global default" : "Max depth set for this session");
      status.reload();
    } catch (reason) {
      toast.error(errorText(reason));
    }
  };
  const changed = depth !== "" && depth !== String(status.data?.maxDepth ?? "");
  return (
    <Row label="Max subagent depth" hint={status.data?.source ? `Currently from: ${status.data.source}` : "How deep subagents may nest"}>
      <div className="flex items-center gap-2">
        <label className="flex items-center gap-1 text-xs text-dim"><input type="checkbox" checked={global} onChange={(e) => setGlobal(e.target.checked)} /> also global default</label>
        <input className="bh-input !w-16" type="number" min={0} aria-label="Max subagent depth" value={depth} onChange={(e) => setDepth(e.target.value)} />
        <button className="bh-btn" disabled={!changed && !global} onClick={() => void save()}>Apply</button>
      </div>
    </Row>
  );
}

function ChildPolicyRows({ sessionFile, levels }: { sessionFile: string; levels: string[] }) {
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
      <Row label="Allowed subagent models" hint="Applies to this session and the subagents it spawns">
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
      <Row label="Subagent thinking level" hint="For newly spawned subagents">
        <Select
          label="Subagent thinking level"
          value={policy.effort ?? ""}
          options={[["", "Inherit"], ...levels.map((l): [string, string] => [l, l])]}
          onChange={(effort) => void run("PUT", { effort: effort || null })}
        />
      </Row>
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
