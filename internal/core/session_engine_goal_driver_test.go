package core

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRestoreGoalWithoutStreakResetsPreviousProgress(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	driver.noProgressStreak = 5
	objective := "finish work"
	driver.RestoreFromPersisted(types.GoalState{Status: types.GoalStatusActive, Objective: &objective})
	_, err := driver.NextContinuationMessage(manager, &agent.AssistantMessage{Timestamp: 1}, TurnUsedTools)
	if err != nil {
		t.Fatal(err)
	}
	if got := driver.NoProgressStreak(); got != 1 {
		t.Fatalf("first empty turn after restoring a goal without a streak: got %d, want 1", got)
	}
}

// A goal turn that only reported "waiting on the workers" used to mint the next continuation at
// once, so a waiting parent burned a turn every few seconds.
func TestTalkOnlyGoalTurnBacksOff(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "work", nil); err != nil {
		t.Fatal(err)
	}
	text := "Waiting on the workers."
	turn := &agent.AssistantMessage{Timestamp: time.Now().UnixMilli() + 1, Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: text}}}}
	message, err := driver.NextContinuationMessage(manager, turn, TurnWithoutTools)
	if err != nil || message != nil || driver.BackoffWakeAt() == nil {
		t.Fatalf("talk-only turn: message=%v err=%v backoff=%v", message, err, driver.BackoffWakeAt())
	}
	turn.Timestamp++
	driver.noProgressBackoffUntilMS = 0
	if message, err := driver.NextContinuationMessage(manager, turn, TurnUsedTools); err != nil || message == nil {
		t.Fatalf("tool turn: message=%v err=%v", message, err)
	}
}

func TestGoalAccountingSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", dir)
	manager := Persisted(dir, dir)
	driver := NewGoalDriver()
	budget := uint64(100)
	if _, err := driver.Start(manager, "work", &budget); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.RecordAssistantUsage(manager, "a1", types.Usage{Input: 40, Output: 10}); err != nil {
		t.Fatal(err)
	}
	if _, err := driver.NextContinuationMessage(manager, nil, TurnUsedTools); err != nil {
		t.Fatal(err)
	}
	reopened := OpenSession(dir, dir, manager.SessionFile())
	restored := LoadPersistedGoalDriver(reopened)
	if got := restored.State(); got.TokensUsed != 50 || got.ContinuationsUsed != 1 || got.TokenBudget == nil || *got.TokenBudget != 100 {
		t.Fatalf("restored state: %+v", got)
	}
	message, err := restored.NextContinuationMessage(reopened, nil, TurnUsedTools)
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
