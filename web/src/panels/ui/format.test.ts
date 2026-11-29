import { describe, expect, it } from "vitest";
import { relativeTime, untilTime } from "./format";

describe("untilTime", () => {
  it("shows a future time as a countdown, not as past", () => {
    const now = Date.parse("2026-11-29T17:03:00Z");
    expect(untilTime("2026-11-29T17:19:00Z", now)).toBe("in 16m");
    expect(untilTime("2026-11-29T17:03:10Z", now)).toBe("now");
    expect(relativeTime("2026-11-29T17:19:00Z", now)).toBe("just now");
  });
});
