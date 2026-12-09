import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => ({
  call: vi.fn(), command: vi.fn(), note: vi.fn(), toast: vi.fn(),
}));
vi.mock("../wire", () => ({ wire: { call: mocks.call } }));
vi.mock("../panels/toasts", () => ({ errorText: (e: Error) => e.message }));
vi.mock("./store", () => ({
  command: mocks.command, note: mocks.note, toast: mocks.toast,
  openInfo: vi.fn(), sendPrompt: vi.fn(), startSideQuestion: vi.fn(),
  useChat: { getState: () => ({ activeSessionId: "synthetic", data: { state: {} } }) },
}));

import { runSlash } from "./slash";

beforeEach(() => { vi.resetAllMocks(); });

describe("chat slash command errors", () => {
  it("reports reload failures without claiming success, and accepts data-less success", async () => {
    mocks.call.mockRejectedValueOnce(new Error("reload failed")).mockResolvedValueOnce(undefined);
    expect(await runSlash("/reload", "followUp")).toBe(true);
    expect(mocks.note).toHaveBeenCalledWith("reload failed", "error");
    expect(mocks.toast).not.toHaveBeenCalled();
    await runSlash("/reload", "followUp");
    expect(mocks.call).toHaveBeenCalledWith({ type: "reload", activeSessionId: "synthetic" });
    expect(mocks.toast).toHaveBeenCalledWith("Reloaded keybindings, skills, and prompts");
  });

  it("does not misreport a failed read or an unavailable clipboard", async () => {
    mocks.command.mockResolvedValueOnce(undefined).mockResolvedValueOnce({ text: "hello" });
    await runSlash("/copy", "followUp");
    expect(mocks.note).not.toHaveBeenCalled();
    vi.stubGlobal("navigator", {});
    try {
      await runSlash("/copy", "followUp");
      expect(mocks.note).toHaveBeenCalledWith("Clipboard is unavailable", "error");
      expect(mocks.toast).not.toHaveBeenCalled();
    } finally { vi.unstubAllGlobals(); }
  });
});
