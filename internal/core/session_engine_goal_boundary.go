package core

import (
	"encoding/json"
	agent "github.com/csmoke66/beehive/internal/agent"
)

// CustomMessageToLoopRow converts a custom session row into the agent wire row.
// Invalid or unsupported payloads return false.
func CustomMessageToLoopRow(message agent.AgentMessage) (agent.AgentMessage, bool) {
	if message.RoleName() != "custom" {
		return agent.AgentMessage{}, false
	}
	b, err := json.Marshal(message.Payload)
	if err != nil {
		return agent.AgentMessage{}, false
	}
	var row agent.AgentMessage
	if err = json.Unmarshal(b, &row); err != nil || row.RoleName() == "" {
		return agent.AgentMessage{}, false
	}
	return row, true
}
