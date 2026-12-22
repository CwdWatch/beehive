// REST endpoints of `bh-web` that carry client-side state the daemon wire does not.
import { jsonBody as json, send, sendText } from "../wire/http";

export type Settings = Record<string, any>;
export type GlobalModel = { selector: string; name: string; allowed: boolean };
/** The model catalog with the global allowed-models checkmarks (`unrestricted`: nothing is restricted). */
export type GlobalModels = { unrestricted: boolean; models: GlobalModel[] };
export type AuthProvider = { id: string; name: string; authType: "oauth" | "apiKey"; configured: boolean; available: boolean; status?: string };
export type FlowRequest =
  | { kind: "providerKey"; provider: string; key: string }
  | { kind: "providerLogin"; provider: string }
  | { kind: "providerLogout"; provider: string }
  | { kind: "mcpLogin"; server: string }
  | { kind: "mcpPaste"; server: string }
  | { kind: "mcpKey"; credential: string }
  | { kind: "mcpLogout"; server: string };
export type LogFile = { name: string; size: number };
export type HarnessEntry = { scope: "local" | "group" | "global"; group?: string; kind: string; id: string; title?: string; content?: string; path?: string; [key: string]: any };

import type { FlowEvent } from "./flowModel";

export const rest = {
  info: () => send<{ version: string; cwd: string; agentDir: string; socketPath: string; exportDir: string }>("/info"),
  settings: () => send<Settings>("/settings"),
  saveSettings: (settings: Settings) => send<Settings>("/settings", json("PUT", settings)),
  files: (cwd: string, text: string, mode: "prefix" | "search" = "prefix") =>
    send<{ dir: string; entries: { value: string; path: string; isDir: boolean }[] }>(`/files?cwd=${encodeURIComponent(cwd)}&${mode === "search" ? "search" : "prefix"}=${encodeURIComponent(text)}`),
  globalModels: () => send<GlobalModels>("/global-models"),
  setGlobalModels: (models: string[]) => send<GlobalModels>("/global-models", json("PUT", { models })),
  changelog: () => send<{ markdown: string }>("/changelog"),
  logs: () => send<{ dir: string; files: LogFile[] }>("/logs"),
  logTail: (name: string, tail = 200) => sendText(`/logs/${encodeURIComponent(name)}?tail=${tail}`),
  keybindings: () => send<Record<string, unknown>>("/keybindings"),
  authProviders: (mode: "login" | "logout") => send<{ providers: AuthProvider[] }>(`/auth/providers?mode=${mode}`),
  startFlow: (request: FlowRequest) => send<{ flowId: number }>("/auth/flows", json("POST", request)),
  pollFlow: (flowId: number, since: number) => send<{ events: FlowEvent[]; next: number }>(`/auth/flows/${flowId}?since=${since}`),
  answerFlow: (flowId: number, value: string | null) => send<{ ok: boolean }>(`/auth/flows/${flowId}/answer`, json("POST", { value })),
  cancelFlow: (flowId: number) => send<{ ok: boolean }>(`/auth/flows/${flowId}`, { method: "DELETE" }),
  harness: (sessionFile?: string) => send<{ entries: HarnessEntry[] }>(`/harness?sessionFile=${encodeURIComponent(sessionFile ?? "")}`),
  saveGlobalNote: (note: { title: string; content: string; id?: string; version?: number }) =>
    send<{ entry: HarnessEntry }>("/harness", json("POST", note)),
  deleteHarness: (entry: HarnessEntry, sessionFile?: string) => send<{ ok: boolean }>("/harness", json("DELETE", { sessionFile, entry })),
  share: (file: string) => send<{ previewUrl: string; gistUrl: string }>("/share", json("POST", { file })),
  upload: (file: File) => send<{ path: string }>("/upload", { method: "POST", body: file }),
  voice: () => send<{ available: boolean }>("/transcribe"),
  transcribe: (audio: Blob) => send<{ text: string }>("/transcribe", { method: "POST", body: audio }),
  downloadUrl: (name: string) => `/api/download/${encodeURIComponent(name)}`,
};
