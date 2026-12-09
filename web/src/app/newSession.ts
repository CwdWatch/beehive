import { useChat } from "../chat/store";
import { rest } from "../panels/api";
import { startNewSession } from "../panels/sessionActions";
import { errorText, toast } from "../panels/toasts";

export const chooseCwd = (current: string, recent: string[], fallback: string): string => current || recent[0] || fallback;

export function rememberCwd(cwd: string): void {
  if (!cwd) return;
  try {
    const recent = JSON.parse(localStorage.getItem("bh.recentCwds") ?? "[]");
    localStorage.setItem("bh.recentCwds", JSON.stringify([cwd, ...(Array.isArray(recent) ? recent.filter((c) => c !== cwd) : [])].slice(0, 8)));
  } catch { /* Storage may be unavailable. */ }
}

let starting = false;
export async function newSession(): Promise<void> {
  if (starting) return;
  starting = true;
  try {
    let recent: string[] = [];
    try { const value = JSON.parse(localStorage.getItem("bh.recentCwds") ?? "[]"); if (Array.isArray(value)) recent = value.filter((v): v is string => typeof v === "string" && !!v); } catch { /* Use the daemon default. */ }
    const chat = useChat.getState();
    const current = location.hash.startsWith("#/session/") && chat.attach === "ready" ? String(chat.data.state.cwd ?? "") : "";
    const cwd = chooseCwd(current, recent, current || recent[0] ? "" : (await rest.info()).cwd);
    await startNewSession({ cwd });
    rememberCwd(cwd);
  } catch (error) { toast.error(errorText(error)); }
  finally { starting = false; }
}
