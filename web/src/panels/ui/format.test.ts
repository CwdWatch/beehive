import { describe, expect, it } from "vitest";
import { fmtDuration, fuzzyFilter, fuzzyScore, relativeTime, untilTime } from "./format";

describe("fuzzyScore", () => {
  it("matches subsequences and rejects others", () => {
    expect(fuzzyScore("stg", "settings")).not.toBeNull();
    expect(fuzzyScore("xyz", "settings")).toBeNull();
  });
  it("ranks word-start and consecutive matches first", () => {
    expect(fuzzyFilter(["a-session-tree", "tree", "treetop"], "tree", (s) => s)[0]).toBe("tree");
  });
});

describe("relativeTime / fmtDuration", () => {
  it("formats ages", () => {
    const now = Date.parse("2026-01-01T12:00:00Z");
    expect(relativeTime("2026-01-01T11:00:00Z", now)).toBe("1h ago");
    expect(relativeTime("2025-12-30T12:00:00Z", now)).toBe("2d ago");
  });
  it("formats durations", () => {
    expect(fmtDuration(65_000)).toBe("1m 5s");
  });
});

describe("untilTime", () => {
  it("shows a future time as a countdown, not as past", () => {
    const now = Date.parse("2026-11-29T17:03:00Z");
    expect(untilTime("2026-11-29T17:19:00Z", now)).toBe("in 16m");
    expect(untilTime("2026-11-29T17:03:10Z", now)).toBe("now");
  });
});
