package types

import (
	"encoding/json"
	"testing"
)

func TestLegacyLifecycleDiagnosticError(t *testing.T) {
	const row = `{"type":"agent_lifecycle_failure","timestamp":42,"error":"old failure","details":{"source":"run_with_lifecycle"}}`
	var got AssistantMessageDiagnostic
	if err := json.Unmarshal([]byte(row), &got); err != nil {
		t.Fatal(err)
	}
	if got.Error == nil || got.Error.Message != "old failure" || !got.DetailsPresent || string(got.Details.Values["source"]) != `"run_with_lifecycle"` {
		t.Fatalf("unexpected diagnostic: %+v", got)
	}
	if err := json.Unmarshal([]byte(`{"type":"provider_failure","timestamp":42,"error":"not an object"}`), &got); err == nil {
		t.Fatal("accepted a string error for an unrelated diagnostic")
	}
}
