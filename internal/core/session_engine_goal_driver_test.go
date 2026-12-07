package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRestoreGoalWithoutStreakResetsPreviousProgress(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	driver.noProgressStreak = 5
	objective := "finish work"
	driver.RestoreFromPersisted(types.GoalState{Status: types.GoalStatusActive, Objective: &objective})
	_, err := driver.NextContinuationMessage(manager, &agent.AssistantMessage{Timestamp: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := driver.NoProgressStreak(); got != 1 {
		t.Fatalf("first empty turn after restoring a goal without a streak: got %d, want 1", got)
	}
}
