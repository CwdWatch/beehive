package core

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// ContextTokens estimates request context size from the newest measured assistant usage
// and serialized messages after it.
func ContextTokens(messages []agent.AgentMessage) uint64 {
	anchor := -1
	for i, message := range messages {
		if message.Assistant != nil && message.Assistant.Usage.TotalTokens > 0 {
			anchor = i
		}
	}
	var total uint64
	start := 0
	if anchor >= 0 {
		total = messages[anchor].Assistant.Usage.TotalTokens
		start = anchor + 1
	}
	for _, message := range messages[start:] {
		encoded, err := json.Marshal(message)
		if err == nil {
			total += uint64((len(encoded) + 3) / 4)
		}
	}
	return total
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
				request.TailContext = ptrString(*request.TailContext + "\n\n" + joined)
			} else {
				request.TailContext = ptrString(joined)
			}
		}
		return stream(ctx, model, request, options)
	}
}
func ptrString(value string) *string { return &value }
