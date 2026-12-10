package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHandleListHydratesPassiveChildMetadata(t *testing.T) {
	root := t.TempDir()
	sessions := filepath.Join(root, "sessions")
	parent := filepath.Join(sessions, "parent.jsonl")
	child := filepath.Join(root, "child", "session.jsonl")
	for _, path := range []string{parent, child} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		id := "parent"
		if path == child {
			id = "child"
		}
		if err := os.WriteFile(path, []byte(`{"type":"session","id":"`+id+`","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ledger := NewRLMChildLedger(root, sessions)
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "sub-child", Parent: parent, Child: child, Depth: 1, Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	code, node := "spawn code", "parent-node"
	if _, err := WriteRLMSubagentDisplay(root, RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: "sub-child", SessionName: "worker", SessionDir: filepath.Dir(child), SessionFile: child, Status: "running", SpawnCode: &code, RLMParentNodeID: &node}); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{AgentDir: root, SocketPath: filepath.Join(root, "sock")})
	if err != nil {
		t.Fatal(err)
	}
	all := true
	response := supervisor.HandleList(context.Background(), "cmd", "list", &all, nil, &sessions)
	if !response.Success {
		t.Fatalf("list failed: %v", response.Error)
	}
	rows := response.Data.(map[string]any)["sessions"].([]any)
	if len(rows) != 2 {
		t.Fatalf("rows = %#v", rows)
	}
	row, ok := rows[1].(passiveSummary)
	if !ok {
		t.Fatalf("passive row = %#v", rows[1])
	}
	if row["spawnCode"] != code || row["rlmParentNodeId"] != node {
		t.Fatalf("passive metadata = %#v", row)
	}
}
