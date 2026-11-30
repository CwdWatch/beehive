// One place that maps a session id the page learned earlier to the live id the daemon knows now.
// A daemon restart (or a session rebind) gives every session a new active id; components may still
// hold the old one in the URL, props or timers. `WireClient` resolves ids through this module on every
// command, and recovers sessions the daemon no longer knows, so no panel handles stale ids itself.
import { useSyncExternalStore } from "react";

const aliases = new Map<string, string>();
const listeners = new Set<() => void>();
let version = 0;

/** Follow renames from `id` to the newest id. */
export function resolveSessionId(id: string): string;
export function resolveSessionId(id: string | undefined): string | undefined;
export function resolveSessionId(id: string | undefined): string | undefined {
  const seen = new Set<string>();
  while (id !== undefined && aliases.has(id) && !seen.has(id)) {
    seen.add(id);
    id = aliases.get(id);
  }
  return id;
}

export function recordSessionAlias(previous: string, current: string): void {
  if (previous === current || resolveSessionId(current) === previous) return;
  aliases.set(previous, current);
  version++;
  for (const listener of listeners) listener();
}

/** The live id for a (possibly stale) id; re-renders when the id is renamed. */
export function useResolvedSessionId(id: string): string;
export function useResolvedSessionId(id: string | undefined): string | undefined;
export function useResolvedSessionId(id: string | undefined): string | undefined {
  useSyncExternalStore(
    (listener) => (listeners.add(listener), () => void listeners.delete(listener)),
    () => version,
  );
  return resolveSessionId(id);
}

/** Brings a session the daemon forgot back to life and returns its new id, or null when it cannot. */
export type SessionRecoverer = (staleId: string) => Promise<string | null>;
let recoverer: SessionRecoverer | null = null;
const recovering = new Map<string, Promise<string | null>>();

export function setSessionRecoverer(next: SessionRecoverer | null): void {
  recoverer = next;
}

/** The id the daemon named in an "Unknown active session" refusal. */
export function unknownSessionId(message: string | undefined): string | undefined {
  return /Unknown active session: (\S+)/.exec(message ?? "")?.[1];
}

/** Recover `staleId` once, however many callers hit the refusal at the same time. */
export function recoverSession(staleId: string): Promise<string | null> {
  const running = recovering.get(staleId);
  if (running) return running;
  const attempt = (recoverer ? recoverer(staleId) : Promise.resolve(null))
    .then((id) => {
      if (id) recordSessionAlias(staleId, id);
      return id;
    })
    .catch(() => null)
    .finally(() => void recovering.delete(staleId));
  recovering.set(staleId, attempt);
  return attempt;
}

/** True for refusals that only mean "this session is not running (yet)": normal during restarts. */
export function isSessionGoneMessage(message: string): boolean {
  return /Unknown active session|kernel is not running|not connected to the Beehive daemon|the daemon connection closed/i.test(message);
}
