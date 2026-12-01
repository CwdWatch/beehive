import { beforeEach, describe, expect, it, vi } from "vitest";

const calls: any[] = [];
let replies: Record<string, any> = {};
vi.mock("../wire", () => ({ wire: { call: vi.fn(async (c: any) => (calls.push(c), replies[c.type] ?? {})) } }));
vi.mock("../panels/toasts", () => ({ toast: { success: vi.fn(), error: vi.fn() }, errorText: String }));

import { runDestructive } from "./useAgentActions";

const child = (status: "running" | "idle") => ({
  agentId: "p#c", status,
  summary: { runtimeKind: "subagent", rlmChildId: "c", parentActiveSessionId: "p", activeSessionId: "cs", parentSessionPath: "/p" },
});

describe("runDestructive", () => {
  beforeEach(() => { calls.length = 0; replies = {}; });

  it("aborts a busy child whose tracked run already settled", async () => {
    replies = { cancel_rlm_child: { cancelled: false } };
    await runDestructive(child("running") as any);
    expect(calls.map((c) => c.type)).toEqual(["cancel_rlm_child", "abort"]);
    expect(calls[1].activeSessionId).toBe("cs");
  });

  it("stops a running child before deleting it", async () => {
    let first = true;
    replies = { cancel_rlm_child: { cancelled: true } };
    Object.defineProperty(replies, "delete_rlm_subagent", { get: () => (first ? ((first = false), { deleted: false, reason: "running" }) : { deleted: true }) });
    await runDestructive(child("idle") as any);
    expect(calls.map((c) => c.type)).toEqual(["delete_rlm_subagent", "cancel_rlm_child", "delete_rlm_subagent"]);
  });
});
