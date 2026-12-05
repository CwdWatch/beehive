package daemon

import (
	"os"
	"path/filepath"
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
	data, err := os.ReadFile(ledger.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || data[0] != '{' {
		t.Fatalf("missing durable metadata header: %q", data)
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
