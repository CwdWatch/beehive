package core

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

// RemoteCompactionInputs provides the live prompt context required by provider-side compaction.
type RemoteCompactionInputs struct {
	SystemPrompt string
	Tools        []types.Tool
}

// RemoteSlice holds a provider compaction payload and any readable summary.
type RemoteSlice struct {
	Remote  types.RemoteCompaction
	Summary *SummarySlice
}

// AttemptRemote asks a supported provider to compact the attempt's message slice.
func AttemptRemote(attempt CompactionAttempt, options CompactOptions, bill *SummaryBill) *RemoteSlice {
	inputs := options.Remote
	if inputs == nil || !ai.SupportsRemoteCompaction(options.Model) {
		return nil
	}
	messages := make([]types.Message, 0, len(attempt.History)+len(attempt.TurnPrefixMessages)+1)
	if previous := attempt.PreviousCompaction; previous != nil {
		text := previous.Summary
		messages = append(messages, types.Message{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: text}}})
	}
	all := append(append([]AgentMessage(nil), attempt.History...), attempt.TurnPrefixMessages...)
	for _, message := range all {
		switch message.RoleName() {
		case "user":
			if message.User == nil {
				continue
			}
			contentJSON, err := json.Marshal(message.User.Content)
			if err != nil {
				continue
			}
			var content types.UserContent
			if json.Unmarshal(contentJSON, &content) != nil {
				continue
			}
			messages = append(messages, types.Message{Role: "user", User: &types.UserMessage{Content: content, Timestamp: uint64(message.User.Timestamp)}})
		case "assistant":
			if message.Assistant == nil {
				continue
			}
			raw, err := json.Marshal(message.Assistant)
			if err != nil {
				continue
			}
			var assistant types.AssistantMessage
			if json.Unmarshal(raw, &assistant) == nil {
				messages = append(messages, types.Message{Role: "assistant", Assistant: &assistant})
			}
		case "toolResult":
			if message.ToolResult == nil {
				continue
			}
			raw, err := json.Marshal(message.ToolResult)
			if err != nil {
				continue
			}
			var result types.ToolResultMessage
			if json.Unmarshal(raw, &result) == nil {
				messages = append(messages, types.Message{Role: "toolResult", ToolResult: &result})
			}
		}
	}
	if len(messages) == 0 {
		return nil
	}
	prompt := BuildSummarizationPrompt(options.CustomInstructions, nil) + "\n\nDo not call tools; respond with the summary text only."
	aiContext := types.Context{SystemPrompt: &inputs.SystemPrompt, Messages: messages, Tools: inputs.Tools}
	maxTokens := HistorySummaryCompletionBudget(options.Settings.ReserveTokens)
	sessionID := attempt.SessionID
	signal := context.Background()
	if options.Abort != nil {
		signal = options.Abort.Context()
	}
	output, err := ai.CompactRemote(options.Model, aiContext, ai.StreamOptions{Signal: signal, MaxTokens: &maxTokens, SessionID: &sessionID, APIKey: options.APIKey}, &prompt)
	if err != nil {
		CompactionTrace("compact.remote_failed", map[string]any{"error": err.Error()})
		return nil
	}
	if bill != nil {
		bill.Add(options.Model, &output.Usage)
	}
	remote := types.RemoteCompaction{Provider: options.Model.Provider, Model: options.Model.ID, Payload: output.Payload}
	result := &RemoteSlice{Remote: remote}
	if output.Summary != nil {
		result.Summary = &SummarySlice{Summary: *output.Summary, Usage: &output.Usage}
	}
	return result
}
