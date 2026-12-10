package daemon

// TurnExecutor owns the attempt-level contract used by the session loop.
type TurnExecutor interface {
	ExecuteTurn(TurnAdmission, PromptRequest, func(EngineEvent) bool) TurnResult
}
