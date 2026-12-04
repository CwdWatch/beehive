package core

import (
	"context"
	"sync"
	"time"
)

type CompactAutoRefineSurface uint8

const (
	CompactAutoRefineCheckpoint CompactAutoRefineSurface = iota
	CompactAutoRefineDispose
)

type CompactAutoRefineState struct {
	mu                      sync.Mutex
	Pending                 bool
	LastReviewAt            *uint64
	SettledTurnsSinceReview uint32
	InFlight                bool
	BranchVersion           uint64
	PendingReview           *AutoRefineReview
}
type AutoRefineRoundKind uint8

const (
	AutoRefineRoundDeclined AutoRefineRoundKind = iota
	AutoRefineRoundDeferred
	AutoRefineRoundRan
)

type AutoRefineRound struct {
	Kind   AutoRefineRoundKind
	Review *AutoRefineReview
	Result *RefinementResult
}

func nowMillis() uint64 { return uint64(time.Now().UnixMilli()) }
func (s *AgentSession) compactAutoRefineState() *CompactAutoRefineState {
	return s.CompactAutoRefine.(*CompactAutoRefineState)
}

func (s *AgentSession) MarkCompactAutoRefinePending() {
	if !s.AutoRefineAllowed() {
		return
	}
	state := s.compactAutoRefineState()
	state.mu.Lock()
	state.Pending = true
	state.mu.Unlock()
}
func (s *AgentSession) CompactAutoRefinePending() bool {
	state := s.compactAutoRefineState()
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.Pending || state.PendingReview != nil
}
func (s *AgentSession) CompactAutoRefineBranchVersionUnchanged(captured uint64) bool {
	state := s.compactAutoRefineState()
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.BranchVersion == captured
}
func (s *AgentSession) DiscardCompactAutoRefine() {
	state := s.compactAutoRefineState()
	state.mu.Lock()
	state.Pending = false
	state.PendingReview = nil
	state.BranchVersion++
	state.mu.Unlock()
	s.CancelRefinement()
}
func (s *AgentSession) NoteSettledTurnSinceAutoRefineReview() {
	state := s.compactAutoRefineState()
	state.mu.Lock()
	state.SettledTurnsSinceReview++
	state.mu.Unlock()
}
func (s *AgentSession) ConsumeCompactAutoRefine(ctx context.Context, model *Model, apiKey *string, surface CompactAutoRefineSurface) (*RefinementResult, error) {
	cancel := s.RefinementSignal()
	gates := s.AutoRefineGates()
	state := s.compactAutoRefineState()
	state.mu.Lock()
	if !state.Pending && state.PendingReview == nil {
		state.mu.Unlock()
		return nil, nil
	}
	if !s.AutoRefineAllowed() || !gates.Enabled || !gates.Compact {
		state.Pending = false
		state.PendingReview = nil
		state.mu.Unlock()
		return nil, nil
	}
	if state.LastReviewAt != nil && nowMillis()-*state.LastReviewAt < gates.CooldownMS {
		if surface == CompactAutoRefineDispose {
			state.Pending = false
		}
		state.mu.Unlock()
		return nil, nil
	}
	if state.InFlight {
		state.mu.Unlock()
		return nil, nil
	}
	retained := state.PendingReview
	settled := state.SettledTurnsSinceReview
	version := state.BranchVersion
	state.InFlight = true
	if retained == nil {
		state.Pending = false
	}
	state.mu.Unlock()
	var outcome AutoRefineRound
	var runErr error
	if retained != nil {
		if s.CompactAutoRefineBranchVersionUnchanged(version) {
			result, err := s.RunApprovedRefine(ctx, retained, model, apiKey, cancel)
			runErr = err
			if err == nil {
				outcome = AutoRefineRound{Kind: AutoRefineRoundRan, Result: result}
			}
		} else {
			outcome.Kind = AutoRefineRoundDeclined
		}
	} else {
		review, err := s.ReviewCompactAutoRefine(ctx, model, apiKey, settled, version)
		if err != nil {
			runErr = err
		} else if review == nil {
			outcome.Kind = AutoRefineRoundDeclined
		} else if s.AgentState().IsStreaming {
			outcome = AutoRefineRound{Kind: AutoRefineRoundDeferred, Review: review}
		} else if !s.CompactAutoRefineBranchVersionUnchanged(version) {
			outcome.Kind = AutoRefineRoundDeclined
		} else {
			result, err := s.RunApprovedRefine(ctx, review, model, apiKey, cancel)
			runErr = err
			if err == nil {
				outcome = AutoRefineRound{Kind: AutoRefineRoundRan, Result: result}
			}
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.InFlight = false
	if state.BranchVersion != version {
		return nil, nil
	}
	if runErr == nil && outcome.Kind == AutoRefineRoundDeferred {
		state.PendingReview = outcome.Review
		return nil, nil
	}
	state.LastReviewAt = uint64Pointer(nowMillis())
	state.SettledTurnsSinceReview = 0
	if retained != nil && runErr == nil && outcome.Kind == AutoRefineRoundRan {
		state.PendingReview = nil
	}
	if runErr != nil {
		return nil, runErr
	}
	if outcome.Kind == AutoRefineRoundRan {
		return outcome.Result, nil
	}
	return nil, nil
}
func uint64Pointer(value uint64) *uint64 { return &value }
