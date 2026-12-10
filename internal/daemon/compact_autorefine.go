package daemon

import (
	"context"

	"github.com/csmoke66/beehive/internal/core"
)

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
