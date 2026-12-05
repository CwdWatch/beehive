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
	if inputs == nil || !ai.SupportsRemoteCompaction(&options.Model) {
		return nil
	}
	all := append([]AgentMessage(nil), attempt.History...)
	if previous := attempt.PreviousCompaction; previous != nil {
		prior := types.CompactionSummaryMessage{Summary: previous.Summary, TokensBefore: previous.TokensBefore, CustomInstructions: previous.CustomInstructions, HarnessDigest: previous.HarnessDigest, HarnessStateFingerprint: previous.HarnessStateFingerprint, Remote: previous.Remote}
		raw, _ := json.Marshal(prior)
		all = append([]AgentMessage{{Role: "compactionSummary", Content: raw}}, all...)
	}
	all = append(all, attempt.TurnPrefixMessages...)
	messages := make([]types.Message, 0, len(all))
	for _, message := range LoopConvertToLLM(all).Messages {
		switch message.RoleName() {
		case "user":
			if message.User == nil {
				continue
			}
			raw, err := json.Marshal(message.User)
			if err != nil {
				continue
			}
			var user types.UserMessage
			if json.Unmarshal(raw, &user) == nil {
				messages = append(messages, types.Message{Role: "user", User: &user})
			}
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
	signal, cancel := context.WithCancel(signal)
	defer cancel()
	streamOptions := ai.StreamOptions{Signal: signal, MaxTokens: &maxTokens, SessionID: &sessionID, APIKey: options.APIKey}
	CompactionTrace("compact.remote_request", map[string]any{"provider": options.Model.Provider, "model": options.Model.ID})
	output, err := ai.CompactRemote(&options.Model, &aiContext, &streamOptions, &prompt)
	if err != nil {
		CompactionTrace("compact.remote_failed", map[string]any{"error": err.Error()})
		return nil
	}
	if bill != nil {
		bill.Add(options.Model, &output.Usage)
	}
	CompactionTrace("compact.remote_resolved", map[string]any{"requestId": output.RequestID, "readableSummary": output.Summary != nil})
	remote := types.RemoteCompaction{Provider: options.Model.Provider, Model: options.Model.ID, Payload: output.Payload}
	result := &RemoteSlice{Remote: remote}
	if output.Summary != nil {
		result.Summary = &SummarySlice{Summary: *output.Summary, Usage: &output.Usage}
	}
	return result
}
