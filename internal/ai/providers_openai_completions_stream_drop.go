package ai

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
