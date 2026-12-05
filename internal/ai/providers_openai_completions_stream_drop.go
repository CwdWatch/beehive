package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

// OpenAICompletionStreamDropError classifies EOF without either terminal
// signal as a retryable provider stream failure. The block identifies where
// the response ended, matching the diagnostics used by other providers.
func OpenAICompletionStreamDropError(state *OpenAICompletionStreamState) *StreamFailureError {
	if !state.Dropped() {
		return nil
	}
	block := OpenStreamBlockNone
	if len(state.ContentOrder) > 0 {
		switch state.ContentOrder[len(state.ContentOrder)-1] {
		case "thinking":
			block = OpenStreamBlockThinking
		case "text":
			block = OpenStreamBlockText
		case "tool_call":
			block = OpenStreamBlockToolCall
		}
	}
	return StreamDropFailure(block)
}

type openAICompletionDropDetails struct {
	Kind string `json:"kind"`
}

// RecordOpenAICompletionStreamDrop adds the provider failure diagnostic to
// the partial assistant response; callers can retain the partial content for
// retries while exposing the failure after retry exhaustion.
func RecordOpenAICompletionStreamDrop(message *types.AssistantMessage, state *OpenAICompletionStreamState) *StreamFailureError {
	err := OpenAICompletionStreamDropError(state)
	if err == nil {
		return nil
	}
	message.StopReason = types.StopReasonError
	message.ErrorMessage = &err.Message
	details, _ := json.Marshal(openAICompletionDropDetails{Kind: string(err.Info.Kind)})
	diagnostic := CreateAssistantMessageDiagnostic("provider_stream_failure", &types.DiagnosticErrorInfo{Message: err.Message}, details)
	AppendAssistantMessageDiagnostic(message, diagnostic)
	return err
}
