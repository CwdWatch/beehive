import { wire, send, type CommandBody } from "../wire";
import { navigate, watchRoute } from "./router";

export async function openInitialLaunch(): Promise<void> {
  const route = watchRoute();
  try {
    const launch = await send<{ config: Record<string, unknown>; prompt: CommandBody | null }>("/initial-launch", { method: "POST" });
    const data = await wire.call({ type: "create", noSession: true, lifecycle: "client_owned", config: launch.config });
    const activeSessionId = data?.activeSessionId;
    if (!activeSessionId) throw new Error("The daemon did not report the in-memory session ID");
    if (route.current()) navigate({ name: "session", activeSessionId });
    if (launch.prompt) await wire.call({ ...launch.prompt, activeSessionId });
  } finally {
    route.dispose();
  }
}
