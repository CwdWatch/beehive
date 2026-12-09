import { useEffect } from "react";
import { wire } from "../wire";
import { useConnectionStatus } from "../wire/useWire";
import "./chat.css";
import { EmptySessionComposer } from "../app/EmptySessionComposer";
import { Composer } from "./Composer";
import { StatusBar } from "./StatusBar";
import { Transcript } from "./Transcript";
import { useChatHotkeys } from "./hotkeys";
import { GoalBar, InfoModal, QueuePanel, SidePane } from "./panels";
import { attachSession, detachSession, handleFrame, reconnectSession, useChat } from "./store";

export { SLASH_EVENT, type SlashDetail } from "./slash";

export function SessionView({ activeSessionId }: { activeSessionId: string }) {
  const attach = useChat((s) => s.attach);
  const error = useChat((s) => s.attachError);
  const name = useChat((s) => s.data.state.sessionName);
  const empty = useChat((s) => !s.data.messages.length && !s.data.live && !s.data.historyBeforeEntryId);
  const connection = useConnectionStatus();
  useChatHotkeys();

  useEffect(() => {
    void reconnectSession(activeSessionId);
    const offFrame = wire.onFrame(handleFrame);
    const offStatus = wire.onStatus((status) => {
      if (status === "ready") void reconnectSession(activeSessionId);
    });
    return () => {
      offFrame();
      offStatus();
      detachSession();
    };
  }, [activeSessionId]);

  useEffect(() => {
    document.title = name ? `${name} · Beehive` : "Beehive";
  }, [name]);

  if (attach === "failed")
    return (
      <div className="grid h-full place-items-center p-6 text-center">
        <div>
          <p className="mb-1 text-error">Could not attach to session {activeSessionId}</p>
          <p className="mb-4 text-sm text-muted">{error}</p>
          <button className="bh-btn" onClick={() => void attachSession(activeSessionId)}>Retry</button>
        </div>
      </div>
    );

  return (
    <div className="flex h-full min-h-0 flex-col">
      {connection !== "ready" ? <div className="bg-tool-error px-4 py-1 text-center text-xs text-warning">Reconnecting to the Beehive daemon…</div> : null}
      <GoalBar />
      {attach === "attaching" ? <div className="grid flex-1 place-items-center text-muted"><span className="bh-pulse">Loading session…</span></div>
        : empty ? <div className="flex flex-1 justify-center px-4 pt-[30vh]"><EmptySessionComposer activeSessionId={activeSessionId} /></div>
        : <Transcript />}
      <SidePane />
      <QueuePanel />
      {empty && attach !== "attaching" ? null : <Composer key={activeSessionId} />}
      <StatusBar />
      <InfoModal />
      {attach === "closed" ? <div className="bg-tool-error px-4 py-1 text-center text-xs text-error">This session is closed.</div> : null}
    </div>
  );
}
