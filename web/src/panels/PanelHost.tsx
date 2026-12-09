import { lazy, Suspense, useEffect } from "react";
import { wire, WorkflowInput } from "../wire";
import { resolveSessionId } from "../wire/sessionIds";
import { ErrorBoundary } from "../app/ErrorBoundary";
import { navigate, parseRoute } from "../app/router";
import { usePanel, openPanel, type PanelName } from "./store";
import { useToasts, toast, errorText } from "./toasts";
import { SLASH_COMMANDS, resolveSlash } from "./slashCommands";
import { resetKeybindings } from "../app/keybindings";
import { runSlash } from "../chat/slash";
import { InlineRename } from "./InlineRename";
import { Modal } from "./ui/Modal";
import { createSession, renameLive } from "./sessionActions";
import { rest } from "./api";
import { useAsync } from "./useAsync";

// Panels load on first use so the chat view's bundle stays small.
const NewSessionDialog = lazy(() => import("./NewSessionDialog").then((m) => ({ default: m.NewSessionDialog })));
const TreePanel = lazy(() => import("./SessionTree").then((m) => ({ default: m.TreePanel })));
const ForkPanel = lazy(() => import("./SessionTree").then((m) => ({ default: m.ForkPanel })));
const ProviderPanel = lazy(() => import("./ProviderPanel").then((m) => ({ default: m.ProviderPanel })));
const SettingsPanel = lazy(() => import("./SettingsPanel").then((m) => ({ default: m.SettingsPanel })));
const McpPanel = lazy(() => import("./McpPanel").then((m) => ({ default: m.McpPanel })));
const HarnessPanel = lazy(() => import("./HarnessPanel").then((m) => ({ default: m.HarnessPanel })));
const AuthPanel = lazy(() => import("./AuthPanel").then((m) => ({ default: m.AuthPanel })));
const HotkeysPanel = lazy(() => import("./InfoPanels").then((m) => ({ default: m.HotkeysPanel })));
const ChangelogPanel = lazy(() => import("./InfoPanels").then((m) => ({ default: m.ChangelogPanel })));
const LogsPanel = lazy(() => import("./InfoPanels").then((m) => ({ default: m.LogsPanel })));
const ExportPanel = lazy(() => import("./SharePanels").then((m) => ({ default: m.ExportPanel })));
const ImportPanel = lazy(() => import("./SharePanels").then((m) => ({ default: m.ImportPanel })));
const SharePanel = lazy(() => import("./SharePanels").then((m) => ({ default: m.SharePanel })));
const ContextEditPanel = lazy(() => import("./ContextEditPanel").then((m) => ({ default: m.ContextEditPanel })));
const HeartbeatsPanel = lazy(() => import("./HeartbeatsPanel").then((m) => ({ default: m.HeartbeatsPanel })));
const WorkflowsPanel = lazy(() => import("./WorkflowsPanel").then((m) => ({ default: m.WorkflowsPanel })));

const NEEDS_SESSION = new Set<PanelName>(["tree", "fork", "edit_context", "export", "share", "workflows", "rename"]);
const currentSession = (): string | undefined => {
  const route = parseRoute(location.hash);
  return route.name === "session" ? resolveSessionId(route.activeSessionId) : undefined;
};

/** Run one slash command that belongs to the panels (called for `bh:slash` and by the palette). */
function runPanelSlash(name: string, args: string, activeSessionId?: string): void {
  const session = activeSessionId ?? currentSession();
  switch (name) {
    case "clone":
      if (!session) return void toast.info("Open a session first");
      void import("./SessionTree").then((m) => m.cloneSession(session));
      return;
    case "resume":
      if (!args.trim()) return navigate({ name: "sessions" });
      void resumeBySelector(args.trim());
      return;
    case "export":
      if (!session) return void toast.info("Open a session first");
      if (!args.trim()) return openPanel("export", { args, activeSessionId: session });
      void import("./SharePanels").then((m) => m.exportToPath(session, args.trim())).catch((e) => toast.error(errorText(e)));
      return;
    case "import":
      if (!args.trim()) return openPanel("import", { args });
      void import("./SharePanels").then((m) => m.importFromPath(args.trim())).catch((e) => toast.error(errorText(e)));
      return;
    case "reload":
      if (!session) return void toast.info("Open a session first");
      resetKeybindings();
      wire.call({ type: "reload", activeSessionId: session }).then(() => toast.success("Reloaded keybindings, skills, prompts"), (e) => toast.error(`Reload failed: ${errorText(e)}`));
      return;
    case "name":
      if (!session) return void toast.info("Open a session first");
      if (args.trim()) void renameLive(session, args.trim()).then(() => toast.success("Session renamed"), (e) => toast.error(errorText(e)));
      else openPanel("rename", { activeSessionId: session });
      return;
    case "heartbeat":
      if (!args.trim()) return openPanel("heartbeats", { activeSessionId: session });
      if (!session) return void toast.info("Open a session first");
      void runHeartbeat(session, args);
      return;
    case "run": {
      if (!session) return void toast.info("Open a session first");
      const match = args.trim().match(/^(\S+)\s+([\s\S]+)$/);
      if (!match) return openPanel("workflows", { args, activeSessionId: session });
      const [, name, json] = match;
      try {
        const input: unknown = JSON.parse(json);
        if (!input || typeof input !== "object" || Array.isArray(input)) throw new Error("Workflow input must be a JSON object");
      } catch (error) {
        return void toast.error(`Invalid workflow input: ${errorText(error)}`);
      }
      void wire.call({ type: "run_workflow", activeSessionId: session, name, input: new WorkflowInput(json), interrupt: false, continueTurn: false })
        .then((receipt) => toast.success(receipt?.deduplicated ? `Workflow ${name} is already queued or running` : `Workflow ${name} started`), (error) => toast.error(errorText(error)));
      return;
    }
    default: {
      const panel = name as PanelName;
      if (NEEDS_SESSION.has(panel) && !session) return void toast.info("Open a session first");
      openPanel(panel, { args, activeSessionId: session });
    }
  }
}

