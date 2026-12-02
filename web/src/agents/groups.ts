import { useEffect, useSyncExternalStore } from "react";
import { wire } from "../wire";
import { jsonBody, send } from "../wire/http";
import { errorText, toast } from "../panels/toasts";

// Presentation groups keyed by durable session id, shared with the TUI agents view through
// `<agent-dir>/agents-view-groups` (served by `/api/groups`). They never affect roster status.
const listeners = new Set<() => void>();

export type Groups = Record<string, string>;

let cache: Groups = {};

function publish(next: Groups): void {
  cache = next;
  listeners.forEach((l) => l());
}

async function load(): Promise<void> {
  try {
    publish(await send<Groups>("/groups"));
  } catch {
    /* offline: keep the last groups */
  }
}

export async function setGroup(sessionId: string, label: string): Promise<void> {
  try {
    publish(await send<Groups>("/groups", jsonBody("PUT", { sessionId, label: label.trim() })));
  } catch (error) {
    toast.error(`Could not save the group: ${errorText(error)}`);
  }
}

export function useGroups(): Groups {
  useEffect(() => {
    void load();
    return wire.onStatus((status) => {
      if (status === "ready") void load();
    });
  }, []);
  return useSyncExternalStore(
    (cb) => (listeners.add(cb), () => listeners.delete(cb)),
    () => cache,
  );
}
