package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBuiltHandlesGoalPublicationIgnoresElapsedAge(t *testing.T) {
	id := "goal-1"
	goal := types.GoalState{Status: types.GoalStatusActive, GoalID: &id, TimeUsedSeconds: 3}
	handles := &BuiltHandles{}
	if handles.publishGoal(&goal) == nil {
		t.Fatal("initial goal should publish")
	}
	goal.TimeUsedSeconds = 4
	if handles.publishGoal(&goal) != nil {
		t.Fatal("elapsed age alone should not republish")
	}
	goal.TokensUsed = 1
	if handles.publishGoal(&goal) == nil {
		t.Fatal("semantic goal change should publish")
	}
}
