package core

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestGoalReadOnlyWireFixtures(t *testing.T) {
	for _, tc := range []struct{ name, state, response string }{
		{"idle", `{"active":false,"status":"idle","tokensUsed":0,"timeUsedSeconds":0,"continuationsUsed":0}`, `{"goal":null,"remaining_tokens":null,"completion_budget_report":null}`},
		{"active", `{"active":true,"status":"active","goalId":"g1","objective":"finish","tokenBudget":100,"tokensUsed":30,"timeUsedSeconds":12,"continuationsUsed":2,"createdAt":1,"updatedAt":2}`, `{"goal":{"goal_id":"g1","objective":"finish","status":"active","token_budget":100,"tokens_used":30,"time_used_seconds":12,"created_at":1,"updated_at":2},"remaining_tokens":70,"completion_budget_report":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state types.GoalState
			if err := json.Unmarshal([]byte(tc.state), &state); err != nil {
				t.Fatal(err)
			}
			gotState, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			gotResponse, err := json.Marshal(GoalHostResult(state, false))
			if err != nil {
				t.Fatal(err)
			}
			for _, pair := range [][2]string{{string(gotState), tc.state}, {string(gotResponse), tc.response}} {
				var got, want any
				if err := json.Unmarshal([]byte(pair[0]), &got); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal([]byte(pair[1]), &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("wire = %s, want %s", pair[0], pair[1])
				}
			}
		})
	}
}
