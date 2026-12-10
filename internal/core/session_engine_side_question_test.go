package core

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestProjectLoopHistoryPreservesReleasedToolHistorySemantics(t *testing.T) {
	prior := agent.ToolResultMessage{ToolCallID: "prior", ToolName: "python_repl", Content: []agent.ToolResultContent{agent.ToolResultText("private output")}}
	release := agent.ToolResultMessage{ToolCallID: "release", ToolName: "python_repl", Content: []agent.ToolResultContent{agent.ToolResultText("release result")}, Details: map[string]any{"releaseToolOutputs": "all"}}
	rows := []agent.AgentMessage{{Role: "toolResult", ToolResult: &prior}, {Role: "toolResult", ToolResult: &release}}
	projected := ProjectLoopHistoryToolOutputReleases(rows)
	if rows[0].ToolResult.Content[0].Text.Text != "private output" {
		t.Fatal("projection mutated source history")
	}
	if len(projected) != 2 || projected[0].ToolResult.Content[0].Text.Text != RELEASED_TOOL_OUTPUT_PLACEHOLDER || projected[0].ToolResult.Details != nil || projected[1].ToolResult.Content[0].Text.Text != "release result" {
		t.Fatalf("bad projection: %#v", projected)
	}
}
