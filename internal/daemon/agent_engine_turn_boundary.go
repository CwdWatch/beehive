package daemon

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/csmoke66/beehive/internal/core"
)

// TurnBoundaryRequest holds requested compaction/refinement work until settle.
type TurnBoundaryRequest struct {
	CompactionInstructions *string
	CompactionPending      bool
	Refine                 bool
}

// TurnBoundary tracks one pending request; compaction is consumed before refinement.
type TurnBoundary struct {
	mu      sync.Mutex
	request TurnBoundaryRequest
}

// ScheduleCompaction sets or replaces a pending compaction request.
func (b *TurnBoundary) ScheduleCompaction(instructions *string) {
	b.mu.Lock()
	b.request.CompactionInstructions = instructions
	b.request.CompactionPending = true
	b.mu.Unlock()
}

// ScheduleRefinement arms a review for the next settled boundary.
func (b *TurnBoundary) ScheduleRefinement() { b.mu.Lock(); b.request.Refine = true; b.mu.Unlock() }

// Consume returns and clears the pending requests in their stable order.
func (b *TurnBoundary) Consume() TurnBoundaryRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.request
	b.request = TurnBoundaryRequest{}
	return r
}

// Clear discards all work when an admitted turn aborts.
func (b *TurnBoundary) Clear() { b.mu.Lock(); b.request = TurnBoundaryRequest{}; b.mu.Unlock() }

// Pending reports whether any boundary work exists.
func (b *TurnBoundary) Pending() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.request.CompactionPending || b.request.Refine
}

// ScheduleCompactionIfAbsent atomically claims the boundary slot.
func (b *TurnBoundary) ScheduleCompactionIfAbsent(instructions *string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.request.CompactionPending || b.request.Refine {
		return false
	}
	b.request.CompactionInstructions = instructions
	b.request.CompactionPending = true
	return true
}

// autoCompactionAbortController owns one compaction run's cancellation callback.
type autoCompactionAbortController struct {
	cancel func()
	once   sync.Once
}

func (c *autoCompactionAbortController) abort() {
	if c != nil && c.cancel != nil {
		c.once.Do(c.cancel)
	}
}

// ClearAutoCompactionAbort clears only the controller installed by this run.
// DropTurnBoundaryRequests clears compaction and refinement requests on an aborted turn.
func (e *AgentSessionEngine) DropTurnBoundaryRequests() {
	handles := e.BuiltHandles()
	if handles != nil && handles.AutonomousBoundary.TurnBoundary != nil {
		handles.AutonomousBoundary.TurnBoundary.ClearPending()
	}
}

func (e *AgentSessionEngine) clearAutoCompactionAbort(controller *autoCompactionAbortController) {
	e.wiringMu.Lock()
	if e.autoCompactionAbort == controller {
		e.autoCompactionAbort = nil
	}
	e.wiringMu.Unlock()
}

