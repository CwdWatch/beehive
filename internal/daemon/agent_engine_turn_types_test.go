package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestDropTrailingAssistantRemovesOnlyFailedAssistant(t *testing.T) {
	user := agent.AgentMessage{User: &agent.UserMessage{Content: "prompt"}}
	failed := agent.AgentMessage{Assistant: &agent.AssistantMessage{StopReason: agent.StopReasonError}}
	loop := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Messages: []agent.AgentMessage{user, failed}}})

	DropTrailingAssistant(loop)

	got := loop.State().Messages
	if len(got) != 1 || got[0].User == nil || got[0].User.Content != "prompt" {
		t.Fatalf("messages after retry cleanup = %#v", got)
	}
}
