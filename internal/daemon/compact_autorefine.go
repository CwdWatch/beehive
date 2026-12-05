package daemon

import (
	"context"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
)

// CompactAutoRefine tracks the delayed review armed by a successful compaction.
type CompactAutoRefine struct {
	mu            sync.Mutex
	pending       bool
	settledTurns  uint64
	cooldownUntil time.Time
}

// Arm marks a review for consumption after the turn has settled.
func (r *CompactAutoRefine) Arm() { r.mu.Lock(); r.pending = true; r.mu.Unlock() }

// NoteSettledTurn records progress since the last review.
func (r *CompactAutoRefine) NoteSettledTurn() { r.mu.Lock(); r.settledTurns++; r.mu.Unlock() }

// Pending reports whether a successful compaction armed a review.
func (r *CompactAutoRefine) Pending() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.pending }

// Consume claims a pending review only after a later turn and outside cooldown.
func (r *CompactAutoRefine) Consume(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.pending || r.settledTurns == 0 || now.Before(r.cooldownUntil) {
		return false
	}
	r.pending = false
	r.settledTurns = 0
	return true
}

// Decline suppresses another review until cooldown expires.
func (r *CompactAutoRefine) Decline(now time.Time, cooldown time.Duration) {
	r.mu.Lock()
	r.pending = false
	r.settledTurns = 0
	r.cooldownUntil = now.Add(cooldown)
	r.mu.Unlock()
}

// compactAutoRefinePending reports whether the built session has a review armed.
func (e *AgentSessionEngine) compactAutoRefinePending() bool {
	handles := e.BuiltHandles()
	return handles != nil && handles.Session != nil && handles.Session.Session != nil && handles.Session.Session.CompactAutoRefinePending()
}

// noteSettledTurnSinceAutoRefineReview counts a successfully settled assistant turn.
func (e *AgentSessionEngine) noteSettledTurnSinceAutoRefineReview() {
	handles := e.BuiltHandles()
	if handles != nil && handles.Session != nil && handles.Session.Session != nil {
		handles.Session.Session.NoteSettledTurnSinceAutoRefineReview()
	}
}

// consumeCompactAutoRefineRound services a pending review at a settled checkpoint.
// It leaves the trigger armed when work is queued or no session model is available.
func (e *AgentSessionEngine) consumeCompactAutoRefineRound(ctx context.Context) (*core.RefinementResult, error) {
	if !e.compactAutoRefinePending() {
		return nil, nil
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil {
		return nil, nil
	}
	if handles.TurnAgent != nil && handles.TurnAgent.HasQueuedMessages() {
		return nil, nil
	}
	model, err := e.SessionModel()
	if err != nil {
		return nil, nil
	}
	model, apiKey := e.ResolveRequestTarget(model)
	return handles.Session.Session.ConsumeCompactAutoRefine(ctx, &model, apiKey, core.CompactAutoRefineCheckpoint)
}
