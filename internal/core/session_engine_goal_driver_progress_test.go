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
