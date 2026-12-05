package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/types"
)

// ExportTools returns the live agent registry in the session export wire shape.
// A nil result means the session has not been built; an empty slice means it has no tools.
func (s *AgentSession) ExportTools() []json.RawMessage {
	if s == nil || s.Agent == nil {
		return nil
	}
	state := s.Agent.State()
	tools := make([]ExportToolInfo, len(state.Tools))
	for i, tool := range state.Tools {
		tools[i] = ExportToolInfo{Name: tool.Name(), Description: tool.Description(), Parameters: tool.Parameters()}
	}
	return ToolsSection(tools)
}

// ExportRenderedTools applies the export renderer to persisted session entries.
// The caller supplies a renderer built from this session's live tool registry.
func (s *AgentSession) ExportRenderedTools(entries []json.RawMessage, renderer ToolHtmlRenderer) *types.OrderedObject {
	if s == nil || s.Agent == nil || renderer == nil {
		return nil
	}
	return PreRenderCustomTools(entries, renderer)
}