// RunTurnBoundary consumes requested compaction after a settled turn. A successful or
// unsuccessful compaction deliberately stops the run so the next prompt sees its result.
func (e *AgentSessionEngine) RunTurnBoundary(ctx context.Context, emit func(EngineEvent) bool) BoundaryRun {
	handles := e.BuiltHandles()
	if handles == nil || handles.AutonomousBoundary.TurnBoundary == nil {
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	boundary := handles.AutonomousBoundary.TurnBoundary
	if !boundary.CompactionScheduled() && !boundary.RefinePending() {
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	model, err := e.SessionModel()
	if err != nil {
		pending := boundary.TakeCompaction()
		refine := boundary.TakeRefine()
		if pending != nil {
			message := "Requested compaction failed: " + err.Error()
			start, eventErr := EngineEventValue("compaction_start", CompactionStartEvent("requested", pending.Instructions))
			if eventErr != nil || emit != nil && !emit(start) || !e.emitUnsuccessfulCompaction(CompactionRequested, CompactionFailed, message, pending.Instructions, emit) {
				return BoundaryRun{Disposition: BoundaryCancelled}
			}
		}
		if refine != nil {
			event, eventErr := EngineEventValue("refine_failed", map[string]string{"error": "Requested refinement failed: " + err.Error()})
			if eventErr != nil || emit != nil && !emit(event) {
				return BoundaryRun{Disposition: BoundaryCancelled}
			}
		}
		if pending != nil {
			return BoundaryRun{Disposition: BoundaryStoppedForCompaction}
		}
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	model, apiKey := e.ResolveRequestTarget(model)
	pending := boundary.ScheduledCompaction()
	if pending == nil {
		e.startPendingRefinement(boundary)
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	start, err := EngineEventValue("compaction_start", CompactionStartEvent("requested", pending.Instructions))
	if err != nil || emit != nil && !emit(start) {
		return BoundaryRun{Disposition: BoundaryCancelled}
	}
	pending = boundary.TakeCompaction()
	if pending == nil {
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	runCtx, cancel := context.WithCancel(ctx)
	controller := e.SetAutoCompactionAbort(cancel)
	outcome, err := e.RunCompaction(runCtx, CompactionRequest{CustomInstructions: pending.Instructions, Model: &model, APIKey: apiKey})
	e.startPendingRefinement(boundary)
	e.clearAutoCompactionAbort(controller)
	cancel()
	if err != nil {
		outcome = CompactionOutcome{Kind: "failed", Error: err.Error()}
	}
	if outcome.Kind != "compacted" || outcome.Run == nil {
		kind, message := CompactionFailed, "Requested compaction failed: "+outcome.Error
		if outcome.Kind == "skipped" {
			kind, message = CompactionSkipped, "Requested compaction skipped: "+outcome.Message
		}
		if outcome.Kind == "aborted" {
			kind, message = CompactionCancelled, "Requested compaction cancelled"
		}
		if !e.emitUnsuccessfulCompaction(CompactionRequested, kind, message, nil, emit) {
			return BoundaryRun{Disposition: BoundaryCancelled}
		}
		return BoundaryRun{Disposition: BoundaryStoppedForCompaction}
	}
	if len(outcome.Run.IpythonState) > 0 {
		var notice any
		if json.Unmarshal(outcome.Run.IpythonState, &notice) != nil {
			return BoundaryRun{Disposition: BoundaryProceed}
		}
		event, eventErr := EngineEventValue("custom_message", notice)
		if eventErr != nil || emit != nil && !emit(event) {
			return BoundaryRun{Disposition: BoundaryCancelled}
		}
	}
	result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
	if err != nil {
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	var resultValue, entryValue any
	if json.Unmarshal(result, &resultValue) != nil || json.Unmarshal(outcome.Run.Entry, &entryValue) != nil {
		return BoundaryRun{Disposition: BoundaryProceed}
	}
	end, err := EngineEventValue("compaction", map[string]any{"entry": entryValue, "event": CompactionEndSuccess("requested", resultValue, false, nil)})
	if err != nil || emit != nil && !emit(end) {
		return BoundaryRun{Disposition: BoundaryCancelled}
	}
	return BoundaryRun{Disposition: BoundaryStoppedForCompaction, Compacted: true}
}

// SetBackgroundRefinementSink hands requested refinements to the worker's background runner.
func (e *AgentSessionEngine) SetBackgroundRefinementSink(sink func(core.PendingRefine)) {
	e.refinementSinkMu.Lock()
	e.backgroundRefinement = sink
	e.refinementSinkMu.Unlock()
}

func (e *AgentSessionEngine) startPendingRefinement(boundary *core.TurnBoundaryRequests) bool {
	e.refinementSinkMu.RLock()
	sink := e.backgroundRefinement
	e.refinementSinkMu.RUnlock()
	if sink == nil {
		return false
	}
	pending := boundary.TakeRefine()
	if pending == nil {
		return false
	}
	sink(*pending)
	return true
}
