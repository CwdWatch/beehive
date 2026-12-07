package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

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
