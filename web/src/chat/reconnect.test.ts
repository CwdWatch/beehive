import { beforeEach, describe, expect, it, vi } from "vitest";

const storage = new Map<string, string>();
vi.stubGlobal("localStorage", {
  getItem: (key: string) => storage.get(key) ?? null,
  setItem: (key: string, value: string) => void storage.set(key, value),
});

const calls: any[] = [];
let attachResponses: Array<() => any> = [];
vi.mock("../wire", () => ({
  WireError: class extends Error {},
  wire: {
    status: "ready",
    call: vi.fn(async (command: any) => {
      calls.push(command);
      if (command.type === "attach") return attachResponses.shift()!();
      if (command.type === "create") return { activeSessionId: "new-id" };
      return {};
    }),
    request: vi.fn(async () => ({})),
  },
}));
const navigate = vi.fn();
vi.mock("../app/router", () => ({ navigate: (route: unknown) => navigate(route) }));

import { reconnectSession, useChat } from "./store";

const attached = { state: { sessionFile: "/s/a.jsonl", cwd: "/work" }, messages: [] };

describe("reconnectSession", () => {
  beforeEach(() => {
    calls.length = 0;
    navigate.mockClear();
  });

  it("resumes the saved session under the new active id when the restarted daemon does not know the old one", async () => {
    attachResponses = [
      () => ({ snapshot: attached, activeSessionId: "old-id" }),
      () => {
        throw new Error("Unknown active session: old-id");
      },
    ];
    await reconnectSession("old-id");
    expect(useChat.getState().attach).toBe("ready");
    await reconnectSession("old-id");
    expect(calls.filter((c) => c.type === "create")).toEqual([
      { type: "create", sessionPath: "/s/a.jsonl", name: undefined, config: { cwd: "/work", executionMode: "interactive" } },
    ]);
    expect(navigate).toHaveBeenCalledWith({ name: "session", activeSessionId: "new-id" });
  });

  it("resumes a stale id remembered before a page reload", async () => {
    localStorage.setItem("bh.resumableSessions", JSON.stringify({ "stale-id": { sessionFile: "/s/b.jsonl", cwd: "/w2" } }));
    useChat.setState({ activeSessionId: null });
    attachResponses = [() => { throw new Error("Unknown active session: stale-id"); }];
    await reconnectSession("stale-id");
    expect(calls.filter((c) => c.type === "create").map((c) => c.sessionPath)).toEqual(["/s/b.jsonl"]);
    expect(navigate).toHaveBeenCalledWith({ name: "session", activeSessionId: "new-id" });
  });
});
