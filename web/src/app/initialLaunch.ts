import { wire, send, type CommandBody } from "../wire";
import { navigate } from "./router";

export async function openInitialLaunch(): Promise<void> {
  const initialHash = location.hash;
  let leftRoute = false;
  const markDeparture = (event: HashChangeEvent) => {
    if (!event.newURL || new URL(event.newURL).hash !== initialHash) leftRoute = true;
  };
  window.addEventListener("hashchange", markDeparture);
  try {
    const launch = await send<{ config: Record<string, unknown>; prompt: CommandBody | null }>("/initial-launch", { method: "POST" });
    const data = await wire.call({ type: "create", noSession: true, lifecycle: "client_owned", config: launch.config });
    const activeSessionId = data?.activeSessionId;
    if (!activeSessionId) throw new Error("The daemon did not report the in-memory session ID");
    if (!leftRoute && location.hash === initialHash) navigate({ name: "session", activeSessionId });
    if (launch.prompt) await wire.call({ ...launch.prompt, activeSessionId });
  } finally {
    window.removeEventListener("hashchange", markDeparture);
  }
}
