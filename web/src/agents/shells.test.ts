import { describe, expect, it } from "vitest";
import { FINISHED_ROW_TTL_MS, visibleActivities, type Activity } from "./Shells";

const now = Date.parse("2026-11-30T05:00:00Z");
const row = (id: string, status: string, endedMsAgo: number): Activity => ({
  id, command: id, status, startedAt: new Date(now - endedMsAgo - 1000).toISOString(), durationMs: 1000,
});

describe("visibleActivities", () => {
  it("keeps running rows, drops cleared and stale finished rows", () => {
    const rows = [row("run", "running", FINISHED_ROW_TTL_MS * 2), row("fresh", "done", 60_000), row("old", "done", FINISHED_ROW_TTL_MS + 1), row("gone", "done", 1000)];
    const unknown: Activity = { id: "unknown", command: "x", status: "done" };
    expect(visibleActivities([...rows, unknown], new Set(["gone"]), now).map((r) => r.id)).toEqual(["run", "fresh"]);
  });
});
