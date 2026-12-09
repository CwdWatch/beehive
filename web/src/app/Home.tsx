import { useState } from "react";
import { resumeSaved } from "../panels/sessionActions";
import { errorText, toast } from "../panels/toasts";
import { navigate, type Route } from "./router";
import { BeeField } from "./BeeField";
import { HomeComposer } from "./HomeComposer";
import { openPanel } from "../panels/store";
import { useSavedSessions } from "../panels/savedSessions";
import { relativeTime, shortPath } from "../panels/ui/format";

export function Home({ continuation }: { continuation?: Extract<Route, { name: "sessions" }>["continuation"] }) {
  const [opening, setOpening] = useState(false);
  const recent = useSavedSessions().state.sessions.filter(session => !session.parentSessionPath && (session.name || (session.firstMessage && session.firstMessage !== "(no messages)"))).slice(0, 8);
  const continueRecent = async () => {
    if (!continuation || opening) return;
    setOpening(true);
    try { await resumeSaved(continuation); }
    catch (error) { toast.error(errorText(error)); }
    finally { setOpening(false); }
  };
  return (
    <div className="relative flex h-full flex-col">
      <BeeField />
      <div className="relative min-h-0 flex-1 overflow-y-auto px-6 pt-[min(12vh,96px)]">
      <div className="mx-auto w-full max-w-[820px]">
        <div className="mb-6 flex justify-end gap-1 text-xs"><button className="bh-ghost" onClick={() => openPanel("providers")}>Providers</button><button className="bh-ghost" onClick={() => openPanel("usage")}>Usage</button></div>
        {recent.length ? <section><h2 className="mb-2 text-[11px] uppercase tracking-wide text-dim">Recent</h2>{recent.map(session => <button key={session.path} className="flex h-8 w-full items-center gap-3 rounded px-2 text-left text-[13px] hover:bg-selected" onClick={() => void resumeSaved(session).catch(error => toast.error(errorText(error)))}><span className="min-w-0 flex-1 truncate">{session.name || session.firstMessage || session.id}</span><span className="truncate text-xs text-dim">{shortPath(session.cwd, 2)}</span><span className="shrink-0 text-[11px] text-dim">{relativeTime(session.modified)}</span></button>)}</section> : null}
        {continuation ? (
          <div className="mt-6 rounded-lg border border-line bg-surface p-3">
            <p className="mb-2 text-[13px] text-muted">Recent session: {continuation.id}</p>
            <button className="bh-btn" disabled={opening} onClick={() => void continueRecent()}>Continue session</button>{" "}
            <button className="bh-btn" onClick={() => navigate({ name: "sessions", picker: true, pickerLaunch: continuation.launch, sessionDir: continuation.sessionDir })}>Pick another</button>
          </div>
        ) : null}
      </div>
      </div>
      <div className="relative mx-auto w-full max-w-[820px] px-3 pb-3"><HomeComposer /></div>
    </div>
  );
}
