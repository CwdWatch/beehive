import { describe, expect, it } from "vitest";
import { applyRosterUpdate, buildForest, flatten, isUnnamedEmpty, removedSubagentFiles, type RosterEntry } from "./roster";
import { inactiveEntries } from "./sidebarModel";

const entry = (agentId: string, summary: Record<string, any> = {}, status: RosterEntry["status"] = "idle"): RosterEntry => ({ agentId, status, summary });

describe("applyRosterUpdate", () => {
  it("upserts, removes and resyncs", () => {
    let roster = applyRosterUpdate([], { changed: [entry("a"), entry("b")] });
    roster = applyRosterUpdate(roster, { changed: [entry("a", { x: 1 }, "running")], removed: ["b"] });
    expect(roster).toEqual([entry("a", { x: 1 }, "running")]);
    expect(applyRosterUpdate(roster, { resync: true, changed: [entry("z")] })).toEqual([entry("z")]);
  });

  it("gives entries the daemon sent without a summary an empty one", () => {
    const bare = { agentId: "a", status: "idle" } as RosterEntry;
    expect(applyRosterUpdate([], { changed: [bare] })).toEqual([entry("a")]);
    expect(buildForest(applyRosterUpdate([], { changed: [bare] }))).toHaveLength(1);
  });
});

describe("buildForest", () => {
  it("nests subagents under their parent and sorts running first", () => {
    const roster = [
      entry("p", { sessionId: "p", sessionFile: "/s/p.jsonl" }),
      entry("p#c1", { runtimeKind: "subagent", rlmChildId: "c1", parentSessionPath: "/s/p.jsonl" }),
      entry("q", { sessionId: "q" }, "running"),
    ];
    const forest = buildForest(roster);
    expect(forest.map((n) => n.entry.agentId)).toEqual(["q", "p"]);
    expect(forest[1].children.map((n) => n.entry.agentId)).toEqual(["p#c1"]);
    expect(flatten(forest, new Set(["p"])).map((n) => n.entry.agentId)).toEqual(["q", "p"]);
  });
});

describe("child reopened as a plain session", () => {
  it("still nests under the parent its file names", () => {
    const roster = [
      entry("p", { sessionId: "p", sessionFile: "/s/p.jsonl" }),
      entry("c", { runtimeKind: "top-level", rlmDepth: 1, parentSessionPath: "/s/p.jsonl" }),
    ];
    expect(buildForest(roster)[0].children.map((n) => n.entry.agentId)).toEqual(["c"]);
  });
});

describe("revived and deleted subagents", () => {
  const child = { runtimeKind: "subagent", rlmChildId: "c1", parentSessionPath: "/s/p.jsonl", sessionFile: "/s/c1.jsonl", sessionId: "c1" };

  it("shows a child once when a top-level worker resumed its file", () => {
    const roster = [
      entry("p", { sessionId: "p", sessionFile: "/s/p.jsonl" }),
      entry("p#c1", child, "inactive"),
      entry("w1", { runtimeKind: "top-level", sessionFile: "/s/c1.jsonl", sessionId: "c1", parentSessionPath: "/s/p.jsonl" }, "running"),
    ];
    const forest = buildForest(roster);
    expect(forest.map((n) => n.entry.agentId)).toEqual(["p"]);
    expect(forest[0].children.map((n) => [n.entry.agentId, n.entry.status])).toEqual([["w1", "running"]]);
  });

  it("hides a deleted subagent's saved row after the daemon removes it", () => {
    const roster = [entry("p", { sessionFile: "/s/p.jsonl" }), entry("p#c1", child, "inactive")];
    const update = { removed: ["p#c1"] };
    const gone = removedSubagentFiles(roster, update);
    const saved = [{ path: "/s/c1.jsonl", id: "c1", cwd: "/", name: "kid", created: "", modified: "", messageCount: 3, firstMessage: "", parentSessionPath: "/s/p.jsonl" }];
    const rest = applyRosterUpdate(roster, update);
    expect(inactiveEntries(rest, saved)).toHaveLength(1);
    expect(inactiveEntries(rest, saved, gone)).toEqual([]);
  });
});

describe("isUnnamedEmpty", () => {
  it("hides saved empty drafts but keeps a just-created resident session", () => {
    const draft = { lifecycle: "draft", messageCount: 0 };
    expect(isUnnamedEmpty(entry("saved", draft, "inactive"))).toBe(true);
    expect(isUnnamedEmpty(entry("fresh", draft, "idle"))).toBe(false);
  });
});