async function runHeartbeat(activeSessionId: string, text: string): Promise<void> {
  try {
    const parsed = await wire.call<{ action: string; schedule: string; instruction: string; deliveryMode: string | null }>({ type: "heartbeat_parse", activeSessionId, text });
    if (!parsed) throw new Error("No heartbeat command returned");
    if (parsed.action === "status") {
      const result = await wire.call<{ heartbeat: { status: string; prompt: string } | null }>({ type: "heartbeat_get", activeSessionId });
      toast.info(result?.heartbeat ? `Heartbeat ${result.heartbeat.status}: ${result.heartbeat.prompt}` : "No heartbeat for this session");
    } else if (parsed.action === "set") {
      await wire.call({ type: "heartbeat_set", activeSessionId, schedule: parsed.schedule, prompt: parsed.instruction, ...(parsed.deliveryMode ? { deliveryMode: parsed.deliveryMode } : {}) });
      toast.success("Heartbeat set");
    } else {
      const result = await wire.call<{ heartbeat: unknown }>({ type: "heartbeat_update", activeSessionId, action: parsed.action });
      toast.info(result?.heartbeat ? `Heartbeat ${parsed.action === "clear" ? "stopped" : parsed.action === "pause" ? "paused" : "resumed"}` : "No heartbeat for this session");
    }
  } catch (error) {
    toast.error(errorText(error));
  }
}

async function resumeBySelector(selector: string): Promise<void> {
  try {
    if (selector.includes("/") || selector.endsWith(".jsonl")) {
      const info = await rest.info().catch(() => undefined);
      navigate({ name: "session", activeSessionId: await createSession({ cwd: info?.cwd ?? "/", sessionPath: selector }) });
    } else navigate({ name: "session", activeSessionId: selector });
  } catch (error) {
    toast.error(errorText(error));
  }
}

/** Entry point for the palette: panel commands open here, the rest go to the chat view. */
export function dispatchSlash(name: string, args: string, activeSessionId?: string): void {
  const command = resolveSlash(name);
  if (command?.owner === "panel") runPanelSlash(command.name, args, activeSessionId);
  else if (command?.owner === "chat") {
    if (!(activeSessionId ?? currentSession())) return toast.info("Open a session first");
    void runSlash(args ? `/${command.name} ${args}` : `/${command.name}`, "steer");
  }
}

const PANEL_SLASH = new Set(SLASH_COMMANDS.filter((c) => c.owner === "panel").flatMap((c) => [c.name, ...(c.aliases ?? [])]));

export function PanelHost() {
  const request = usePanel((s) => s.open);
  const close = usePanel((s) => s.close);

  useEffect(() => {
    const onSlash = (event: Event) => {
      const { name, args, activeSessionId } = (event as CustomEvent).detail ?? {};
      if (!PANEL_SLASH.has(name)) return;
      runPanelSlash(resolveSlash(name)!.name, args ?? "", activeSessionId);
    };
    window.addEventListener("bh:slash", onSlash);
    return () => window.removeEventListener("bh:slash", onSlash);
  }, []);

  return (
    <>
      {request && <Suspense fallback={null}><ErrorBoundary resetKey={`${request.name}:${request.args}`}><ActivePanel name={request.name} args={request.args} activeSessionId={request.activeSessionId} onClose={close} /></ErrorBoundary></Suspense>}
      <Onboarding />
      <Toaster />
    </>
  );
}

/** Panels that read daemon state need some session to address; borrow any live one when none is open. */
function useAnySession(preferred?: string): string | undefined {
  const found = useAsync(async () => {
    if (preferred) return preferred;
    const data = await wire.call<{ sessions?: { id: string }[] }>({ type: "list" });
    return data?.sessions?.[0]?.id;
  }, [preferred]);
  return found.data;
}

