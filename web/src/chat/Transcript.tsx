import { Fragment, memo, useEffect, useMemo, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { fmtDuration } from "../panels/ui/format";
import { Markdown } from "./markdown";
import { AgentMail } from "./AgentMail";
import { Images, ToolCard, resultView } from "./tools";
import { formatCount, groupToolRuns, inboxReadAfter, assistantText, counterpartName, parseSkillBlock, resultsById, textOfContent, type Block, type Msg, type SessionData } from "./model";
import { abortRetry, loadOlder, useChat, type DetailLevel } from "./store";

// Only the newest messages are rendered at first; scrolling up reveals more, so opening a long session stays fast.
const WINDOW = 80;

// Stable across store updates that replace message objects, so rows never remount.
const keyOf = (m: Msg, index: number): string => String(m.key ?? `${index}:${m.role}:${(m as any).timestamp ?? ""}`);

const THINKING_COLOR: Record<string, string> = { off: "text-dim", minimal: "text-info", low: "text-info", medium: "text-muted", high: "text-muted", xhigh: "text-error", max: "text-error" };

function Collapsible({ title, open: initial, children, tone = "text-muted" }: { title: ReactNode; open: boolean; children: ReactNode; tone?: string }) {
  const [override, setOverride] = useState<boolean | null>(null);
  const open = override ?? initial;
  return (
    <div>
      <button type="button" className={`flex items-center gap-1.5 font-mono text-[11px] ${tone} hover:text-fg`} aria-expanded={open} onClick={() => setOverride(!open)}>
        <span className={`w-2.5 transition-transform ${open ? "rotate-90" : ""}`} aria-hidden>›</span>
        {title}
      </button>
      {open ? <div className="mt-0.5 border-l border-line pl-2.5">{children}</div> : null}
    </div>
  );
}

function UserRow({ message }: { message: Msg }) {
  const blocks: Block[] = Array.isArray(message.content) ? message.content : [{ type: "text", text: String(message.content ?? "") }];
  const text = textOfContent(blocks);
  const skill = parseSkillBlock(text);
  return (
    <div className="mb-2 mt-4 ml-auto max-w-[85%] rounded-md bg-user-msg">
      <div className="flex gap-2 px-2.5 py-1.5">
        
        <div className="min-w-0 flex-1">
        {skill ? (
          <>
            <Collapsible title={<>skill <b className="font-mono">{skill.name}</b></>} open={false} tone="text-muted">
              <div className="mb-1 font-mono text-[11px] text-dim">{skill.location}</div>
              <Markdown text={skill.content} className="text-sm" />
            </Collapsible>
            {skill.userMessage ? <div className="whitespace-pre-wrap break-words">{skill.userMessage}</div> : null}
          </>
        ) : text.startsWith("/") ? (
          <div className="whitespace-pre-wrap break-words"><span className="font-semibold text-fg">{text.split(/\s/)[0]}</span>{text.slice(text.split(/\s/)[0].length)}</div>
        ) : (
          <div className="whitespace-pre-wrap break-words">{text}</div>
        )}
        <Images blocks={blocks} />
        </div>
      </div>
    </div>
  );
}

function AssistantBody({ message, results, data, detail, streaming }: { message: Msg; results: Map<string, Msg>; data: SessionData; detail: DetailLevel; streaming: boolean }) {
  const level = String(data.state.thinkingLevel ?? "medium");
  const blocks: Block[] = Array.isArray(message.content) ? message.content : [];
  const error = message.stopReason === "error" ? message.errorMessage : message.stopReason === "aborted" ? "Interrupted" : null;
  const block = providerBlock(message);
  if (block) return <ProviderBlockCard message={message} block={block} />;
  return (
    <div className="relative my-1.5 flex flex-col gap-1.5 pl-[1.15rem]">
      {blocks.map((block, i) => {
        if (block.type === "text") return block.text ? <div key={i}><Markdown text={block.text} /></div> : null;
        if (block.type === "thinking")
          return block.thinking ? (
            <Collapsible key={i} title={<span className={THINKING_COLOR[level] ?? "text-muted"}>thinking</span>} open={detail >= 1 || (streaming && i === blocks.length - 1)}>
              <div className="whitespace-pre-wrap text-[12px] italic text-[#8b8b94]">{block.thinking}</div>
            </Collapsible>
          ) : null;
        if (block.type === "toolCall") {
          const id = block.id ?? "";
          const result = results.get(id);
          return <ToolCard key={block.id ?? i} call={block as unknown as { id: string; name: string; arguments?: any }} exec={data.tools[id]} result={result ? resultView(result) : null} detail={detail} />;
        }
        return null;
      })}
      {error ? <div className={`rounded border px-2 py-1 text-[12px] ${message.stopReason === "error" ? "border-error/40 bg-tool-error text-error" : "border-warning/30 text-warning"}`}>{error}</div> : null}
      {!streaming && message.role === "assistant" && assistantText(message) ? <CopyButton text={assistantText(message)} /> : null}
    </div>
  );
}

type BlockDiagnostic = { error?: { name?: string; message?: string }; details?: Record<string, unknown> };

/** The provider-block diagnostic of an assistant message (a refusal or safety rejection), if any. */
function providerBlock(message: Msg): BlockDiagnostic | null {
  const diagnostics = (message as { diagnostics?: (BlockDiagnostic & { type?: string })[] }).diagnostics ?? [];
  return diagnostics.find((d) => d.type === "provider_stream_failure" && (d.details?.kind === "refusal" || d.details?.kind === "safety")) ?? null;
}

/** A blocked reply: what the provider said, shown to the user only. The agent saw just the placeholder. */
function ProviderBlockCard({ message, block }: { message: Msg; block: BlockDiagnostic }) {
  const d = block.details ?? {};
  // Anthropic sends the refusal's details next to its stop reason (e.g. under `stop_details`).
  const refusalRaw = (d.refusal ?? {}) as Record<string, any>;
  const refusal: Record<string, any> = typeof refusalRaw.stop_details === "object" && refusalRaw.stop_details ? refusalRaw.stop_details : refusalRaw;
  const rows: [string, unknown][] = [
    ["Refusal type", refusal.type],
    ["Category", refusal.category],
    ["Explanation", refusal.explanation],
    ["Kind", d.kind],
    ["Provider error type", d.providerErrorType],
    ["HTTP status", d.status],
    ["Stop reason", d.stopReasonRaw],
    ["Request id", d.requestId],
    ["Response id", (message as { responseId?: string }).responseId],
    ["Model", `${message.provider ?? "?"}/${message.model ?? "?"}`],
    ["Error", block.error?.name],
  ];
  const message_ = String(d.message ?? block.error?.message ?? "");
  return (
    <div className="my-1.5 pl-[1.15rem]">
      <div className="rounded border border-warning/40 bg-panel text-[12px]">
        <div className="flex items-center gap-2 border-b border-line px-2 py-1 text-warning">
          <span className="font-semibold">Provider blocked this request</span>
          <span className="ml-auto text-dim" title="The agent only sees that the provider declined">hidden from the agent</span>
        </div>
        <div className="space-y-1.5 px-2 py-1.5">
          {message_ ? <div className="whitespace-pre-wrap text-fg">{message_}</div> : null}
          <dl className="grid grid-cols-[max-content_1fr] gap-x-3 gap-y-0.5 font-mono text-[11px]">
            {rows.filter(([, v]) => v !== undefined && v !== null && v !== "").map(([k, v]) => (
              <Fragment key={k}><dt className="text-dim">{k}</dt><dd className="break-all text-muted">{String(v)}</dd></Fragment>
            ))}
          </dl>
          {d.refusal && !refusal.type && !refusal.category && !refusal.explanation ? (
            <pre className="bh-pre whitespace-pre-wrap text-[11px] text-muted">{JSON.stringify(d.refusal, null, 2)}</pre>
          ) : null}
          {d.blockedText ? (
            <Collapsible title={<span className="text-muted">what the model had written</span>} open={false}>
              <div className="whitespace-pre-wrap text-muted">{String(d.blockedText)}</div>
            </Collapsible>
          ) : null}
          {d.raw ? (
            <Collapsible title={<span className="text-muted">raw provider response</span>} open={false}>
              <pre className="bh-pre max-h-72 overflow-auto whitespace-pre-wrap text-[11px] text-muted">{String(d.raw)}</pre>
            </Collapsible>
          ) : null}
        </div>
      </div>
    </div>
  );
}

function CopyButton({ text }: { text: string }) {
  const [done, setDone] = useState(false);
  return (
    <button
      type="button"
      className="absolute right-0 top-0 rounded bg-bg/80 px-1 text-[11px] text-dim opacity-0 transition-opacity hover:text-fg focus-visible:opacity-100 group-hover:opacity-100"
      onClick={() => void navigator.clipboard?.writeText(text).then(() => { setDone(true); window.setTimeout(() => setDone(false), 1200); })}
    >
      {done ? "Copied" : "Copy"}
    </button>
  );
}

function StatusRow({ kind, children }: { kind: string; children: ReactNode }) {
  const cls = kind === "error" ? "text-error" : kind === "warning" ? "text-warning" : "text-muted";
  return <div className={`my-1.5 whitespace-pre-wrap break-words pl-[1.15rem] font-mono text-[11.5px] ${cls}`}>{children}</div>;
}

function BashRow({ m }: { m: Msg }) {
  const [open, setOpen] = useState(false);
  const failed = m.exitCode !== 0 && m.exitCode != null;
  return (
    <div className={`my-1.5 overflow-hidden rounded-md border ${failed ? "border-error/40 bg-tool-error" : "border-line bg-tool-success"}`}>
      <button type="button" className="flex w-full items-center gap-2 px-2 py-1 text-left font-mono text-[12px]" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span className="font-semibold text-muted">!</span>
        <code className="min-w-0 flex-1 truncate">{m.command}</code>
        {m.excludeFromContext ? <span className="text-[11px] text-dim">not in context</span> : null}
        <span className={`text-[11px] ${failed ? "text-error" : "text-dim"}`}>{m.cancelled ? "cancelled" : m.exitCode != null ? `exit ${m.exitCode}` : ""}</span>
      </button>
      {open || (m.output && m.output.length < 400) ? (
        <pre className="bh-pre max-h-96 overflow-auto whitespace-pre-wrap break-words border-t border-line !rounded-none px-2 text-[12px] text-muted">{m.output}{m.truncated && m.fullOutputPath ? `\n[truncated — full output: ${m.fullOutputPath}]` : ""}</pre>
      ) : null}
    </div>
  );
}

const STATUS_CUSTOM = new Set(["provider_retry_outcome", "model_prompt_error", "skill_problems", "compaction_outcome", "session_slash_command_result"]);
const INJECTED_CUSTOM = new Set(["heartbeat_prompt", "goal_context", "ipython_state_restored", "python_skills_unavailable"]);

function CustomRow({ m, detail }: { m: Msg; detail: DetailLevel }) {
  if (m.display === false) return null;
  const text = textOfContent(m.content);
  const type = String(m.customType ?? "");
  const d = m.details ?? {};
  if (type === "session_slash_command") return <UserRow message={{ role: "user", content: text }} />;
  if (STATUS_CUSTOM.has(type)) {
    const ok = d.success === true || d.outcome === "skipped";
    return <StatusRow kind={type === "model_prompt_error" || type === "skill_problems" || d.outcome === "skipped" ? "warning" : ok || type === "session_slash_command_result" ? "info" : "error"}>{text}</StatusRow>;
  }
  if (type === "agent_message" || type === "rlm_child_failure" || type === "rlm_child_terminal_notice") {
    const child = type === "agent_message" ? undefined : (d.sessionName as string | undefined) ?? /child:([^\]\s]+)\]/.exec(text)?.[1];
    const who = child ?? counterpartName(d.from);
    return <AgentMail direction="received" who={who} message={type === "agent_message" ? String(d.message ?? text) : text} />;
  }
  if (type === "inbox_notice") return <InboxNoticeRow m={m} text={text} />;
  if (type === "async_bash_completion")
    return (
      <Collapsible title={<>background shell finished{d.exitCode != null ? ` (exit ${d.exitCode})` : ""}</>} open={detail >= 2}>
        <pre className="bh-pre whitespace-pre-wrap text-[12px] text-muted">{text}</pre>
      </Collapsible>
    );
  if (INJECTED_CUSTOM.has(type))
    return (
      <Collapsible title={<>{type.replace(/_/g, " ")}</>} open={detail >= 2} tone="text-dim">
        <Markdown text={text} className="text-sm" />
      </Collapsible>
    );
  if (type === "refinement_outcome")
    return (
      <div className="my-1 ml-[1.15rem] rounded-md border border-line bg-panel px-2 py-1 text-[13px]">
        <div className="mb-1 text-[11px] uppercase tracking-wide text-muted">Refinement</div>
        <Markdown text={text} />
      </div>
    );
  return (
    <div className="my-1 ml-[1.15rem] rounded border-l-2 border-line bg-panel px-2 py-1 text-[13px]">
      <div className="mb-1 text-[11px] font-semibold text-muted">[{type}]</div>
      <Markdown text={text} />
    </div>
  );
}

