import { expect, it, vi } from "vitest";
import { wire } from "../wire";
import { resumeSaved } from "./sessionActions";

vi.mock("../wire", () => ({ wire: { call: vi.fn() } }));

it("leaves a newer browser route alone when resume finishes", async () => {
  const location = { hash: "#/sessions?continue=recent" };
  vi.stubGlobal("location", location);
  try {
    let complete!: (data: { activeSessionId: string }) => void;
    vi.mocked(wire.call).mockReturnValueOnce(new Promise(resolve => { complete = resolve; }));
    const opening = resumeSaved({ path: "/saved.jsonl", cwd: "/project" });
    location.hash = "#/session/other";
    complete({ activeSessionId: "resumed" });
    await opening;
    expect(location.hash).toBe("#/session/other");
  } finally {
    vi.unstubAllGlobals();
  }
});
