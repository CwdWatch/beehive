package daemon

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

// TurnLoopOptions supplies caller-owned cancellation and goal-boundary state.
type TurnLoopOptions struct {
	Aborted      func() bool
	GoalBoundary func() bool
}

// RunTurnLoop executes a turn with the engine-owned threshold and boundary
// work in Rust turn-loop order. Continuation policy remains with the caller.
func (e *AgentSessionEngine) RunTurnLoop(ctx context.Context, executor TurnExecutor, admission TurnAdmission, request PromptRequest, options TurnLoopOptions, emit func(EngineEvent) bool) TurnResult {
	if e.RunAutoCompaction(ctx /* route */, nil, emit) == AutoCompactionCancelled {
		return TurnResult{Kind: AgentTurnAborted}
	}
	var overflow OverflowRecoveryGuard
	var settled TurnResult
	for {
		result := executor.ExecuteTurn(admission, request, emit)
		if result.Kind == AgentTurnAborted {
			e.DropTurnBoundaryRequests()
			emit(EngineEvent{Type: "done_aborted"})
			return result
		}
		if result.Kind == AgentTurnFailed {
			assistant, ok := result.Assistant.(*agent.AssistantMessage)
			model, modelErr := e.SessionModel()
			if ok && modelErr == nil && core.IsContextOverflowFailure(assistant, model.ContextWindow) {
				switch overflow.Begin(true) {
				case OverflowRetryTurn:
					if !e.runOverflowCompaction(ctx, emit) {
						return TurnResult{Kind: AgentTurnAborted}
					}
					admission = ContinueTurn
					continue
				case OverflowFinished:
					result.Err = OverflowRecoveryFailedMessage
				default:
				}
			}
			done, _ := EngineEventValue("done", map[string]string{"error": result.Err})
			emit(done)
			return result
		}
		settled = result
		e.noteSettledTurnSinceAutoRefineReview()
		break
	}
	boundary := e.RunTurnBoundary(ctx, emit)
	if boundary.Disposition == BoundaryCancelled {
		return TurnResult{Kind: AgentTurnAborted}
	}
	if boundary.Disposition == BoundaryStoppedForCompaction {
		if boundary.Compacted {
			e.RetryOwedAutonomousContinuation(context.Background())
			if e.compactAutoRefinePending() {
				go func() { _, _ = e.consumeCompactAutoRefineRound(context.Background()) }()
			}
			if options.GoalBoundary != nil && (options.Aborted == nil || !options.Aborted()) {
				options.GoalBoundary()
			}
		}
		emit(EngineEvent{Type: "done"})
		return settled
	}
	if e.RunAutoCompaction(ctx /* route */, nil, emit) == AutoCompactionCancelled {
		return TurnResult{Kind: AgentTurnAborted}
	}
	e.RetryOwedAutonomousContinuation(context.Background())
	if e.compactAutoRefinePending() {
		go func() { _, _ = e.consumeCompactAutoRefineRound(context.Background()) }()
	}
	if options.GoalBoundary != nil && (options.Aborted == nil || !options.Aborted()) {
		options.GoalBoundary()
	}
	emit(EngineEvent{Type: "done"})
	return settled
}

func (e *AgentSessionEngine) runOverflowCompaction(ctx context.Context, emit func(EngineEvent) bool) bool {
	start, err := EngineEventValue("compaction_start", CompactionStartEvent("overflow", nil))
	if err != nil || emit != nil && !emit(start) {
		return false
	}
	outcome, err := e.RunCompaction(ctx, CompactionRequest{})
	if err != nil {
		outcome = CompactionOutcome{Kind: "failed", Error: err.Error()}
	}
	if outcome.Kind != "compacted" || outcome.Run == nil {
		kind, message := CompactionFailed, "Overflow compaction failed: "+outcome.Error
		if outcome.Kind == "skipped" {
			kind, message = CompactionSkipped, "Overflow compaction skipped: "+outcome.Message
		}
		if outcome.Kind == "aborted" {
			kind, message = CompactionCancelled, "Overflow compaction cancelled"
		}
		return e.emitUnsuccessfulCompaction(CompactionOverflow, kind, message, nil, emit) && kind != CompactionCancelled
	}
	result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
	if err != nil {
		return false
	}
	var resultValue, entryValue any
	if json.Unmarshal(result, &resultValue) != nil || json.Unmarshal(outcome.Run.Entry, &entryValue) != nil {
		return false
	}
	end, err := EngineEventValue("compaction", map[string]any{"entry": entryValue, "event": CompactionEndSuccess("overflow", resultValue, true, nil)})
	return err == nil && (emit == nil || emit(end))
}

// SessionAgent lazily builds the hosted session and returns its turn agent.
func (e *AgentSessionEngine) SessionAgent(ctx context.Context) (*agent.Agent, error) {
	model, err := e.ResolveModel()
	if err != nil {
		return nil, err
	}
	if err := e.EnsureCoreSessionAsync(ctx, model); err != nil {
		return nil, err
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.TurnAgent == nil {
		return nil, errors.New("session built without a turn agent")
	}
	return handles.TurnAgent, nil
}
