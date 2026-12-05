package daemon

import (
	"encoding/json"
	"testing"
)

func TestCreateSessionResourcesPreservesExecutionMode(t *testing.T) {
	var resources CreateSessionResources
	if err := json.Unmarshal([]byte(`{"executionMode":"interactive"}`), &resources); err != nil {
		t.Fatal(err)
	}
	if resources.ExecutionMode == nil || *resources.ExecutionMode != "interactive" {
		t.Fatalf("execution mode = %v", resources.ExecutionMode)
	}
	var child CreateSessionResources
	if err := json.Unmarshal([]byte(`{}`), &child); err != nil {
		t.Fatal(err)
	}
	if child.ExecutionMode != nil {
		t.Fatalf("absent execution mode = %v", *child.ExecutionMode)
	}
}
