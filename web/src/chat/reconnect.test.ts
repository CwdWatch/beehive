import { beforeEach, describe, expect, it, vi } from "vitest";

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
});
