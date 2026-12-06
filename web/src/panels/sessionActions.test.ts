import { expect, it, vi } from "vitest";
import { wire } from "../wire";
import { resumeSaved } from "./sessionActions";

vi.mock("../wire", async (importOriginal) => ({
  ...await importOriginal<typeof import("../wire")>(),
  wire: { call: vi.fn() },
}));

it("claims launch settings only when confirming a saved session", async () => {
  const location = { hash: "#/sessions?continue=recent&launch=1" };
  vi.stubGlobal("location", location);
  const fetch = vi.fn(async () => new Response(JSON.stringify({ config: { model: "example" }, prompt: { type: "prompt", message: "private fixture" } })));
  vi.stubGlobal("fetch", fetch);
  vi.mocked(wire.call).mockResolvedValueOnce({ activeSessionId: "resumed" }).mockResolvedValueOnce({});
  try {
    await resumeSaved({ path: "/saved.jsonl", cwd: "/project", launch: true });
    expect(fetch).toHaveBeenCalledWith("/api/initial-launch", { method: "POST", credentials: "same-origin" });
    expect(wire.call).toHaveBeenNthCalledWith(1, { type: "create", sessionPath: "/saved.jsonl", name: undefined, config: { cwd: "/project", executionMode: "interactive", model: "example" } });
    expect(wire.call).toHaveBeenNthCalledWith(2, { type: "prompt", activeSessionId: "resumed", message: "private fixture" });
    expect(location.hash).toBe("#/session/resumed");
  } finally {
    vi.mocked(wire.call).mockReset();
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
