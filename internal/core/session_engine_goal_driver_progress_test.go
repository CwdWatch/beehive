package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestGoalRetriesSameFailedTurnAfterBackoff(t *testing.T) {
	manager := NewSessionManager(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "work", nil); err != nil {
		t.Fatal(err)
	}
	failure := "temporary server error"
	turn := &agent.AssistantMessage{Timestamp: time.Now().UnixMilli() + 1, StopReason: agent.StopReasonError, ErrorMessage: &failure}
	message, err := driver.NextContinuationMessage(manager, turn, TurnWithoutTools)
	if err != nil || message != nil || driver.BackoffWakeAt() == nil {
		t.Fatalf("initial failure: message=%v err=%v", message, err)
	}
	driver.noProgressBackoffUntilMS = uint64(time.Now().UnixMilli() - 1)
	message, err = driver.NextContinuationMessage(manager, turn, TurnWithoutTools)
	if err != nil || message == nil {
		t.Fatalf("retry after backoff: message=%v err=%v", message, err)
	}
}

func TestProgressMatchesSerializedAssistantContent(t *testing.T) {
	message := &agent.AssistantMessage{Content: []agent.AssistantContent{{Text: &agent.TextContent{Text: "progress"}}}}
	data, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	var restored agent.AssistantMessage
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if TurnProducedNoOutput(message) != TurnProducedNoOutput(&restored) {
		t.Fatal("progress classification changed after serialization")
	}
}

func TestGoalBackoffSurvivesIsolatedAutomaticPoll(t *testing.T) {
	manager := InMemory(t.TempDir())
	driver := NewGoalDriver()
	if _, err := driver.Start(manager, "work", nil); err != nil {
		t.Fatal(err)
	}
	wake := agent.AgentMessage{User: &agent.UserMessage{Content: GoalBackoffWakeMarkerText}}
	continuation := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": GoalContextCustomType, "details": map[string]any{"kind": "continuation"}}}
	poll := agent.AgentMessage{Assistant: &agent.AssistantMessage{Content: []agent.AssistantContent{{ToolCall: &agent.ToolCall{Name: "python_repl"}}}}}
	answer := &agent.AssistantMessage{Timestamp: time.Now().UnixMilli() + 1, StopReason: agent.StopReasonStop, Content: []agent.AssistantContent{{Text: &agent.TextContent{Text: "Waiting"}}}}
	activity := func(rows ...agent.AgentMessage) TurnActivity {
		rows = append(rows, agent.AgentMessage{Assistant: answer})
		session := AgentSession{Agent: agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Messages: rows}})}
		return session.LastTurnActivity()
	}
	for i, turn := range []TurnActivity{activity(continuation), activity(wake), activity(wake, poll), activity(continuation, poll), activity(continuation), activity(continuation, poll), activity(continuation, poll)} {
		answer.Timestamp++
		driver.noProgressBackoffUntilMS = 0 // let the previous timer expire
		before := nowMillis()
		message, err := driver.NextContinuationMessage(manager, answer, turn)
		want := min(continuationNoProgressBackoffBaseMS<<i, continuationNoProgressBackoffMaxMS)
		if err != nil || message != nil || driver.NoProgressStreak() != uint32(i+1) || driver.noProgressBackoffUntilMS < before+want {
			t.Fatalf("attempt %d: minted=%t streak=%d, want backoff %dms: %v", i+1, message != nil, driver.NoProgressStreak(), want, err)
		}
	}
	if activity(continuation, poll, poll) != TurnUsedTools || activity(wake, agent.AgentMessage{User: &agent.UserMessage{Content: "new input"}}, poll) != TurnUsedTools {
		t.Fatal("continued work or a new request must count as progress")
	}
	answer.Timestamp++
	inbox := agent.AgentMessage{Role: "custom", Payload: map[string]any{"customType": "inbox_notice"}}
	message, err := driver.NextContinuationMessage(manager, answer, activity(continuation, inbox, poll))
	if err != nil || message == nil || driver.NoProgressStreak() != 0 {
		t.Fatalf("work on a completion must resume immediately: %v, %v", message, err)
	}
}
