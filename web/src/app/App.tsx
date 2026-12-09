import { useEffect, useRef, useState } from "react";
import { wire } from "../wire";
import { openInitialLaunch } from "./initialLaunch";
import { errorText, toast } from "../panels/toasts";
import { useConnectionStatus } from "../wire/useWire";
import { useRoute, navigate } from "./router";
import { SessionView } from "../chat/SessionView";
import { Inspector } from "../agents/Inspector";
import { PanelHost } from "../panels/PanelHost";
import { CommandPalette } from "./CommandPalette";
import { Home } from "./Home";
import { ResizeHandle } from "./ResizeHandle";
import { Sidebar } from "./Sidebar";
import { ErrorBoundary } from "./ErrorBoundary";
import { clampWidth, setLayout, useLayout } from "./layout";
import { usePalette, useGlobalShortcuts } from "./shortcuts";
import { IconInspector, IconSearch, IconSidebar, Logo } from "./icons";
import { useChat } from "../chat/store";
import { keyLabel, loadKeybindings, matches } from "./keybindings";
import { rememberCwd } from "./newSession";
import { Chip } from "../panels/ui/Chip";
import { Modal } from "../panels/ui/Modal";
import { FolderPicker } from "../panels/FolderPicker";
import { shortPath } from "../panels/ui/format";
import { InlineRename } from "../panels/InlineRename";
import { renameLive } from "../panels/sessionActions";

