package core

import (
	agent "github.com/csmoke66/beehive/internal/agent"
	"testing"
)

func TestHeadlessSkipsEndTurnToolCall(t *testing.T) {
	answer := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: "answer"}}}}
	end := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "toolCall", ToolCall: &agent.ToolCall{Name: "end_turn"}}}}
	got := SelectHeadlessTerminalResult([]agent.AgentMessage{{Role: "assistant", Assistant: answer}, {Role: "assistant", Assistant: end}})
	if got.Primary == nil || got.Primary.Assistant != answer {
		t.Fatalf("selected %#v", got.Primary)
	}
}
