import { beforeEach, expect, it, vi } from "vitest";
import { wire } from "../wire";
import { openEntry } from "../agents/useAgentActions";
import { deleteSaved, openSelectedSession, resumeSaved, startNewSession } from "./sessionActions";
import { SAVED_REMOVED_EVENT } from "./savedSessions";

vi.mock("../wire", async (importOriginal) => ({
  ...await importOriginal<typeof import("../wire")>(),
  wire: { call: vi.fn() },
}));

beforeEach(() => vi.stubGlobal("window", new EventTarget()));

it("sends attachments on the first prompt even without text", async () => {
  const location = { hash: "#/" };
  vi.stubGlobal("location", location);
  vi.mocked(wire.call).mockResolvedValueOnce({ activeSessionId: "created" }).mockResolvedValueOnce({});
  try {
    await startNewSession({ cwd: "/work", attachments: [{ kind: "file", name: "notes.txt", data: "YQ==", mimeType: "text/plain" }] });
    expect(wire.call).toHaveBeenCalledWith({ type: "prompt", activeSessionId: "created", message: "", input: {},
      images: [{ type: "file", name: "notes.txt", data: "YQ==", mimeType: "text/plain" }] });
    expect(location.hash).toBe("#/session/created");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});

it("reuses claimed launch settings after a failed create", async () => {
  const location = { hash: "#/sessions?continue=recent&launch=1" };
  vi.stubGlobal("location", location);
  const replaceState = vi.fn((_state, _title, hash: string) => { location.hash = hash; });
  vi.stubGlobal("history", { state: null, replaceState });
  const fetch = vi.fn(async () => new Response(JSON.stringify({ config: { model: "example" }, prompt: { type: "prompt", message: "private fixture" } })));
  vi.stubGlobal("fetch", fetch);
  vi.mocked(wire.call).mockRejectedValueOnce(new Error("create refused"))
    .mockResolvedValueOnce({ activeSessionId: "resumed" }).mockResolvedValueOnce({});
  try {
    const saved = { path: "/saved.jsonl", cwd: "/project", launch: true };
    await expect(resumeSaved(saved)).rejects.toThrow("create refused");
    expect(replaceState).not.toHaveBeenCalled();
    const originalHash = location.hash;
    location.hash = "#/sessions?continue=other&launch=1";
    await expect(resumeSaved({ ...saved, path: "/other.jsonl" })).rejects.toThrow("Launch options belong to another session");
    expect(wire.call).toHaveBeenCalledTimes(1);
    location.hash = originalHash;
    await resumeSaved(saved);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch).toHaveBeenCalledWith("/api/initial-launch", { method: "POST", credentials: "same-origin" });
    expect(wire.call).toHaveBeenNthCalledWith(2, { type: "create", sessionPath: "/saved.jsonl", name: undefined, config: { cwd: "/project", executionMode: "interactive", model: "example" } });
    expect(wire.call).toHaveBeenNthCalledWith(3, { type: "prompt", activeSessionId: "resumed", message: "private fixture" });
    expect(replaceState).toHaveBeenCalledExactlyOnceWith(null, "", "#/sessions?continue=recent");
    expect(location.hash).toBe("#/session/resumed");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});

it("sends a staged picker prompt to a live session without creating it", async () => {
  const location = { hash: "#/sessions?picker=1&launch=1" };
  vi.stubGlobal("location", location);
  const replaceState = vi.fn();
  vi.stubGlobal("history", { state: null, replaceState });
  const fetch = vi.fn(async () => new Response(JSON.stringify({ config: { cwd: "/unused" }, prompt: { type: "prompt", message: "fixture" } })));
  vi.stubGlobal("fetch", fetch);
  vi.mocked(wire.call).mockResolvedValueOnce({});
  try {
    const openLive = vi.fn();
    await openEntry({ agentId: "live", status: "idle", summary: { activeSessionId: "live" } }, openLive, true);
    expect(openLive).not.toHaveBeenCalled();
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(wire.call).toHaveBeenCalledExactlyOnceWith({ type: "prompt", message: "fixture", activeSessionId: "live" });
    expect(replaceState).toHaveBeenCalledExactlyOnceWith(null, "", "#/sessions?picker=1");
    expect(location.hash).toBe("#/session/live");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});

it("joins a second live selection while the prompt is awaiting acknowledgment", async () => {
  const initialHash = "#/sessions?picker=1&launch=1";
  const location = { hash: initialHash };
  const replaceState = vi.fn();
  vi.stubGlobal("location", location);
  vi.stubGlobal("history", { state: null, replaceState });
  const fetch = vi.fn(async () => new Response(JSON.stringify({ config: {}, prompt: { type: "prompt", message: "fixture" } })));
  vi.stubGlobal("fetch", fetch);
  let admit!: () => void;
  let sent!: () => void;
  const sending = new Promise<void>(resolve => { sent = resolve; });
  vi.mocked(wire.call).mockImplementationOnce(() => {
    sent();
    return new Promise(resolve => { admit = () => resolve({}); });
  });
  try {
    const first = openSelectedSession({ activeSessionId: "live" }, true);
    await sending;
    const second = openSelectedSession({ activeSessionId: "live" }, true);
    await Promise.resolve();
    const hashBeforeAdmission = location.hash;
    admit();
    await Promise.all([first, second]);
    expect(hashBeforeAdmission).toBe(initialHash);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(wire.call).toHaveBeenCalledExactlyOnceWith({ type: "prompt", activeSessionId: "live", message: "fixture" });
    expect(replaceState).toHaveBeenCalledTimes(1);
    expect(location.hash).toBe("#/session/live");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});

it("retries a fresh click after an invalidated create settles", async () => {
  const initial = "#/sessions?picker=1&launch=1";
  const location = { hash: initial };
  vi.stubGlobal("location", location);
  vi.stubGlobal("history", { replaceState: vi.fn() });
  const fetch = vi.fn(async () => new Response(JSON.stringify({ config: {}, prompt: null })));
  vi.stubGlobal("fetch", fetch);
  let started!: () => void;
  let complete!: () => void;
  const creating = new Promise<void>(resolve => { started = resolve; });
  vi.mocked(wire.call).mockImplementationOnce(() => {
    started();
    return new Promise(resolve => { complete = () => resolve({ activeSessionId: "old" }); });
  }).mockResolvedValueOnce({ activeSessionId: "retried" });
  try {
    const saved = { path: "/saved.jsonl", cwd: "/project", launch: true };
    const first = resumeSaved(saved);
    await creating;
    location.hash = "#/session/elsewhere";
    window.dispatchEvent(new Event("hashchange"));
    location.hash = initial;
    window.dispatchEvent(new Event("hashchange"));
    const second = resumeSaved(saved);
    await Promise.resolve();
    const callsBeforeSettlement = vi.mocked(wire.call).mock.calls.length;
    complete();
    await Promise.all([first, second]);
    expect(callsBeforeSettlement).toBe(1);
    expect(wire.call).toHaveBeenCalledTimes(2);
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(location.hash).toBe("#/session/retried");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});

it("does not navigate after leaving and returning to the same route", async () => {
  const initial = "#/sessions";
  const location = { hash: initial };
  vi.stubGlobal("location", location);
  let complete!: () => void;
  vi.mocked(wire.call).mockReturnValueOnce(new Promise(resolve => {
    complete = () => resolve({ activeSessionId: "resumed" });
  }));
  try {
    const opening = resumeSaved({ path: "/saved.jsonl", cwd: "/project" });
    location.hash = "#/session/elsewhere";
    window.dispatchEvent(new Event("hashchange"));
    location.hash = initial;
    window.dispatchEvent(new Event("hashchange"));
    complete();
    await opening;
    expect(location.hash).toBe(initial);
  } finally {
    vi.unstubAllGlobals();
  }
});

it.each([
  { navigated: false, fails: false, expected: "#/session/resumed" },
  { navigated: true, fails: false, expected: "#/session/other" },
  { navigated: true, fails: true, expected: "#/session/other" },
  { navigated: false, fails: true, expected: "#/sessions?continue=recent" },
])("handles resume with navigated=$navigated and fails=$fails", async ({ navigated, fails, expected }) => {
  const location = { hash: "#/sessions?continue=recent" };
  vi.stubGlobal("location", location);
  try {
    const failure = new Error("session unavailable");
    let complete!: () => void;
    vi.mocked(wire.call).mockReturnValueOnce(new Promise((resolve, reject) => {
      complete = () => fails ? reject(failure) : resolve({ activeSessionId: "resumed" });
    }));
    const opening = resumeSaved({ path: "/saved.jsonl", cwd: "/project" });
    if (navigated) location.hash = "#/session/other";
    complete();
    if (fails && !navigated) await expect(opening).rejects.toBe(failure);
    else await opening;
    expect(location.hash).toBe(expected);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("announces a deleted saved session so open lists drop it", async () => {
  vi.mocked(wire.call).mockResolvedValueOnce({});
  const removed: unknown[] = [];
  window.addEventListener(SAVED_REMOVED_EVENT, (event) => removed.push((event as CustomEvent).detail));
  await deleteSaved("/gone.jsonl");
  expect(removed).toEqual(["/gone.jsonl"]);
});
