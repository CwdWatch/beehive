package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// ToolDefinitionBridge adapts core tool metadata to the agent loop contract.
type ToolDefinitionBridge struct{ Definition ToolDefinition }

func NewToolDefinitionBridge(definition ToolDefinition) *ToolDefinitionBridge {
	return &ToolDefinitionBridge{Definition: definition}
}
func (b *ToolDefinitionBridge) Name() string        { return b.Definition.Name }
func (b *ToolDefinitionBridge) Description() string { return b.Definition.Description }
func (b *ToolDefinitionBridge) Parameters() any {
	var v any
	_ = json.Unmarshal(b.Definition.Parameters, &v)
	return v
}
func (b *ToolDefinitionBridge) Label() string { return b.Definition.Label }

// PrepareArguments preserves the Rust adapter's optional argument transform contract.
func (b *ToolDefinitionBridge) PrepareArguments(args any) (any, bool) {
	if b.Definition.PrepareArguments == nil {
		return nil, false
	}
	return b.Definition.PrepareArguments(args), true
}
func (b *ToolDefinitionBridge) AcceptsAlias(name string) bool {
	return b.Definition.Name == types.PythonToolName && types.IsPythonToolName(name)
}
func (b *ToolDefinitionBridge) ExecutionMode() (agent.ToolExecutionMode, bool) {
	if b.Definition.ExecutionMode != nil && *b.Definition.ExecutionMode == ExecutionModeSequential {
		return agent.ToolExecutionSequential, true
	}
	return "", false
}
func convertBridgeContent(blocks []ToolContentBlock) []agent.ToolResultContent {
	out := make([]agent.ToolResultContent, 0, len(blocks))
	for _, block := range blocks {
		switch block.Type {
		case "text":
			out = append(out, agent.ToolResultText(block.Text))
		case "image":
			out = append(out, agent.ToolResultContent{Type: "image", Image: &agent.ImageContent{Data: block.Data, MimeType: block.MimeType}})
		case "video":
			out = append(out, agent.ToolResultContent{Type: "video", Video: &agent.VideoContent{Data: block.Data, MimeType: block.MimeType}})
		}
	}
	return out
}
func (b *ToolDefinitionBridge) Execute(ctx context.Context, id string, params any, signal agent.AbortSignal, update agent.AgentToolUpdateCallback) (agent.AgentToolResult, error) {
	abort := NewAbortSignal()
	go func() {
		select {
		case <-signal.Aborted():
			abort.Abort()
		case <-ctx.Done():
			abort.Abort()
		case <-abort.Cancelled():
		}
	}()
	toolUpdate := func(value ToolUpdate) {
		update(agent.AgentToolResult{
			Content: convertBridgeContent(value.Content),
			Details: value.Details,
		})
	}
	result, err := b.Definition.Execute(id, params, abort, toolUpdate)
	if err != nil {
		return agent.AgentToolResult{}, err
	}
	details := any(nil)
	if len(result.Details) != 0 {
		_ = json.Unmarshal(result.Details, &details)
	}
	return agent.AgentToolResult{
		Content:   convertBridgeContent(result.Content),
		Details:   details,
		Terminate: result.Terminate,
	}, nil
}
func BridgeTool(definition ToolDefinition) agent.AgentTool {
	return NewToolDefinitionBridge(definition)
}

var _ = base64.StdEncoding
