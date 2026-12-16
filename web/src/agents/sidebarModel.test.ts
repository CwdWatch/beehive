import { describe, expect, it } from "vitest";
import { buildForest } from "./roster";
import { inactiveEntries, sidebarSections } from "./sidebarModel";

const entry = (id: string, status: "running" | "idle" | "inactive", extra: Record<string, unknown> = {}) => ({ agentId: id, status, summary: { sessionId: id, ...extra } });

describe("sidebarSections", () => {
  it("lists custom groups by label first, then ungrouped trees by status, subagents under their parent", () => {
    const roster = [
      entry("a", "inactive"),
      entry("b", "running"),
      entry("c", "idle"),
      entry("d", "idle"),
      entry("kid", "running", { runtimeKind: "subagent", rlmChildId: "k", parentSessionPath: "b" }),
    ];
    const sections = sidebarSections(buildForest(roster), { c: "zeta", d: "alpha" });
    expect(sections.map((s) => [s.title, s.roots.map((r) => [r.entry.agentId, r.children.map((k) => k.entry.agentId)])])).toEqual([
      ["alpha", [["d", []]]],
      ["zeta", [["c", []]]],
      ["Running", [["b", ["kid"]]]],
      ["Inactive", [["a", []]]],
    ]);
  });

  it("keeps a saved depth-zero fork beside its source while nesting children", () => {
    const parent = entry("root", "idle");
    const base = { parentSessionPath: "root", cwd: "/w", created: "", modified: "", messageCount: 1, firstMessage: "hi" };
    const saved = inactiveEntries([parent], [
      { ...base, id: "fork", path: "fork", rlmDepth: 0 },
      { ...base, id: "child", path: "child", rlmDepth: 1 },
      { ...base, id: "legacy", path: "legacy" },
    ]);
    const forest = buildForest([parent, ...saved]);
    expect(forest.map((r) => [r.entry.agentId, r.children.map((k) => k.entry.agentId)])).toEqual([
      ["root", ["saved:child", "saved:legacy"]],
      ["saved:fork", []],
    ]);
  });

  it("adds saved sessions that the roster does not cover as inactive entries", () => {
    const saved = [
      { id: "s1", path: "/p/s1.jsonl", cwd: "/w", name: "old", created: "", modified: "", messageCount: 3, firstMessage: "hi" },
      { id: "live", path: "/p/live.jsonl", cwd: "/w", created: "", modified: "", messageCount: 3, firstMessage: "hi" },
      { id: "empty", path: "/p/e.jsonl", cwd: "/w", created: "", modified: "", messageCount: 0, firstMessage: "" },
    ];
    expect(inactiveEntries([entry("live", "idle")], saved).map((e) => [e.agentId, e.status])).toEqual([["saved:/p/s1.jsonl", "inactive"]]);
  });
});
