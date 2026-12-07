package core

import (
	"encoding/json"
	"reflect"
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

func TestGoalAccountingSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	manager := Persisted(dir, dir)
	driver := NewGoalDriver()
	budget := uint64(100)
	if _, err := driver.Start(manager, "work", &budget); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.RecordAssistantUsage(manager, "a1", types.Usage{Input: 40, Output: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.NextContinuationMessage(manager, nil); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, manager.SessionFile())
	restored := LoadPersistedGoalDriver(reopened)
	if got := restored.State(); got.TokensUsed != 50 || got.ContinuationsUsed != 1 || got.TokenBudget == nil || *got.TokenBudget != 100 {
		t.Fatalf("restored state: %+v", got)
	}
	message, err := restored.NextContinuationMessage(reopened, nil)
	if err != nil || message == nil {
		t.Fatalf("mint: %v, %v", message, err)
	}
	want := "[goal: continuation]\n\n" + GoalContextPrompt(*restored.State(), GoalContextContinuation)
	if message.Content.Text != want {
		t.Fatalf("content = %q, want %q", message.Content.Text, want)
	}
	var details GoalContextDetails
	if err := json.Unmarshal(message.Details, &details); err != nil {
		t.Fatal(err)
	}
	expected := GoalContextDetails{Kind: GoalContextContinuation, GoalID: restored.State().GoalID, Objective: "work", Status: types.GoalStatusActive, ContinuationsUsed: 2}
	if !reflect.DeepEqual(details, expected) {
		t.Fatalf("details = %+v, want %+v", details, expected)
	}
}