function InboxNoticeRow({ m, text }: { m: Msg; text: string }) {
  const [open, setOpen] = useState(false);
  const messages = useChat((s) => s.data.messages);
  const read = useMemo(() => (open ? inboxReadAfter(messages, m) : null), [open, messages, m]);
  return (
    <div className="my-1 pl-[1.15rem] font-mono text-[11px] text-dim">
      <button type="button" className="flex w-full min-w-0 items-center gap-1.5 text-left hover:text-fg" aria-expanded={open} onClick={() => setOpen(!open)}>
        <span className={`w-2.5 shrink-0 transition-transform ${open ? "rotate-90" : ""}`} aria-hidden>›</span>
        <span className="truncate">{text.replace(/^\[inbox ([^\]]*)\]\s*/, "inbox $1 · ").replace(/\s*rlm\.inbox\.read\(\)\s*$/, "")}</span>
      </button>
      {open ? (
        <pre className="bh-pre mt-0.5 max-h-96 overflow-auto whitespace-pre-wrap border-l border-line pl-2.5 text-[12px] text-muted">{read ?? `${text}\n\n(not read yet)`}</pre>
      ) : null}
    </div>
  );
}

function SummaryRow({ title, m }: { title: string; m: Msg }) {
  return (
    <div className="my-2 border-y border-primary/30 bg-panel/60 px-2 py-0.5">
      <Collapsible title={<span className="text-muted">◆ {title}{m.tokensBefore ? ` · ${formatCount(m.tokensBefore)} tokens before` : ""}</span>} open={false}>
        {m.customInstructions ? <div className="mb-1 text-xs text-dim">focus: {m.customInstructions}</div> : null}
        <Markdown text={String(m.summary ?? "")} className="text-sm" />
      </Collapsible>
    </div>
  );
}

