package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestAgentEndEventEmptyMessages(t *testing.T) {
	got, err := json.Marshal(AgentEventJSON(agent.AgentEvent{Kind: "agentEnd"}))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"messages":[],"type":"agent_end"}` {
		t.Fatalf("event = %s", got)
	}
}
