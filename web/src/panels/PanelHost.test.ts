import { afterEach, describe, expect, it, vi } from "vitest";
import { dispatchSlash } from "./PanelHost";
import { usePanel } from "./store";
import { wire, WorkflowInput } from "../wire";
import { toast } from "./toasts";

const session = "synthetic-session";
afterEach(() => { vi.restoreAllMocks(); usePanel.getState().close(); });

describe("workflow slash dispatch", () => {
  it("opens the panel without JSON and sends JSON arguments without losing numeric precision", async () => {
    vi.spyOn(toast, "success").mockImplementation(() => {});
    vi.spyOn(toast, "error").mockImplementation(() => {});
    const call = vi.spyOn(wire, "call").mockResolvedValue({});
    dispatchSlash("run", "", session);
    expect(usePanel.getState().open).toMatchObject({ name: "workflows", activeSessionId: session });
    usePanel.getState().close();
    dispatchSlash("run", 'example {"n":9007199254740993}', session);
    expect(usePanel.getState().open).toBeNull();
    expect(call).toHaveBeenCalledWith({ type: "run_workflow", activeSessionId: session, name: "example", input: new WorkflowInput('{"n":9007199254740993}'), interrupt: false, continueTurn: false });
    dispatchSlash("run", "example [1]", session);
    expect(call).toHaveBeenCalledTimes(1);
    await Promise.resolve();
  });

  it("uses the daemon parser and existing heartbeat operations", async () => {
    const info = vi.spyOn(toast, "info").mockImplementation(() => {});
    vi.spyOn(toast, "success").mockImplementation(() => {});
    vi.spyOn(toast, "error").mockImplementation(() => {});
    const call = vi.spyOn(wire, "call");
    call.mockResolvedValueOnce({ action: "status" }).mockResolvedValueOnce({ heartbeat: { status: "active", prompt: "check" } });
    dispatchSlash("heartbeat", "status", session);
    await vi.waitFor(() => expect(info).toHaveBeenCalledWith("Heartbeat active: check"));
    expect(call).toHaveBeenNthCalledWith(2, { type: "heartbeat_get", activeSessionId: session });
    call.mockResolvedValueOnce({ action: "set", schedule: "every 2h", instruction: "check", deliveryMode: "follow_up" }).mockResolvedValueOnce({ heartbeat: {} });
    dispatchSlash("heartbeat", "every 2h check --follow-up", session);
    await vi.waitFor(() => expect(call).toHaveBeenCalledTimes(4));
    expect(call).toHaveBeenNthCalledWith(4, { type: "heartbeat_set", activeSessionId: session, schedule: "every 2h", prompt: "check", deliveryMode: "follow_up" });
    call.mockResolvedValueOnce({ action: "pause" }).mockResolvedValueOnce({ heartbeat: {} });
    dispatchSlash("heartbeat", "pause", session);
    await vi.waitFor(() => expect(info).toHaveBeenCalledWith("Heartbeat paused"));
    expect(call).toHaveBeenNthCalledWith(6, { type: "heartbeat_update", activeSessionId: session, action: "pause" });
  });
});
