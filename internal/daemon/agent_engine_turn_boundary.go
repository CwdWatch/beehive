package daemon

import "sync"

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
func (e *AgentSessionEngine) clearAutoCompactionAbort(controller *autoCompactionAbortController) {
	e.wiringMu.Lock()
	if e.autoCompactionAbort == controller {
		e.autoCompactionAbort = nil
	}
	e.wiringMu.Unlock()
}
