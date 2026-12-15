package core

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
)

// ContextTokens reports the same context estimate to request plugins as to compaction.
func ContextTokens(messages []agent.AgentMessage) uint64 {
	return EstimateContextTokens(messages).Tokens
}

// PluginNotesOnRequest asks model_request handlers for notes before forwarding each request.
func PluginNotesOnRequest(stream agent.StreamFn, plugins *SessionPlugins, toolOutput func() ToolOutputStats) agent.StreamFn {
	return func(ctx context.Context, model agent.Model, request agent.LlmContext, options agent.StreamRequestOptions) (agent.ModelStream, error) {
		stats := ToolOutputStats{}
		if toolOutput != nil {
			stats = toolOutput()
		}
		facts := map[string]any{"context_tokens": ContextTokens(request.Messages), "tool_output_tokens": stats.Tokens}
		modelFacts := ModelFacts{Provider: model.Provider, ID: model.ID, ContextWindow: model.ContextWindow, MaxTokens: model.MaxTokens}
		var notes []string
		if plugins != nil {
			for _, raw := range plugins.Run("model_request", modelFacts, facts) {
				var note string
				if json.Unmarshal(raw, &note) == nil && note != "" {
					notes = append(notes, note)
				}
			}
		}
		if len(notes) > 0 {
			joined := strings.Join(notes, "\n\n")
			if request.TailContext != nil {
				tailContext := *request.TailContext + "\n\n" + joined
				request.TailContext = &tailContext
			} else {
				request.TailContext = &joined
			}
		}
		return stream(ctx, model, request, options)
	}
}