type RowProps = { m: Msg; results: Map<string, Msg>; data: SessionData; detail: DetailLevel };

const toolIds = (m: Msg): string[] => (Array.isArray(m.content) ? m.content.filter((b: Block) => b.type === "toolCall" && b.id).map((b: Block) => String(b.id)) : []);

/** A row re-renders only when its own message, its tool results/executions, the detail level or the thinking level change, not on every stream delta elsewhere. */
const sameRow = (a: RowProps, b: RowProps): boolean =>
  a.m === b.m &&
  a.detail === b.detail &&
  a.data.state.thinkingLevel === b.data.state.thinkingLevel &&
  (a.m.role !== "assistant" || toolIds(a.m).every((id) => a.results.get(id) === b.results.get(id) && a.data.tools[id] === b.data.tools[id]));

const Row = memo(function Row({ m, results, data, detail }: RowProps) {
  switch (m.role) {
    case "user":
      return <UserRow message={m} />;
    case "assistant":
      return <div className="group relative"><AssistantBody message={m} results={results} data={data} detail={detail} streaming={false} /></div>;
    case "toolResult":
      return null;
    case "bashExecution":
      return <BashRow m={m} />;
    case "custom":
      return <CustomRow m={m} detail={detail} />;
    case "compactionSummary":
      return <SummaryRow title="Context compacted" m={m} />;
    case "branchSummary":
      return <SummaryRow title="Branch summary" m={m} />;
    case "_status":
      return <StatusRow kind={m.kind}>{m.text}</StatusRow>;
    default:
      return null;
  }
}, sameRow);

