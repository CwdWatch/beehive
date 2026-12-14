import { afterEach, describe, expect, it, vi } from "vitest";
import { BackendUnavailable, send } from "./http";

afterEach(() => vi.unstubAllGlobals());

describe("send", () => {
  it("reports a 404 that carries the server's error as that error, not as a missing endpoint", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("No such file or directory (os error 2)", { status: 404 })));
    const failure = (await send("/files?cwd=/gone&prefix=").catch((reason: unknown) => reason)) as Error;
    expect(failure).not.toBeInstanceOf(BackendUnavailable);
    expect(String(failure.message)).toContain("No such file or directory");
  });

  it("reports an empty 404 as a missing endpoint", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 404 })));
    await expect(send("/nope")).rejects.toBeInstanceOf(BackendUnavailable);
  });
});
