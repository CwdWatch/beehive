import { useSyncExternalStore } from "react";

// Sessions whose thinking blocks are hidden in this browser, keyed by durable session id.
const KEY = "bh.hiddenThinking";
const listeners = new Set<() => void>();

function read(): string[] {
  try {
    const value = JSON.parse(localStorage.getItem(KEY) ?? "[]");
    return Array.isArray(value) ? value : [];
  } catch {
    return [];
  }
}

let hidden = read();

export function setThinkingShown(sessionId: string, shown: boolean): void {
  hidden = shown ? hidden.filter((id) => id !== sessionId) : [...hidden.filter((id) => id !== sessionId), sessionId];
  localStorage.setItem(KEY, JSON.stringify(hidden));
  listeners.forEach((listener) => listener());
}

/** Whether this session's thinking blocks show in the transcript (on unless the user hid them). */
export function useThinkingShown(sessionId: string): boolean {
  const list = useSyncExternalStore((cb) => (listeners.add(cb), () => listeners.delete(cb)), () => hidden);
  return !list.includes(sessionId);
}
