package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestHandleListHydratesPassiveChildMetadata(t *testing.T) {
	root := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", root)
	sessions := filepath.Join(root, "sessions")
	parent, child := "parent", "child"
	transcripts, err := core.TranscriptsForHome(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parent, child} {
		header := `{"type":"session","id":"` + id + `","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work"}`
		if id == child {
			header = `{"type":"session","id":"child","timestamp":"2026-01-01T00:00:00.000Z","cwd":"/work","parentSession":"parent","rlmDepth":1}`
		}
		if err := transcripts.Create(context.Background(), id, header); err != nil {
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
	var row passiveSummary
	for _, candidate := range rows {
		if passive, ok := candidate.(passiveSummary); ok {
			row = passive
			break
		}
	}
	if row == nil {
		t.Fatalf("no passive child in %#v", rows)
	}
	if row["spawnCode"] != code || row["rlmParentNodeId"] != node {
		t.Fatalf("passive metadata = %#v", row)
	}
}
