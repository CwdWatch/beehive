import { beforeEach, describe, expect, it, vi } from "vitest";

// A scripted daemon behind the real WireClient and chat store.
const storage = new Map<string, string>();
vi.stubGlobal("localStorage", { getItem: (k: string) => storage.get(k) ?? null, setItem: (k: string, v: string) => void storage.set(k, v) });
vi.stubGlobal("window", globalThis);
vi.stubGlobal("location", { host: "test", protocol: "http:", hash: "" });
vi.stubGlobal("history", { replaceState: vi.fn() });

let known = new Set<string>();
let releaseOlder: (() => void) | null = null;
let holdAttach = false;
let releaseAttach: (() => void) | null = null;
const received: any[] = [];
class FakeSocket {
  static OPEN = 1;
  readyState = 1;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: (() => void) | null = null;
  constructor() {
    queueMicrotask(() => this.reply({ type: "daemon_hello", protocol: { version: 7 }, supervisorGeneration: "sup:1" }));
  }
  reply(frame: unknown) {
    this.onmessage?.({ data: JSON.stringify(frame) });
  }
  send(text: string) {
    const { id, command } = JSON.parse(text);
    received.push(command);
    const ok = (data: unknown) => this.reply({ type: "response", id, success: true, data });
    const id_ = command.activeSessionId;
    if (command.type === "create") {
      known.add("new-id");
      return ok({ activeSessionId: "new-id" });
    }
    if (id_ && !known.has(id_)) return this.reply({ type: "response", id, success: false, error: `Unknown active session: ${id_}` });
    if (command.type === "attach") {
      const history = id_ === "paged-id" ? { historyBeforeEntryId: "e1", messages: [{ role: "user", content: "new" }] } : { messages: [] };
      const reply = () => ok({ snapshot: { state: { sessionFile: "/s/a.jsonl", cwd: "/work" }, ...history }, activeSessionId: id_ });
      if (holdAttach) { releaseAttach = reply; return; }
      return reply();
    }
    if (command.type === "set_service_tier") return ok({ serviceTier: "default" });
    if (command.type === "get_messages") {
      releaseOlder = () => ok({ messages: [{ role: "user", content: "old" }], more: false });
      return;
    }
    return ok({});
  }
}
vi.stubGlobal("WebSocket", FakeSocket);

import { wire } from "../wire";
import { resolveSessionId } from "../wire/sessionIds";
import { attachSession, compactNow, handleFrame, loadOlder, reconnectSession, setServiceTier, useChat } from "./store";
import { useToasts } from "../panels/toasts";

const creates = () => received.filter((c) => c.type === "create").map((c) => c.sessionPath);

describe("a daemon restart", () => {
  beforeEach(() => {
    received.length = 0;
  });

  it("recovers every call that still names the old active id, once, and routes later calls to the new id", async () => {
    known = new Set(["old-id"]);
    wire.connect();
    await vi.waitFor(() => expect(wire.status).toBe("ready"));
    await attachSession("old-id");
    expect(useChat.getState().attach).toBe("ready");

    // The daemon restarts: a new supervisor generation that no longer knows the old id.
    wire.hello!.supervisorGeneration = "sup:2";
    known = new Set();
    received.length = 0;
    await Promise.all([
      wire.call({ type: "list_kernel_bash", activeSessionId: "old-id" }),
      wire.call({ type: "heartbeats_list", activeSessionId: "old-id" }),
    ]);
    expect(creates()).toEqual(["/s/a.jsonl"]);
    expect(resolveSessionId("old-id")).toBe("new-id");

    received.length = 0;
    await wire.call({ type: "list_kernel_bash", activeSessionId: "old-id" });
    expect(received).toEqual([{ type: "list_kernel_bash", activeSessionId: "new-id" }]);
  });

  it("re-attaches under the new id after the restart", async () => {
    wire.hello!.supervisorGeneration = "sup:3";
    known = new Set();
    useChat.setState({ activeSessionId: null });
    await attachSession("old-id");
    expect(useChat.getState()).toMatchObject({ attach: "ready", activeSessionId: "new-id" });
  });

  it("does not bring back a session stopped or deleted while the same daemon runs", async () => {
    known = new Set(["child-id"]);
    await attachSession("child-id");
    known = new Set(["new-id"]);
    received.length = 0;
    await expect(wire.call({ type: "get_state", activeSessionId: "child-id" })).rejects.toThrow(/Unknown active session/);
    expect(creates()).toEqual([]);
  });

  it("does not resurrect a session just to kill it", async () => {
    known = new Set();
    await expect(wire.call({ type: "kill", activeSessionId: "other-id" })).rejects.toThrow(/Unknown active session/);
    expect(creates()).toEqual([]);
  });
});

