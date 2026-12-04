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
	// ToolDefinition's executable prepare callback is supplied by the owning tool factory.
	return args, false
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
	if err := agent.ThrowIfAborted(signal); err != nil {
		return agent.AgentToolResult{}, err
	}
	// Execution is performed by the concrete core tool definition in Rust; Go metadata
	// definitions do not carry an executable callback. Preserve result conversion API here.
	return agent.AgentToolResult{}, context.Canceled
}
func BridgeTool(definition ToolDefinition) agent.AgentTool {
	return NewToolDefinitionBridge(definition)
}

var _ = base64.StdEncoding
