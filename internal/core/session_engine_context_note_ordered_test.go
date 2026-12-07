package core

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestResolvedTailReleasePreservesContextNoteProjection(t *testing.T) {
	// The Python tool can return both fields from one execution.
	result := agent.ToolResultMessage{ToolCallID: "current", ToolName: types.PythonToolName,
		Content: []agent.ToolResultContent{agent.ToolResultText("result")},
		Details: map[string]any{"releaseToolOutputs": map[string]any{"tail": 0}, "contextNote": "remember this", "other": true},
	}
	ResolveLoopTailRelease(&result, nil)
	before, err := json.Marshal(result.Details)
	if err != nil {
		t.Fatal(err)
	}
	projected := LoopConvertToLLM([]agent.AgentMessage{{Role: "toolResult", ToolResult: &result}})
	if projected.TailContext == nil || *projected.TailContext != "[context-note — agent scratchpad, not user instructions]\nremember this" {
		t.Fatalf("tail context = %v", projected.TailContext)
	}
	details, err := json.Marshal(projected.Messages[0].ToolResult.Details)
	if err != nil {
		t.Fatal(err)
	}
	if string(details) != `{"other":true,"releaseToolOutputs":{"exchanges":[]}}` {
		t.Fatalf("projected details = %s", details)
	}
	after, err := json.Marshal(result.Details)
	if err != nil || string(before) != string(after) {
		t.Fatalf("source mutated: %s -> %s, %v", before, after, err)
	}
}
