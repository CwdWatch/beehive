package daemon

// TurnExecutor owns the attempt-level contract used by the session loop.
type TurnExecutor interface {
	ExecuteTurn(TurnAdmission, PromptRequest, func(EngineEvent) bool) TurnResult
}

// RunTurn executes an admitted turn through its executor and emits a terminal event.
func RunTurn(executor TurnExecutor, admission TurnAdmission, request PromptRequest, emit func(EngineEvent) bool) TurnResult {
	result := executor.ExecuteTurn(admission, request, emit)
	if result.Kind == AgentTurnAborted {
		emit(EngineEvent{Type: "done_aborted"})
	} else if result.Kind == AgentTurnFailed {
		payload, _ := EngineEventValue("done", map[string]string{"error": result.Err})
		emit(payload)
	} else {
		emit(EngineEvent{Type: "done"})
	}
	return result
}
