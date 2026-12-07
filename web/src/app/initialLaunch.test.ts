import { expect, it, vi } from "vitest";
import { wire } from "../wire";
import { openInitialLaunch } from "./initialLaunch";

vi.mock("../wire", async (importOriginal) => ({
  ...await importOriginal<typeof import("../wire")>(),
  wire: { call: vi.fn() },
}));

it("does not navigate after leaving and returning during initial session creation", async () => {
  const location = { hash: "#/initial-launch" };
  vi.stubGlobal("window", new EventTarget());
  vi.stubGlobal("location", location);
  vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ config: {}, prompt: null }))));
  let started!: () => void;
  let complete!: () => void;
  const creating = new Promise<void>(resolve => { started = resolve; });
  vi.mocked(wire.call).mockImplementationOnce(() => {
    started();
    return new Promise(resolve => { complete = () => resolve({ activeSessionId: "created" }); });
  });
  try {
    const opening = openInitialLaunch();
    await creating;
    location.hash = "#/sessions";
    window.dispatchEvent(new Event("hashchange"));
    location.hash = "#/initial-launch";
    window.dispatchEvent(new Event("hashchange"));
    complete();
    await opening;
    expect(location.hash).toBe("#/initial-launch");
  } finally {
    vi.mocked(wire.call).mockReset();
    vi.unstubAllGlobals();
  }
});
