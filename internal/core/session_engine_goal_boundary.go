package core

import (
	"errors"
	"fmt"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// CustomMessageToLoopRow converts one custom session row through the shared wire shape.
func CustomMessageToLoopRow(message types.CustomMessage) (agent.AgentMessage, bool) {
	return SessionMessageToLoop(SessionAgentMessage{Custom: message})
}

// SeedInitialGoal seeds a goal only on a branch with no non-bootstrap entries.
func (s *SessionEngine) SeedInitialGoal(objective string, tokenBudget *uint64) (bool, error) {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.Session == nil || s.Session.Session == nil || s.GoalDriver == nil {
		return false, errors.New("session is unavailable")
	}
	persistence := s.Session.Session
	if !IsBranchSeedable(persistence) {
		return false, nil
	}
	state, err := s.GoalDriver.Start(persistence, objective, tokenBudget)
	if err != nil {
		return false, err
	}
	s.Session.QueueNextTurnRow(GoalContextMessage(state, GoalContextContinuation))
	return true, nil
}

// ControlGoal applies another agent's pause, resume, update, or stop to the goal. A pause or stop
// withdraws queued goal contexts; a resume or an edit of an active goal returns the one message the
// session must see next.
func (s *SessionEngine) ControlGoal(operation string, objective *string, tokenBudget *uint64) (types.GoalState, *types.CustomMessage, error) {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.Session == nil || s.Session.Session == nil || s.GoalDriver == nil {
		return types.GoalState{}, nil, errors.New("this session is not running")
	}
	persistence := s.Session.Session
	var next *types.CustomMessage
	switch operation {
	case "get":
	case "pause":
		if s.GoalDriver.State().Status != types.GoalStatusActive {
			return types.GoalState{}, nil, errors.New("only an active goal can be paused")
		}
		if err := s.PurgeQueuedGoalContexts(); err != nil {
			return types.GoalState{}, nil, err
		}
		if err := s.GoalDriver.Pause(persistence, "Paused by another agent"); err != nil {
			return types.GoalState{}, nil, err
		}
	case "resume":
		switch s.GoalDriver.State().Status {
		case types.GoalStatusPaused, types.GoalStatusBudgetLimited, types.GoalStatusError:
		case types.GoalStatusActive, types.GoalStatusIdle, types.GoalStatusComplete:
			return types.GoalState{}, nil, errors.New("this thread has no paused goal to resume")
		}
		message, err := s.GoalDriver.Resume(persistence)
		if err != nil {
			return types.GoalState{}, nil, err
		}
		next = message
	case "update":
		if _, _, err := s.GoalDriver.validateUpdate(objective, tokenBudget); err != nil {
			return types.GoalState{}, nil, err
		}
		if err := s.PurgeQueuedGoalContexts(); err != nil {
			return types.GoalState{}, nil, err
		}
		message, err := s.GoalDriver.Update(persistence, objective, tokenBudget)
		if err != nil {
			return types.GoalState{}, nil, err
		}
		s.GoalDriver.ContinuationConsumed()
		if s.GoalDriver.State().Status == types.GoalStatusActive {
			next = message
		}
	case "stop":
		if err := s.PurgeQueuedGoalContexts(); err != nil {
			return types.GoalState{}, nil, err
		}
		if err := s.GoalDriver.Clear(persistence); err != nil {
			return types.GoalState{}, nil, err
		}
	default:
		return types.GoalState{}, nil, fmt.Errorf("unknown goal control operation %q", operation)
	}
	return s.GoalDriver.StateWithCreationElapsed(), next, nil
}

// RecordGoalUsage accounts one settled assistant turn against the active goal.
func (s *SessionEngine) RecordGoalUsage(messageID string, usage types.Usage) (UsageOutcome, error) {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.Session == nil || s.Session.Session == nil || s.GoalDriver == nil {
		return UsageOutcomeIgnored, errors.New("session is unavailable")
	}
	return s.GoalDriver.RecordAssistantUsage(s.Session.Session, messageID, usage)
}

// GoalBudgetLimitSteer builds the next-turn context for a budget-limited goal.
func (s *SessionEngine) GoalBudgetLimitSteer() *types.CustomMessage {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver == nil {
		return nil
	}
	state := s.GoalDriver.StateWithCreationElapsed()
	if state.Status != types.GoalStatusBudgetLimited {
		return nil
	}
	message := GoalContextMessage(state, GoalContextBudgetLimit)
	return &message
}

// LatestSettledAssistant returns the most recent assistant turn from the live loop.
func (s *SessionEngine) LatestSettledAssistant() *agent.AssistantMessage {
	if s.Session == nil {
		return nil
	}
	wire := s.Session.LastAssistantMessage()
	if wire == nil || wire.Standard == nil || wire.Standard.Assistant == nil {
		return nil
	}
	assistant, ok := JSONRoundTrip[agent.AssistantMessage, agent.AssistantMessage](*wire.Standard.Assistant)
	if !ok {
		return nil
	}
	return &assistant
}

// ConsultGoalContinuation applies the settled-turn continuation state machine.
func (s *SessionEngine) ConsultGoalContinuation(trigger ContinuationTrigger, blockers GoalContinuationBlockers) GoalContinuationDecision {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.Session == nil || s.Session.Session == nil || s.GoalDriver == nil {
		return GoalNotOwned()
	}
	lastTurn := s.LatestSettledAssistant()
	runtime := &SessionRuntime{goalDriver: s.GoalDriver}
	decision := ConsultGoalContinuation(runtime, s.Session.Session, lastTurn, s.Session.LastTurnActivity(), trigger, blockers)
	if decision.DropFailedPair {
		s.Session.DropFailedGoalContinuation()
	}
	return decision
}

// RollbackGoalContinuation returns a slot withdrawn before admission and restores any prior deferral.
func (s *SessionEngine) RollbackGoalContinuation(decision GoalContinuationDecision) error {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	mint := decision.mint
	driver := s.GoalDriver
	if mint == nil || driver == nil || mint.driver != driver || !driver.PendingContinuation() || s.Session == nil || s.Session.Session == nil {
		return nil
	}
	if current := driver.state.GoalID; current == nil || mint.goalID == nil || *current != *mint.goalID || driver.state.ContinuationsUsed != mint.used {
		return nil
	}
	if err := driver.RollbackContinuationMint(s.Session.Session); err != nil {
		return err
	}
	if mint.owed {
		driver.MarkContinuationOwed()
	}
	return nil
}

// DeferGoalContinuationRollback records a rejected mint without waiting for storage.
func (s *SessionEngine) DeferGoalContinuationRollback(decision GoalContinuationDecision) {
	s.deferredGoalMu.Lock()
	s.deferredGoalRollbacks = append(s.deferredGoalRollbacks, decision)
	s.deferredGoalMu.Unlock()
}

// FlushDeferredGoalRollbacks persists rejected mints at turn settlement or runtime retirement.
func (s *SessionEngine) FlushDeferredGoalRollbacks() error {
	s.deferredGoalMu.Lock()
	pending := s.deferredGoalRollbacks
	s.deferredGoalRollbacks = nil
	s.deferredGoalMu.Unlock()
	var result error
	for _, decision := range pending {
		result = errors.Join(result, s.RollbackGoalContinuation(decision))
	}
	return result
}

// FailGoalForTerminalError records an error stop without ending the goal.
func (s *SessionEngine) FailGoalForTerminalError(errorMessage, providerFailureKind *string) error {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.Session == nil || s.Session.Session == nil || s.GoalDriver == nil {
		return errors.New("session is unavailable")
	}
	return s.GoalDriver.FinishForTerminalMessage(s.Session.Session, agent.StopReasonError, errorMessage, providerFailureKind)
}

// GoalBackoffWakeAt returns the active goal's pending no-progress deadline.
func (s *SessionEngine) GoalBackoffWakeAt() *uint64 {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver == nil {
		return nil
	}
	return s.GoalDriver.BackoffWakeAt()
}

// GoalState returns the current goal state with its live creation-based age.
func (s *SessionEngine) GoalState() types.GoalState {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver == nil {
		return types.EmptyGoalState()
	}
	return s.GoalDriver.StateWithCreationElapsed()
}

// RebuildBranchContext adopts a persisted branch in the live model context and goal driver.
func (s *SessionEngine) RebuildBranchContext(entries []types.FileEntry, reload GoalBranchReload, publishGoal func(types.GoalState)) error {
	s.Session.DiscardCompactAutoRefine()
	if err := s.Session.RebuildBranchContext(entries); err != nil {
		return err
	}
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver != nil {
		s.Session.sessionMu.Lock()
		s.GoalDriver.ReloadFromBranch(s.Session.Session, reload)
		s.Session.sessionMu.Unlock()
		if publishGoal != nil {
			publishGoal(s.GoalDriver.StateWithCreationElapsed())
		}
	}
	return nil
}

// TryGoalState returns a consistent goal snapshot without waiting for a mutation.
func (s *SessionEngine) TryGoalState() (types.GoalState, bool) {
	if !s.goalMu.TryLock() {
		return types.GoalState{}, false
	}
	defer s.goalMu.Unlock()
	if s.GoalDriver == nil {
		return types.EmptyGoalState(), true
	}
	return s.GoalDriver.StateWithCreationElapsed(), true
}

// TakeGoalBackoffWakeAt consumes the pending no-progress deadline.
func (s *SessionEngine) TakeGoalBackoffWakeAt() *uint64 {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver == nil {
		return nil
	}
	return s.GoalDriver.TakeBackoffWakeAt()
}

// ClearPendingGoalContinuation releases the one-shot continuation guard.
func (s *SessionEngine) ClearPendingGoalContinuation() {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	if s.GoalDriver != nil {
		s.GoalDriver.ContinuationConsumed()
	}
}

// GoalOwnsContinuationWakeup reports whether an active goal controls wake timing.
func (s *SessionEngine) GoalOwnsContinuationWakeup() bool {
	s.goalMu.Lock()
	defer s.goalMu.Unlock()
	return s.GoalDriver != nil && s.GoalDriver.OwnsContinuationWakeup()
}
