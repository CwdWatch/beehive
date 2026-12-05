package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestStaleActiveGoalFailureSkipsMalformedGoalState(t *testing.T) {
	var entries []types.FileEntry
	err := json.Unmarshal([]byte(`[
        {"type":"custom","customType":"thread_goal_state","data":{"active":true,"status":"active","tokensUsed":0,"timeUsedSeconds":0,"continuationsUsed":0}},
        {"type":"message","message":{"role":"assistant","stopReason":"error","errorMessage":"provider failed"}},
        {"type":"custom","customType":"thread_goal_state","data":{"active":true,"status":"active","tokensUsed":-1,"timeUsedSeconds":0,"continuationsUsed":0}}
    ]`), &entries)
	if err != nil {
		t.Fatal(err)
	}
	got := StaleActiveGoalFailure(entries)
	if got == nil || *got != "provider failed" {
		t.Fatalf("got %v, want provider failed", got)
	}
}
