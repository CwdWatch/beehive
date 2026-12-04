package daemon

import "context"

// SessionEngine runs worker prompts and optional non-history model turns.
// Implementations must stop emitting after the callback returns false.
type SessionEngine interface {
	RunPrompt(context.Context, PromptRequest, func(EngineEvent) bool) error
	RunCompaction(context.Context, CompactionRequest) (CompactionOutcome, error)
	RunSideQuestion(context.Context, SideQuestionRequest, func(string) bool) (string, error)
	AbortInFlightTurn()
	SetQueueModes(steering, followUp string)
}

// EmitEvents forwards events in order and stops at the first cancellation.
func EmitEvents(events []EngineEvent, emit func(EngineEvent) bool) bool {
	for _, event := range events {
		if !emit(event) {
			return false
		}
	}
	return true
}
