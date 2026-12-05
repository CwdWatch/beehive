package daemon

import (
	"context"
	"strings"
)

// QueueMode is the delivery policy for steering or follow-up input.
type QueueMode string

// queueMode maps the wire/settings spelling accepted by the Rust turn loop.
// Unknown values leave the agent default unchanged.
func queueMode(value string) (QueueMode, bool) {
	switch value {
	case "all":
		return QueueAll, true
	case "one-at-a-time":
		return QueueOneAtATime, true
	default:
		return "", false
	}
}

const (
	QueueOneAtATime QueueMode = "one-at-a-time"
	QueueAll        QueueMode = "all"
	QueueLatest     QueueMode = "latest"
)

// ParseQueueMode returns a supported queue policy, rejecting unknown values.
func ParseQueueMode(value string) (QueueMode, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "one-at-a-time", "":
		return QueueOneAtATime, true
	case "all":
		return QueueAll, true
	case "latest":
		return QueueLatest, true
	default:
		return "", false
	}
}

// TurnLoop tracks the first-run distinction in a multi-turn agent session.
type TurnLoop struct {
	started bool
	turns   uint64
}

// Start returns whether the caller should emit a turn-start event for this iteration.
func (l *TurnLoop) Start() bool { emit := l.started; l.started = true; l.turns++; return emit }

// Turns returns the number of iterations started.
func (l *TurnLoop) Turns() uint64 { return l.turns }

// TurnLoopOptions supplies caller-owned cancellation and goal-boundary state.
type TurnLoopOptions struct {
	Aborted      func() bool
	GoalBoundary func() bool
}

// RunTurnLoop executes a turn with the engine-owned threshold and boundary
// work in Rust turn-loop order. Continuation policy remains with the caller.
func (e *AgentSessionEngine) RunTurnLoop(ctx context.Context, executor TurnExecutor, admission TurnAdmission, request PromptRequest, options TurnLoopOptions, emit func(EngineEvent) bool) TurnResult {
	if e.RunAutoCompaction(ctx, emit) == AutoCompactionCancelled {
		return TurnResult{Kind: AgentTurnAborted}
	}
	result := executor.ExecuteTurn(admission, request, emit)
	if result.Kind == AgentTurnAborted {
		e.DropTurnBoundaryRequests()
		emit(EngineEvent{Type: "done_aborted"})
		return result
	}
	if result.Kind == AgentTurnFailed {
		done, _ := EngineEventValue("done", map[string]string{"error": result.Err})
		emit(done)
		return result
	}
	boundary := e.RunTurnBoundary(ctx, emit)
	if boundary.Disposition == BoundaryCancelled {
		return result
	}
	if boundary.Disposition == BoundaryStoppedForCompaction {
		if boundary.Compacted && options.GoalBoundary != nil && (options.Aborted == nil || !options.Aborted()) && options.GoalBoundary() {
			emit(EngineEvent{Type: "done"})
			return result
		}
		emit(EngineEvent{Type: "done"})
		return result
	}
	if e.RunAutoCompaction(ctx, emit) == AutoCompactionCancelled {
		return result
	}
	if options.GoalBoundary != nil && (options.Aborted == nil || !options.Aborted()) && options.GoalBoundary() {
		emit(EngineEvent{Type: "done"})
		return result
	}
	emit(EngineEvent{Type: "done"})
	return result
}
