package daemon

import (
	"encoding/json"
	"testing"
)

func TestWorkflowRunsCoalesceOnlyWhileActive(t *testing.T) {
	registry := NewWorkflowRunRegistry()
	input := json.RawMessage(`{"scope":"local"}`)
	first, duplicate := registry.Begin("g", "repair", input)
	if duplicate {
		t.Fatal("first run marked duplicate")
	}
	same, duplicate := registry.Begin("g", "repair", input)
	if !duplicate || same != first {
		t.Fatal("active duplicate did not coalesce")
	}
	registry.MarkRunning(first)
	status, _ := registry.Status(first)
	var value map[string]any
	_ = json.Unmarshal(status, &value)
	if value["state"] != "running" {
		t.Fatalf("status %s", status)
	}
	registry.Finish(first, json.RawMessage(`{"fixed":true}`), nil)
	next, duplicate := registry.Begin("g", "repair", input)
	if duplicate || next == first {
		t.Fatal("completed run incorrectly coalesced")
	}
}
