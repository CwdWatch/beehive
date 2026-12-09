import { beforeEach, expect, it, vi } from "vitest";

const runSlash = vi.hoisted(() => vi.fn().mockResolvedValue(true));
vi.mock("../chat/slash", () => ({ runSlash }));

import { dispatchSlash } from "./PanelHost";
import { toast } from "./toasts";

beforeEach(() => { vi.stubGlobal("window", { dispatchEvent: vi.fn() }); });

it("runs chat commands and aliases from the palette for an open session", () => {
  dispatchSlash("usage", "all", "active");
  expect(runSlash).toHaveBeenCalledWith("/context all", "steer");
});

it("does not run a chat command without an open session", () => {
  const notice = vi.spyOn(toast, "info").mockImplementation(() => {});
  vi.stubGlobal("location", { hash: "#/sessions" });
  runSlash.mockClear();
  try {
    dispatchSlash("compact", "");
    expect(runSlash).not.toHaveBeenCalled();
    expect(notice).toHaveBeenCalledWith("Open a session first");
  } finally {
    notice.mockRestore();
    vi.unstubAllGlobals();
  }
});
