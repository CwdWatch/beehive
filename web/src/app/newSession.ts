import { useChat } from "../chat/store";
import { rest } from "../panels/api";
import { startNewSession } from "../panels/sessionActions";
import { errorText, toast } from "../panels/toasts";

export const chooseCwd = (current: string, recent: string[], fallback: string): string => current || recent[0] || fallback;

const RECENT_KEY = "bh.recentCwds";

export function recentCwds(): string[] {
  try {
    const value = JSON.parse(localStorage.getItem(RECENT_KEY) ?? "[]");
    if (Array.isArray(value)) return value.filter((v): v is string => typeof v === "string" && !!v);
  } catch { /* Use the daemon default. */ }
  return [];
}

export function rememberCwd(cwd: string): void {
  if (!cwd) return;
  try {
    localStorage.setItem(RECENT_KEY, JSON.stringify([cwd, ...recentCwds().filter(c => c !== cwd)].slice(0, 8)));
  } catch { /* Storage may be unavailable. */ }
}

let starting = false;
export async function newSession(): Promise<void> {
  if (starting) return;
  starting = true;
  try {
    const recent = recentCwds();
    const chat = useChat.getState();
    const current = location.hash.startsWith("#/session/") && chat.attach === "ready" ? String(chat.data.state.cwd ?? "") : "";
    const cwd = chooseCwd(current, recent, current || recent[0] ? "" : (await rest.info()).cwd);
    await startNewSession({ cwd });
    rememberCwd(cwd);
  } catch (error) { toast.error(errorText(error)); }
  finally { starting = false; }
}