const useNarrow = () => {
  const [narrow, setNarrow] = useState(() => window.matchMedia("(max-width: 767px)").matches);
  useEffect(() => {
    const query = window.matchMedia("(max-width: 767px)");
    const onChange = () => setNarrow(query.matches);
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);
  return narrow;
};

export function App() {
  const status = useConnectionStatus();
  const everReady = useRef(false);
  const initialLaunchStarted = useRef(false);
  if (status === "ready") everReady.current = true;
  const route = useRoute();
  const layout = useLayout();
  const narrow = useNarrow();
  const sessionName = useChat((s) => s.data.state.sessionName);
  const sessionCwd = useChat((s) => s.data.state.cwd);
  const attachedId = useChat((s) => s.activeSessionId);
  useEffect(() => { if (route.name === "session" && attachedId === route.activeSessionId && sessionCwd) rememberCwd(String(sessionCwd)); }, [route, attachedId, sessionCwd]);
  const [folderOpen, setFolderOpen] = useState(false);
  const [renaming, setRenaming] = useState(false);
  const [drawer, setDrawer] = useState<"sidebar" | "inspector" | null>(null);
  useEffect(() => {
    if (route.name !== "sessions" || !route.picker) return;
    if (narrow) setDrawer("sidebar");
    else useLayout.setState({ sidebarOpen: true });
  }, [route, narrow]);
  useGlobalShortcuts();
  useEffect(() => { void loadKeybindings(); }, []);
  useEffect(() => {
    wire.connect();
    return () => wire.close();
  }, []);
  useEffect(() => {
    if (status !== "ready" || location.hash !== "#/initial-launch" || initialLaunchStarted.current) return;
    initialLaunchStarted.current = true;
    void openInitialLaunch().catch(error => toast.error(errorText(error)));
  }, [status]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (route.name === "session" && matches(e, "app.subagents.focus")) {
        e.preventDefault();
        if (narrow) setDrawer("inspector");
        else setLayout({ inspectorOpen: true });
        window.setTimeout(() => document.querySelector<HTMLElement>("[data-activity-focus] button")?.focus(), 80);
        return;
      }
      if (matches(e, "web.sidebar.toggle")) { e.preventDefault(); narrow ? setDrawer((d) => (d === "sidebar" ? null : "sidebar")) : setLayout({ sidebarOpen: !useLayout.getState().sidebarOpen }); }
      if (matches(e, "web.inspector.toggle") && route.name === "session") { e.preventDefault(); narrow ? setDrawer((d) => (d === "inspector" ? null : "inspector")) : setLayout({ inspectorOpen: !useLayout.getState().inspectorOpen }); }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [narrow, route.name]);

  const inSession = route.name === "session";
  const showSidebar = narrow ? drawer === "sidebar" : layout.sidebarOpen;
  const showInspector = inSession && (narrow ? drawer === "inspector" : layout.inspectorOpen);
  const sessionDir = route.name === "sessions" ? route.sessionDir : undefined;
  const sidebar = <Sidebar key={sessionDir} sessionDir={sessionDir} onNavigate={() => setDrawer(null)} />;
  const iconBtn = "grid h-7 w-7 place-items-center rounded-md text-muted transition-colors hover:bg-selected hover:text-fg aria-pressed:text-fg";

  return (
    <div className="flex h-full flex-col">
      <header className="flex h-10 shrink-0 items-center gap-1 border-b border-line bg-bg px-2">
        <button className={iconBtn} aria-label="Toggle sidebar" title={`Toggle sidebar (${keyLabel("web.sidebar.toggle")})`} aria-pressed={showSidebar} onClick={() => (narrow ? setDrawer(showSidebar ? null : "sidebar") : setLayout({ sidebarOpen: !layout.sidebarOpen }))}><IconSidebar /></button>
        <button className="flex items-center gap-2 rounded px-1.5 py-1 text-[13px] font-semibold tracking-tight hover:bg-selected" title="Home (g h)" onClick={() => navigate({ name: "sessions" })}>
          <Logo size={16} /> Beehive
        </button>
        {inSession ? <span className="hidden min-w-0 items-center gap-2 text-[13px] text-muted sm:flex"><span className="text-grid">/</span>{renaming && route.name === "session" ? <InlineRename initial={String(sessionName ?? "")} onCancel={() => setRenaming(false)} onSave={value => { void renameLive(route.activeSessionId, value).then(() => setRenaming(false)).catch(error => toast.error(errorText(error))); }} /> : <button className="truncate text-fg" onClick={() => setRenaming(true)}>{sessionName || "New session"}</button>}{sessionCwd ? <Chip title={String(sessionCwd)} onClick={() => setFolderOpen(true)}>{shortPath(String(sessionCwd), 2)}</Chip> : null}</span> : null}
        <button className="ml-auto flex h-7 items-center gap-2 rounded-md border border-line bg-surface px-2 text-[12px] text-muted transition-colors hover:border-grid hover:text-fg" onClick={() => usePalette.setState({ open: true })} aria-label="Open command palette" title="Command palette (Ctrl+K)">
          <IconSearch /> <span className="hidden sm:inline">Search or run…</span> <kbd className="bh-kbd hidden sm:inline">Ctrl K</kbd>
        </button>
        <span className="flex items-center gap-1.5 whitespace-nowrap px-2 text-[12px] text-dim" title={`Daemon connection: ${status}`}>
          <span className={`h-1.5 w-1.5 rounded-full ${status === "ready" ? "bg-success" : "bg-primary bh-pulse"}`} /> {status !== "ready" ? <span className="hidden sm:inline">{status}</span> : null}
        </span>
        {inSession ? (
          <button className={iconBtn} aria-label="Toggle inspector" title={`Toggle inspector (${keyLabel("web.inspector.toggle")})`} aria-pressed={showInspector} onClick={() => (narrow ? setDrawer(showInspector ? null : "inspector") : setLayout({ inspectorOpen: !layout.inspectorOpen }))}><IconInspector /></button>
        ) : null}
      </header>
      <div className="relative flex min-h-0 flex-1">
        {showSidebar && !narrow ? (
          <>
            <div className="shrink-0 border-r border-line" style={{ width: layout.sidebarWidth }}><ErrorBoundary>{sidebar}</ErrorBoundary></div>
            <ResizeHandle side="right" width={layout.sidebarWidth} label="Resize sidebar" onResize={(w) => setLayout({ sidebarWidth: clampWidth(w) })} />
          </>
        ) : null}
        <main className="min-w-0 flex-1">
          <ErrorBoundary resetKey={route.name === "session" ? route.activeSessionId : route.name}>
          {status !== "ready" && (!everReady.current || route.name !== "session") ? (
            <div className="grid h-full place-items-center text-muted">Connecting to the Beehive daemon&hellip;</div>
          ) : route.name === "session" ? (
            <SessionView activeSessionId={route.activeSessionId} />
          ) : (
            <Home continuation={route.name === "sessions" ? route.continuation : undefined} />
          )}
          </ErrorBoundary>
        </main>
        {showInspector && route.name === "session" && !narrow ? (
          <>
            <ResizeHandle side="left" width={layout.inspectorWidth} label="Resize inspector" onResize={(w) => setLayout({ inspectorWidth: clampWidth(w) })} />
            <div className="shrink-0 border-l border-line" style={{ width: layout.inspectorWidth }}><ErrorBoundary resetKey={route.activeSessionId}><Inspector activeSessionId={route.activeSessionId} /></ErrorBoundary></div>
          </>
        ) : null}
        {narrow && drawer ? (
          <div className="absolute inset-0 z-40 flex bg-black/60 backdrop-blur-[1px]" onMouseDown={(e) => e.target === e.currentTarget && setDrawer(null)}>
            <div className={`bh-fade-in h-full w-[86%] max-w-sm border-line bg-surface shadow-2xl ${drawer === "sidebar" ? "border-r" : "ml-auto border-l"}`}>
              {drawer === "sidebar" ? sidebar : route.name === "session" ? <Inspector activeSessionId={route.activeSessionId} /> : null}
            </div>
          </div>
        ) : null}
      </div>
      {folderOpen && route.name === "session" ? <Modal title="Choose folder" onClose={() => setFolderOpen(false)}><FolderPicker start={String(sessionCwd ?? "")} onCancel={() => setFolderOpen(false)} onPick={dir => { void wire.call({ type: "set_session_cwd", activeSessionId: route.activeSessionId, cwd: dir }, 120_000).then(() => { rememberCwd(dir); setFolderOpen(false); }).catch(error => toast.error(errorText(error))); }} /></Modal> : null}
      <PanelHost />
      <CommandPalette />
    </div>
  );
}
