import { wire, WireError, send, type CommandBody } from "../wire";
import { navigate } from "../app/router";
import { SAVED_REMOVED_EVENT } from "./savedSessions";

export type CreateOptions = {
  cwd: string;
  name?: string;
  provider?: string;
  model?: string;
  thinking?: string;
  sessionPath?: string;
  parentSessionPath?: string;
  rlmDepth?: number;
  launchConfig?: Record<string, unknown>;
};

/** Create (or resume with `sessionPath`) a session and return its active session id. */
export async function createSession(options: CreateOptions): Promise<string> {
  const config: Record<string, unknown> = { cwd: options.cwd, executionMode: "interactive", ...options.launchConfig };
  if (options.provider) config.provider = options.provider;
  if (options.model) config.model = options.model;
  if (options.thinking) config.thinking = options.thinking;
  if (options.parentSessionPath) {
    config.parentSessionPath = options.parentSessionPath;
    config.rlmDepth = options.rlmDepth ?? 1;
  }
  try {
    const data = await wire.call({ type: "create", sessionPath: options.sessionPath, name: options.name || undefined, config });
    const id = data?.activeSessionId ?? data?.id;
    if (!id) throw new Error("the daemon did not report a session id for the new session");
    return id;
  } catch (error) {
    // A session already attached elsewhere: open that live session instead of failing.
    const info = error instanceof WireError ? error.response?.errorInfo : undefined;
    if (info?.code === "session_already_active" && info.activeSessionId) return info.activeSessionId as string;
    throw error;
  }
}

export async function openSession(activeSessionId: string): Promise<void> {
  navigate({ name: "session", activeSessionId });
}

type ContinueLaunch = { config: Record<string, unknown>; prompt: CommandBody | null };
let continueLaunch: { target: string; claim: Promise<ContinueLaunch>; opening?: ReturnType<typeof beginSelection> } | undefined;
type SessionSelection = { path: string; cwd: string } | { activeSessionId: string };
/** Resume a saved session file (its recorded cwd) and open it. */
export async function resumeSaved(saved: { path: string; cwd: string; launch?: boolean }): Promise<void> {
  await openSelectedSession(saved, saved.launch === true);
}

export async function openSelectedSession(selection: SessionSelection, staged: boolean): Promise<void> {
  if (!staged) return beginSelection(selection).done;
  const target = "path" in selection ? `saved:${selection.path}` : `live:${selection.activeSessionId}`;
  if (continueLaunch && continueLaunch.target !== target) {
    throw new Error("Launch options belong to another session");
  }
  continueLaunch ??= {
    target,
    claim: send<ContinueLaunch>("/initial-launch", { method: "POST" }).catch(error => {
      continueLaunch = undefined;
      throw error;
    }),
  };
  const handoff = continueLaunch;
  if (handoff.opening?.current()) return handoff.opening.done;
  const opening = beginSelection(selection, handoff.claim, handoff.opening?.done);
  handoff.opening = opening;
  try {
    await opening.done;
  } finally {
    if (handoff.opening === opening) handoff.opening = undefined;
  }
}

function beginSelection(selection: SessionSelection, claim?: Promise<ContinueLaunch>, previous?: Promise<void>) {
  const initialHash = location.hash;
  let leftRoute = false;
  const markDeparture = (event: HashChangeEvent) => {
    if (!event.newURL || new URL(event.newURL).hash !== initialHash) leftRoute = true;
  };
  const current = () => !leftRoute && location.hash === initialHash;
  window.addEventListener("hashchange", markDeparture);
  const done = (async () => {
    try {
      let id: string;
      try {
        if (previous) await previous;
        if (!current()) return;
        const launch = claim ? await claim : undefined;
        if (!current()) return;
        id = "activeSessionId" in selection ? selection.activeSessionId
          : await createSession({ cwd: selection.cwd, sessionPath: selection.path, launchConfig: launch?.config });
        if (launch && current()) {
          // A failed response does not prove that the daemon missed the prompt.
          const prompt = launch.prompt;
          launch.prompt = null;
          if (prompt) await wire.call({ ...prompt, activeSessionId: id });
          if (current()) continueLaunch = undefined;
        }
      } catch (error) {
        if (!current()) return;
        throw error;
      }
      if (!current()) return;
      if (claim) {
        const [route, query] = initialHash.split("?", 2);
        const params = new URLSearchParams(query);
        params.delete("launch");
        const remaining = params.toString();
        history.replaceState(history.state, "", remaining ? `${route}?${remaining}` : route);
      }
      await openSession(id);
    } finally {
      window.removeEventListener("hashchange", markDeparture);
    }
  })();
  return { current, done };
}

export async function startNewSession(options: CreateOptions & { prompt?: string }): Promise<void> {
  const id = await createSession(options);
  if (options.prompt?.trim()) await wire.call({ type: "prompt", activeSessionId: id, message: options.prompt, input: {} });
  await openSession(id);
}

export const renameLive = (activeSessionId: string, name: string) => wire.call({ type: "rename", activeSessionId, name });
export const renameSaved = (sessionPath: string, name: string) => wire.call({ type: "rename_saved_session", sessionPath, name });
export async function deleteSaved(sessionPath: string): Promise<void> {
  await wire.call({ type: "delete_saved_session", sessionPath });
  window.dispatchEvent(new CustomEvent(SAVED_REMOVED_EVENT, { detail: sessionPath }));
}
export const killSession = (activeSessionId: string) => wire.call({ type: "kill", activeSessionId });
