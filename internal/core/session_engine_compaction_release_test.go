package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestCompactionEstimatesReleasedResultsAcrossUsageAnchors(t *testing.T) {
	result := agent.ToolResultMessage{ToolCallID: "a", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText(strings.Repeat("x", 400))}}
	release := agent.ToolResultMessage{ToolCallID: "r", ToolName: types.PythonToolName, Content: []agent.ToolResultContent{agent.ToolResultText("ok")}, Details: map[string]any{"releaseToolOutputs": "last"}}
	anchor := agent.AssistantMessage{Usage: agent.Usage{TotalTokens: 200}, StopReason: agent.StopReasonStop}
	messages := []AgentMessage{{Role: "toolResult", ToolResult: &result}, {Role: "assistant", Assistant: &anchor}, {Role: "toolResult", ToolResult: &release}}
	placeholder := uint64((len(RELEASED_TOOL_OUTPUT_PLACEHOLDER) + 3) / 4)
	if got, want := EstimateContextTokens(messages).Tokens, uint64(200-100)+placeholder+1; got != want {
		t.Fatalf("after release = %d, want %d", got, want)
	}
	messages = append(messages, AgentMessage{Role: "assistant", Assistant: &anchor})
	if got := EstimateContextTokens(messages).Tokens; got != 200 {
		t.Fatalf("release already priced by anchor: got %d", got)
	}
}

func TestCompactionCutUsesReleasedResultSize(t *testing.T) {
	result := agent.ToolResultMessage{ToolCallID: "a", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText(strings.Repeat("x", 400))}}
	release := agent.ToolResultMessage{ToolCallID: "r", ToolName: types.PythonToolName, Content: []agent.ToolResultContent{agent.ToolResultText("ok")}, Details: map[string]any{"releaseToolOutputs": "last"}}
	rows := []AgentMessage{agent.User(strings.Repeat("u", 80)), {Role: "toolResult", ToolResult: &result}, {Role: "user", User: &agent.UserMessage{Content: "next"}}, {Role: "toolResult", ToolResult: &release}}
	entries := make([]FileEntry, len(rows))
	for i, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		entries[i] = FileEntry{Type: "message", Fields: types.OrderedObject{Values: map[string]json.RawMessage{"message": raw}}}
	}
	if got := FindCutPoint(entries, 0, len(entries), 15).FirstKeptEntryIndex; got != 0 {
		t.Fatalf("cut = %d, want 0", got)
	}
}
