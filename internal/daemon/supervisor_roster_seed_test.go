package daemon

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestFamilyDescendsFromMatchesIntermediateRootAndBreaksCycles(t *testing.T) {
	parents := map[string]string{"/child": "/middle", "/middle": "/root"}
	if !FamilyDescendsFrom(parents, "/child", map[string]struct{}{filepath.Clean("/middle"): {}}) {
		t.Fatal("intermediate registered root should anchor family")
	}
	parents["/root"] = "/child"
	if FamilyDescendsFrom(parents, "/child", map[string]struct{}{filepath.Clean("/missing"): {}}) {
		t.Fatal("cycle without a root must stop")
	}
}

func TestSeededRosterSummaryIsEdgeOnlyAndHydratesDisplay(t *testing.T) {
	edge := RlmLedgerEdge{ChildID: "sub-1", Parent: "/sessions/parent.jsonl", Child: "/sessions/child.jsonl", Depth: 1, Name: "worker"}
	agentID, raw, file := SeededRosterSummary(edge)
	if agentID != "/sessions/parent.jsonl#sub-1" || file != "/sessions/child.jsonl" {
		t.Fatalf("identity/file: %q %q", agentID, file)
	}
	if !strings.HasPrefix(string(raw), `{"id":"child","lifecycle":"live","activity":"idle"`) {
		t.Fatalf("seed field order or fields changed: %s", raw)
	}
	var summary map[string]any
	if err := json.Unmarshal(raw, &summary); err != nil {
		t.Fatal(err)
	}
	if summary["cwd"] != "/sessions" || summary["messageCount"].(float64) != 0 {
		t.Fatalf("edge-only summary=%v", summary)
	}
}