function Working({ data }: { data: SessionData }) {
  const [, tick] = useState(0);
  useEffect(() => {
    const id = window.setInterval(() => tick((n) => n + 1), 1000);
    return () => window.clearInterval(id);
  }, []);
  const { retry, compaction, userBash } = data;
  return (
    <div className="space-y-1 pl-[1.15rem]">
      {userBash?.running ? (
        <div className="overflow-hidden rounded border-l-2 border-primary bg-tool-pending">
          <div className="flex items-center gap-2 px-3 py-2 text-[13px]"><span className="bh-pulse text-primary">$</span><code className="flex-1 truncate font-mono">{userBash.command}</code></div>
          {userBash.output ? <pre className="bh-pre max-h-72 overflow-auto whitespace-pre-wrap border-t border-line px-3 py-2 text-[12px] text-muted">{userBash.output}</pre> : null}
        </div>
      ) : null}
      {compaction?.active ? (
        <div className="rounded border-l-2 border-primary bg-panel px-2 py-1 text-[13px]">
          <div className="bh-pulse text-primary">◆ Compacting context… <span className="text-dim">({compaction.reason})</span></div>
          {compaction.summary ? <div className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap text-xs text-muted">{compaction.summary}</div> : null}
        </div>
      ) : null}
      {retry ? (
        <div role="status" className="flex flex-wrap items-center gap-2 rounded border-l-2 border-warning bg-panel px-2 py-1 text-[13px] text-warning">
          <span className="bh-pulse">↻</span>
          <span className="min-w-0 flex-1">
            Retry {retry.attempt}/{retry.maxAttempts}
            {retry.backupModel ? ` on ${retry.backupModel}` : ""} in {fmtDuration(Math.max(0, retry.delayMs - (Date.now() - retry.startedAt)))} — {retry.errorMessage}
          </span>
          <button className="bh-btn" onClick={() => void abortRetry()}>Cancel retry</button>
        </div>
      ) : null}
      {data.state.isStreaming && !compaction?.active ? (
        <div className="flex items-center gap-2 font-mono text-[11px] text-dim" aria-live="polite">
          <span className="bh-spin" /> Working{data.turnStartedAt ? ` · ${fmtDuration(Date.now() - data.turnStartedAt)}` : ""}
        </div>
      ) : null}
    </div>
  );
}

export function Transcript() {
  const data = useChat((s) => s.data);
  const detail = useChat((s) => s.detail);
  const loadingOlder = useChat((s) => s.loadingOlder);
  const ref = useRef<HTMLDivElement>(null);
  const [stick, setStick] = useState(true);
  const stickRef = useRef(true);
  const results = useMemo(() => resultsById(data.messages), [data.messages]);
  // The first rendered message is anchored by identity so new messages and prepended history do not shift the window.
  const [anchor, setAnchor] = useState<Msg | undefined>(() => data.messages[Math.max(0, data.messages.length - WINDOW)]);
  const found = anchor ? data.messages.indexOf(anchor) : -1;
  const hidden = found >= 0 ? found : Math.max(0, data.messages.length - WINDOW);
  const heightBefore = useRef<number | null>(null);
  const reveal = () => {
    heightBefore.current = ref.current?.scrollHeight ?? null;
    setAnchor(data.messages[Math.max(0, hidden - WINDOW)]);
  };
  useLayoutEffect(() => {
    const el = ref.current;
    if (el && heightBefore.current !== null) el.scrollTop += el.scrollHeight - heightBefore.current;
    heightBefore.current = null;
  }, [hidden]);

  const toBottom = (smooth = false) => {
    const el = ref.current;
    if (el) el.scrollTo({ top: el.scrollHeight, behavior: smooth ? "smooth" : "auto" });
  };

  useLayoutEffect(() => {
    if (stickRef.current) toBottom();
  });

  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const inner = el.firstElementChild;
    if (!inner) return;
    const observer = new ResizeObserver(() => stickRef.current && toBottom());
    observer.observe(inner);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    const onJump = () => { stickRef.current = true; setStick(true); toBottom(true); };
    window.addEventListener("bh:chat-follow", onJump);
    return () => window.removeEventListener("bh:chat-follow", onJump);
  }, []);

  const live = data.live;
  const foldLive = !!live && Array.isArray(live.content) && live.content.every((b: Block) => b.type === "thinking" || b.type === "toolCall" || (b.type === "text" && !b.text?.trim()));
  const visible = data.messages.slice(hidden);
  const groups = groupToolRuns(foldLive ? [...visible, live] : visible);
  const busy = !!data.state.isStreaming;

  const onScroll = () => {
    const el = ref.current!;
    const near = el.scrollHeight - el.scrollTop - el.clientHeight < 80;
    if (near !== stickRef.current) {
      stickRef.current = near;
      setStick(near);
    }
    if (el.scrollTop < 200 && hidden > 0) {
      reveal();
    } else if (el.scrollTop < 200 && data.historyBeforeEntryId && !loadingOlder) {
      const before = el.scrollHeight;
      void loadOlder().then(() => requestAnimationFrame(() => { el.scrollTop += el.scrollHeight - before; }));
    }
  };

  return (
    <div className="relative min-h-0 flex-1">
      <div ref={ref} onScroll={onScroll} className="h-full overflow-y-auto overscroll-contain" role="log" aria-label="Conversation">
        <div className="mx-auto w-full max-w-[820px] px-3 py-2">
          {hidden > 0 ? (
            <button className="mx-auto mb-3 block text-xs text-dim hover:text-fg" onClick={reveal}>Show {Math.min(hidden, WINDOW)} earlier messages ({hidden} hidden)</button>
          ) : data.historyBeforeEntryId ? (
            <button className="mx-auto mb-3 block text-xs text-dim hover:text-fg" onClick={() => void loadOlder()} disabled={loadingOlder}>
              {loadingOlder ? "Loading earlier messages…" : "Load earlier messages"}
            </button>
          ) : null}
          {groups.map((group, i) => {
            if (!group.steps) return group.messages.map((m) => <Row key={keyOf(m, hidden + i)} m={m} results={results} data={data} detail={detail} />);
            // The trailing run of a busy turn keeps showing its latest step, so the layout does not jump as steps finish.
            const trailing = busy && i === groups.length - 1;
            const running = trailing
              ? [...group.messages].reverse().find((m) => m.role === "assistant" && toolIds(m).length)
              : [...group.messages].reverse().find((m) => toolIds(m).some((id) => data.tools[id]?.status === "running"));
            const first = group.messages[0].timestamp;
            const last = group.messages[group.messages.length - 1].timestamp;
            const names = [...new Set(group.messages.flatMap((m) => Array.isArray(m.content) ? m.content.filter((b) => b.type === "toolCall" && b.name).map((b) => b.name!) : []))];
            return <div key={keyOf(group.messages[0], hidden + i)} className="my-1.5 pl-[1.15rem]">
              <Collapsible title={`${group.steps} ${group.steps === 1 ? "step" : "steps"}${names.length ? ` · ${names.join(", ")}` : ""}${typeof first === "number" && typeof last === "number" ? ` · ${fmtDuration(Math.max(0, last - first))}` : ""}`} open={false}>
                {group.messages.filter((m) => m !== running).map((m, j) => <Row key={keyOf(m, j)} m={m} results={results} data={data} detail={detail} />)}
              </Collapsible>
              {running ? <Row m={running} results={results} data={data} detail={detail} /> : null}
            </div>;
          })}
          {data.live && !foldLive ? <AssistantBody message={data.live} results={results} data={data} detail={detail} streaming /> : null}
          <Working data={data} />
        </div>
      </div>
      {!stick ? (
        <button
          className="bh-btn bh-btn-primary absolute bottom-3 left-1/2 -translate-x-1/2 shadow-lg"
          onClick={() => { stickRef.current = true; setStick(true); toBottom(true); }}
        >
          ↓ Jump to latest
        </button>
      ) : null}
    </div>
  );
}
