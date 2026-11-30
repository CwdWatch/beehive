import { useCallback, useEffect, useMemo, useState } from "react";
import { wire } from "../wire";
import { isSessionGoneMessage } from "../wire/sessionIds";
import { Badge, ConfirmButton, Empty, ErrorLine, Spinner } from "../panels/ui/bits";
import { fmtDuration, oneLine } from "../panels/ui/format";
import { toast, errorText } from "../panels/toasts";

export type Activity = { id: string; command: string; pid?: number; status: string; exitCode?: number; durationMs?: number; startedAt?: string; persistent?: boolean; sessionId?: string };

/** Finished rows older than this drop out of the list on their own. */
export const FINISHED_ROW_TTL_MS = 15 * 60_000;

/** When a finished row ended (start + duration), or null when unknown. */
function endedAt(row: Activity): number | null {
  const start = row.startedAt ? Date.parse(row.startedAt) : NaN;
  return Number.isNaN(start) ? null : start + (row.durationMs ?? 0);
}

/** Rows to show: running ones always; finished ones unless cleared or older than the TTL. */
export function visibleActivities(rows: Activity[], cleared: Set<string>, now = Date.now()): Activity[] {
  return rows.filter((row) => {
    if (row.status === "running") return true;
    if (cleared.has(row.id)) return false;
    const ended = endedAt(row);
    return ended !== null && now - ended < FINISHED_ROW_TTL_MS;
  });
}

// Cleared finished rows, per list, remembered in this browser.
function loadCleared(key: string): Set<string> {
  try {
    return new Set(JSON.parse(localStorage.getItem(key) ?? "[]"));
  } catch {
    return new Set();
  }
}

/** Mirrors `parse_bash_activities`: rows with an id, running ones first. */
export function parseActivities(data: any): Activity[] {
  const rows = Array.isArray(data) ? data : data?.activities ?? data?.shells ?? [];
  return (rows as any[])
    .filter((row) => typeof (row?.id ?? row?.shellId) === "string" && (row.id ?? row.shellId).trim() !== "")
    .map((row) => ({
      id: String(row.id ?? row.shellId),
      command: String(row.command ?? ""),
      pid: row.pid,
      status: String(row.status ?? "unknown"),
      exitCode: row.exitCode,
      durationMs: row.durationMs,
      startedAt: row.startedAt,
      persistent: row.persistent === true,
      sessionId: row.sessionId,
    }))
    .sort((a, b) => Number(b.status === "running") - Number(a.status === "running"));
}

type Source = { list: () => Promise<any>; tail: (id: string) => Promise<any>; kill: (id: string) => Promise<any> };

/** Shared list / tail / kill view for kernel bash activities and machine-wide persistent shells. */
export function ShellList({ source, empty, clearKey }: { source: Source; empty: string; clearKey: string }) {
  const [rows, setRows] = useState<Activity[]>();
  const [showFinished, setShowFinished] = useState(false);
  const [cleared, setCleared] = useState<Set<string>>(() => loadCleared(clearKey));
  useEffect(() => setCleared(loadCleared(clearKey)), [clearKey]);
  const clear = (ids: string[]) =>
    setCleared((prev) => {
      const next = new Set([...prev, ...ids]);
      // Keep only ids the daemon still lists, so the stored set stays small.
      const known = new Set((rows ?? []).map((row) => row.id));
      const kept = [...next].filter((id) => known.has(id));
      localStorage.setItem(clearKey, JSON.stringify(kept));
      return new Set(kept);
    });
  const [error, setError] = useState("");
  const [open, setOpen] = useState<string | null>(null);
  const [output, setOutput] = useState("");

  const refresh = useCallback(
    () =>
      source.list().then(
        (d) => (setRows(parseActivities(d)), setError("")),
        // A kernel that is not running yet, or a session mid-restart, simply has no activity.
        (e) => (isSessionGoneMessage(errorText(e)) ? (setRows([]), setError("")) : setError(errorText(e))),
      ),
    [source],
  );
  useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => void refresh(), 3000);
    return () => window.clearInterval(timer);
  }, [refresh]);
  useEffect(() => {
    if (!open) return;
    let live = true;
    const load = () => source.tail(open).then((d) => live && setOutput(String(d?.tail ?? d?.output ?? "")), (e) => live && setOutput(errorText(e)));
    void load();
    const timer = window.setInterval(() => void load(), 2000);
    return () => {
      live = false;
      window.clearInterval(timer);
    };
  }, [open, source]);

  if (!rows && !error) return <Spinner />;
  const visible = visibleActivities(rows ?? [], cleared);
  const finished = visible.filter((row) => row.status !== "running");
  // Finished commands stay folded away unless asked for: only running ones take space.
  const shown = showFinished ? visible : visible.filter((row) => row.status === "running");
  return (
    <div className="flex flex-col gap-2">
      <ErrorLine>{error}</ErrorLine>
      {shown.length === 0 && finished.length === 0 && <Empty title={empty} />}
      {finished.length > 0 && (
        <div className="flex items-center justify-end gap-3 text-xs text-dim">
          <button className="hover:text-fg" onClick={() => setShowFinished(!showFinished)}>{showFinished ? "Hide" : "Show"} {finished.length} finished</button>
          <button className="hover:text-fg" onClick={() => clear(finished.map((row) => row.id))}>Clear</button>
        </div>
      )}
      {shown.map((row) => (
        <div key={row.id} className="bh-card flex flex-col gap-1 px-2 py-1.5">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <button className="w-full truncate text-left font-mono text-[11px]" onClick={() => setOpen(open === row.id ? null : row.id)} title={row.command}>{oneLine(row.command, 90) || row.id}</button>
            <Badge tone={row.status === "running" ? "success" : "neutral"}>{row.status}{row.exitCode !== undefined && row.status !== "running" ? ` (${row.exitCode})` : ""}</Badge>
            {row.persistent && <Badge tone="primary">persistent</Badge>}
            <span className="text-xs text-dim">{fmtDuration(row.durationMs)}</span>
            {row.status !== "running" && (
              <button className="ml-auto text-dim hover:text-fg" title="Clear" aria-label="Clear" onClick={() => clear([row.id])}>✕</button>
            )}
            {row.status === "running" && (
              <ConfirmButton label="Kill" confirmLabel="Kill?" onConfirm={() => void source.kill(row.id).then(() => (toast.info("Kill requested"), refresh()), (e) => toast.error(errorText(e)))} />
            )}
          </div>
          {open === row.id && <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-panel p-2 text-xs">{output || "(no output yet)"}</pre>}
        </div>
      ))}
    </div>
  );
}

export function KernelBash({ activeSessionId }: { activeSessionId: string }) {
  const source = useMemo<Source>(() => ({
    list: () => wire.call({ type: "list_kernel_bash", activeSessionId }),
    tail: (activityId) => wire.call({ type: "tail_kernel_bash", activeSessionId, activityId, lines: 200 }),
    kill: (activityId) => wire.call({ type: "kill_kernel_bash", activeSessionId, activityId }),
  }), [activeSessionId]);
  return (
    <ShellList source={source} empty="No bash activity" clearKey={`bh.clearedBash.${activeSessionId}`} />
  );
}

const persistentSource: Source = {
  list: () => wire.call({ type: "list_persistent_shells" }),
  tail: (shellId) => wire.call({ type: "tail_persistent_shell", shellId, lines: 200 }),
  kill: (shellId) => wire.call({ type: "kill_persistent_shell", shellId }),
};

export function PersistentShells() {
  return <ShellList source={persistentSource} empty="No persistent shells" clearKey="bh.clearedPersistentShells" />;
}