function ActivePanel({ name, args, activeSessionId, onClose }: { name: PanelName; args: string; activeSessionId?: string; onClose: () => void }) {
  const session = useAnySession(activeSessionId);
  switch (name) {
    case "new": return <NewSessionDialog args={args} onClose={onClose} />;
    case "tree": return <TreePanel activeSessionId={activeSessionId!} onClose={onClose} />;
    case "fork": return <ForkPanel activeSessionId={activeSessionId!} onClose={onClose} />;
    case "clone": return null;
    case "settings": return <SettingsPanel onClose={onClose} />;
    case "mcp":
    case "plugins":
      return session ? <McpPanel activeSessionId={session} initialSearch={name === "plugins" ? args : ""} onClose={onClose} /> : <NeedsSession onClose={onClose} />;
    case "harness": return <HarnessHost activeSessionId={activeSessionId} onClose={onClose} />;
    case "providers": return <AuthPanel onClose={onClose} />;
    case "usage": return <Modal title="Usage" size="md" onClose={onClose}><ProviderPanel /></Modal>;
    case "hotkeys": return <HotkeysPanel onClose={onClose} />;
    case "changelog": return <ChangelogPanel onClose={onClose} />;
    case "logs": return <LogsPanel onClose={onClose} />;
    case "export": return <ExportPanel activeSessionId={activeSessionId!} onClose={onClose} />;
    case "edit_context": return <ContextEditPanel activeSessionId={activeSessionId!} onClose={onClose} />;
    case "import": return <ImportPanel onClose={onClose} />;
    case "share": return <SharePanel activeSessionId={activeSessionId!} onClose={onClose} />;
    case "heartbeats": return <HeartbeatsPanel activeSessionId={activeSessionId} onlyThisSession={args === "session"} onClose={onClose} />;
    case "workflows": return <WorkflowsPanel activeSessionId={activeSessionId!} initial={args} onClose={onClose} />;
    case "rename": return <RenameDialog activeSessionId={activeSessionId!} onClose={onClose} />;
    case "onboarding": return <AuthPanel onboarding onClose={() => { void markOnboardingDone(); onClose(); }} />;
    case "messages": return null;
  }
}

function NeedsSession({ onClose }: { onClose: () => void }) {
  return (
    <Modal title="No session available" size="sm" onClose={onClose}>
      <p className="text-sm text-muted">This panel reads state through a running session. Start or open one first.</p>
    </Modal>
  );
}

function HarnessHost({ activeSessionId, onClose }: { activeSessionId?: string; onClose: () => void }) {
  const file = useAsync(async () => {
    if (!activeSessionId) return "";
    const state = await wire.call<{ sessionFile?: string }>({ type: "get_state", activeSessionId });
    return state?.sessionFile ?? "";
  }, [activeSessionId]);
  if (file.loading) return null;
  return <HarnessPanel sessionFile={file.data || undefined} onClose={onClose} />;
}

function RenameDialog({ activeSessionId, onClose }: { activeSessionId: string; onClose: () => void }) {
  return (
    <Modal title="Rename session" size="sm" onClose={onClose}>
      <InlineRename initial="" onCancel={onClose} onSave={(name) => void renameLive(activeSessionId, name).then(onClose, (e) => toast.error(errorText(e)))} />
    </Modal>
  );
}

/** Like the TUI, a finished onboarding (a provider is now configured) is remembered in `settings.json`; leaving early is not. */
async function markOnboardingDone(): Promise<void> {
  const { providers } = await rest.authProviders("login");
  if (providers.some((p) => p.configured)) await rest.saveSettings({ onboardingShown: true });
}

/** First-run guide: shown when onboarding never finished and no provider is configured; once per tab. */
function Onboarding() {
  useEffect(() => {
    if (sessionStorage.getItem("bh.onboardingShown") === "1") return;
    let live = true;
    Promise.all([rest.settings(), rest.authProviders("login")]).then(
      ([settings, { providers }]) => {
        if (!live || settings.onboardingShown === true || providers.some((p) => p.configured)) return;
        sessionStorage.setItem("bh.onboardingShown", "1");
        openPanel("onboarding");
      },
      () => undefined,
    );
    return () => { live = false; };
  }, []);
  return null;
}

function Toaster() {
  const toasts = useToasts((s) => s.toasts);
  const dismiss = useToasts((s) => s.dismiss);
  return (
    <div className="pointer-events-none fixed bottom-4 right-4 z-[70] flex w-[min(24rem,calc(100vw-2rem))] flex-col gap-2" aria-live="polite">
      {toasts.map((t) => (
        <button key={t.id} onClick={() => dismiss(t.id)} className={`bh-fade-in pointer-events-auto rounded-xl border px-3 py-2 text-left text-sm shadow-lg ${t.tone === "error" ? "border-error/50 bg-tool-error text-error" : t.tone === "success" ? "border-success/50 bg-tool-success" : t.tone === "warning" ? "border-warning/50 bg-panel text-warning" : "border-line bg-panel"}`}>
          {t.text}
        </button>
      ))}
    </div>
  );
}
