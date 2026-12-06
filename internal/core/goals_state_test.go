package core

import (
	"encoding/json"
	"reflect"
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

func TestActiveGoalStateSkipsMalformedTransitionRecords(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	for _, record := range []string{
		`{"active":true,"status":"active","goalId":"g1","objective":"finish","tokensUsed":2,"timeUsedSeconds":3,"continuationsUsed":1}`,
		`{"active":true,"status":"active","tokensUsed":-1,"timeUsedSeconds":0,"continuationsUsed":0}`,
		`{"active":true,"status":"unknown","tokensUsed":0,"timeUsedSeconds":0,"continuationsUsed":0}`,
	} {
		if _, err := manager.AppendCustomEntry(GoalStateCustomType, json.RawMessage(record)); err != nil {
			t.Fatal(err)
		}
	}
	var want types.GoalState
	if err := json.Unmarshal([]byte(`{"active":true,"status":"active","goalId":"g1","objective":"finish","tokensUsed":2,"timeUsedSeconds":3,"continuationsUsed":1}`), &want); err != nil {
		t.Fatal(err)
	}
	if got := manager.ActiveGoalState(); got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("goal = %#v, want %#v", got, want)
	}
}