describe("manual compaction", () => {
  it("lets the daemon decide whether to compact now or at the next step", async () => {
    known = new Set(["compact-id"]);
    wire.connect();
    await vi.waitFor(() => expect(wire.status).toBe("ready"));
    await attachSession("compact-id");
    received.length = 0;
    await compactNow();
    expect(received).toEqual([{ type: "compact", activeSessionId: "compact-id", whenBusy: "boundary" }]);
  });
});

describe("service tier settings", () => {
  it("sends explicit default and warns when the effective tier differs", async () => {
    known = new Set(["tier-id"]);
    wire.connect();
    await vi.waitFor(() => expect(wire.status).toBe("ready"));
    await attachSession("tier-id");
    received.length = 0;
    useToasts.setState({ toasts: [] });
    await setServiceTier("default");
    expect(received.find((c) => c.type === "set_service_tier")).toEqual({ type: "set_service_tier", activeSessionId: "tier-id", serviceTier: "default" });
    expect(useToasts.getState().toasts).toEqual([]);
    await setServiceTier("flex");
    expect(useToasts.getState().toasts).toMatchObject([{ tone: "warning", text: "Service tier flex is not supported by this model; using default" }]);
  });
});

describe("the wire and chat store under races", () => {
  it("keeps delivering frames to every subscriber when one throws", () => {
    const seen: string[] = [];
    vi.spyOn(console, "error").mockImplementation(() => undefined);
    const offs = [wire.onFrame(() => { throw new Error("boom"); }), wire.onFrame((f) => seen.push(f.type))];
    (wire as any).socket.reply({ type: "heartbeats_changed" });
    offs.forEach((off) => off());
    expect(seen).toEqual(["heartbeats_changed"]);
  });

  it("keeps the transcript on screen while it re-attaches after a reconnect", async () => {
    known = new Set(["paged-id"]);
    await attachSession("paged-id");
    const before = useChat.getState().data.messages;
    const pending = reconnectSession("paged-id");
    expect(useChat.getState()).toMatchObject({ attach: "ready" });
    expect(useChat.getState().data.messages).toBe(before);
    await pending;
    expect(useChat.getState()).toMatchObject({ attach: "ready", activeSessionId: "paged-id" });
  });

  it("keeps a session closure received during reconnect", async () => {
    known = new Set(["paged-id"]);
    await attachSession("paged-id");
    const offFrame = wire.onFrame(handleFrame);
    holdAttach = true;
    const pending = reconnectSession("paged-id");
    await vi.waitFor(() => expect(releaseAttach).not.toBeNull());
    (wire as any).socket.reply({ type: "session_closed", activeSessionId: "paged-id", reason: "stopped" });
    holdAttach = false;
    releaseAttach!();
    releaseAttach = null;
    await pending;
    offFrame();
    expect(useChat.getState().attach).toBe("closed");
  });

  it("drops older messages that arrive after the page switched sessions", async () => {
    known = new Set(["paged-id", "other-id"]);
    await attachSession("paged-id");
    const loading = loadOlder();
    await vi.waitFor(() => expect(releaseOlder).not.toBeNull());
    await attachSession("other-id");
    releaseOlder!();
    await loading;
    expect(useChat.getState().data.messages).toEqual([]);
    expect(useChat.getState().loadingOlder).toBe(false);
  });
});
