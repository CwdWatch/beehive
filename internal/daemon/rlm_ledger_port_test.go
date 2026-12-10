package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRLMLedgerSpawnValidationFactoryAndDurableHeader(t *testing.T) {
	dir := t.TempDir()
	agentDir := filepath.Join(dir, "agent")
	sessionsDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessionsDir, 0700); err != nil {
		t.Fatal(err)
	}
	ledger := NewRLMChildLedger(agentDir, sessionsDir)
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "child-id", Parent: filepath.Join(sessionsDir, "parent.jsonl"), Child: filepath.Join(sessionsDir, "child.jsonl"), Depth: 1, Name: "worker", Factory: &RlmFactoryTag{SpecID: "spec", RunID: "run"}}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "other-id", Parent: filepath.Join(sessionsDir, "parent.jsonl"), Child: filepath.Join(sessionsDir, "child.jsonl"), Depth: 1, Name: "duplicate"}); err == nil {
		t.Fatal("duplicate live child path was accepted")
	}
	if err := ledger.AppendDelete("child-id", filepath.Join(sessionsDir, "child.jsonl"), RlmLedgerDeleteUser); err != nil {
		t.Fatal(err)
	}
	edges, _, err := ledger.Read()
	if err != nil {
		t.Fatal(err)
	}
	if len(edges) != 1 || !edges[0].Deleted || edges[0].Factory == nil || *edges[0].Factory != (RlmFactoryTag{SpecID: "spec", RunID: "run"}) {
		t.Fatalf("unexpected replayed edge: %#v", edges)
	}
	ledger = NewRLMChildLedger(agentDir, sessionsDir)
	reopened, _, err := ledger.Read()
	if err != nil || !reflect.DeepEqual(reopened, edges) {
		t.Fatalf("reopened ledger = %#v, err = %v; want %#v", reopened, err, edges)
	}
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "", Parent: "p", Child: "c", Depth: 1, Name: "n"}); err == nil {
		t.Fatal("invalid spawn was accepted")
	}
}

func TestRLMReplaySpawnReplacementAndInvalidUsage(t *testing.T) {
	data := []byte(`{"v":1,"op":"spawn","at":"a","childId":"id","parent":"old-parent","child":"child","depth":1,"name":"old","factory":{"specId":"s","runId":"r"}}` + "\n" + `{"v":1,"op":"spawn","at":"b","childId":"id","parent":"new-parent","child":"child","depth":2,"name":"new"}` + "\n")
	edges, errs := ReplayLedger(data)
	if len(errs) != 0 || len(edges) != 1 || edges[0].Parent != "new-parent" || edges[0].Name != "new" || edges[0].Factory != nil {
		t.Fatalf("spawn did not replace edge: %#v %v", edges, errs)
	}
	bad := []byte(`{"v":1,"op":"spawn","at":"a","childId":"id","parent":"p","child":"c","depth":1,"name":"n"}` + "\n" + `{"v":1,"op":"delete","at":"b","childId":"id","child":"c","reason":"user","usage":{"inputTokens":1,"outputTokens":2,"cost":-1}}` + "\n")
	edges, errs = ReplayLedger(bad)
	if len(errs) != 1 || len(edges) != 1 || edges[0].Deleted {
		t.Fatalf("invalid usage should reject the deletion record: %#v %v", edges, errs)
	}
}

func TestDeletedDescendantModelAndCostBreakdownFold(t *testing.T) {
	base := t.TempDir()
	agent := filepath.Join(base, "agent")
	sessions := filepath.Join(base, "sessions")
	artifact := filepath.Join(agent, RlmSessionArtifactsDir, "p", "q")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artifact, 0700); err != nil {
		t.Fatal(err)
	}
	ledger := NewRLMChildLedger(agent, sessions)
	parent := filepath.Join(sessions, "root.jsonl")
	child := filepath.Join(artifact, "child.jsonl")
	leaf := filepath.Join(artifact, "leaf.jsonl")
	for _, path := range []string{child, leaf} {
		if err := os.WriteFile(path, []byte(`{"type":"session","id":"x","timestamp":"t","cwd":"/"}`+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	modelA := []ModelUsageSummary{{Provider: "p", ID: "m", Input: 2, Cost: 1}}
	modelB := []ModelUsageSummary{{Provider: "p", ID: "m", Output: 3, Cost: 2}}
	for _, row := range []struct {
		id, parent, child string
		usage             *SessionUsageSummary
		models            []ModelUsageSummary
	}{
		{"c", parent, child, &SessionUsageSummary{InputTokens: 2, Cost: 1, CostBreakdown: &UsageCost{Input: 1, Total: 1}}, modelA},
		{"l", child, leaf, &SessionUsageSummary{OutputTokens: 3, Cost: 2, CostBreakdown: &UsageCost{Output: 2, Total: 2}}, modelB},
	} {
		if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: row.id, Parent: row.parent, Child: row.child, Depth: 1, Name: row.id}); err != nil {
			t.Fatal(err)
		}
		if err := ledger.AppendDeleteWithUsage(row.id, row.child, RlmLedgerDeleteUser, row.usage, row.models); err != nil {
			t.Fatal(err)
		}
	}
	edges, deleted, err := ledger.EdgesWithDeletedChildren()
	if err != nil {
		t.Fatal(err)
	}
	for _, edge := range edges {
		if edge.ChildID == "c" && !reflect.DeepEqual(edge.DeletedUsageByModel, modelA) {
			t.Errorf("parent edge own model usage = %+v, want %+v", edge.DeletedUsageByModel, modelA)
		}
	}
	rows := deleted[CanonicalSessionPath(parent)]
	if len(rows) != 1 {
		t.Fatalf("deleted rows=%+v", rows)
	}
	got := rows[0]
	if got.Usage.InputTokens != 2 || got.Usage.OutputTokens != 3 || got.Usage.Cost != 3 || got.Usage.CostBreakdown == nil || got.Usage.CostBreakdown.Total != 3 {
		t.Fatalf("folded usage=%+v", got.Usage)
	}
	if len(got.ByModel) != 1 || got.ByModel[0].Input != 2 || got.ByModel[0].Output != 3 || got.ByModel[0].Cost != 3 {
		t.Fatalf("folded model split=%+v", got.ByModel)
	}
}

func TestRLMReplayRenameDeleteJoinByUniqueChildID(t *testing.T) {
	data := []byte(`{"v":1,"op":"spawn","at":"a","childId":"id","parent":"p","child":"old-child","depth":1,"name":"old"}` + "\n" + `{"v":1,"op":"rename","at":"b","childId":"id","child":"new-child","name":"new"}` + "\n" + `{"v":1,"op":"delete","at":"c","childId":"id","child":"new-child","reason":"gc"}` + "\n")
	edges, errs := ReplayLedger(data)
	if len(errs) != 0 || len(edges) != 1 || edges[0].Name != "new" || !edges[0].Deleted || edges[0].DeleteReason != "gc" {
		t.Fatalf("child-id fallback did not update unique edge: %#v %v", edges, errs)
	}
}
