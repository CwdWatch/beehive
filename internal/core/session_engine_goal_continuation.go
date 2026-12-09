package core

import (
	"fmt"
	"log"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

// ContinuationTrigger distinguishes a natural turn-end consult from a retry of owed work.
type ContinuationTrigger uint8

const (
	ContinuationTriggerTurnEnd ContinuationTrigger = iota
	ContinuationTriggerOwedRetry
)

// GoalContinuationDecision is the result of consulting an active goal at a turn boundary.
type GoalContinuationDecision struct {
	Kind           string
	Message        *types.CustomMessage
	DropFailedPair bool
	BackoffWakeAt  *uint64
	Err            error
	mint           *goalContinuationMint
}

// A pending continuation can be rolled back only on the driver and goal that minted it.
type goalContinuationMint struct {
	driver *GoalDriver
	goalID *string
	used   uint64
	owed   bool
}

func GoalNotOwned() GoalContinuationDecision { return GoalContinuationDecision{Kind: "not_owned"} }
func GoalNothingOwed() GoalContinuationDecision {
	return GoalContinuationDecision{Kind: "nothing_owed"}
}
func GoalOwed() GoalContinuationDecision { return GoalContinuationDecision{Kind: "owed"} }
func GoalNotMinted(drop bool) GoalContinuationDecision {
	return GoalContinuationDecision{Kind: "not_minted", DropFailedPair: drop}
}

// GoalContinuationBlockers distinguishes input that owns the next boundary from work that requires a retry.
type GoalContinuationBlockers struct {
	InputQueued   bool
	WorkUnsettled bool
}

// ConsultGoalContinuation applies goal ownership, queued-input, unsettled-work, and mint gates in order.
func ConsultGoalContinuation(runtime *SessionRuntime, session *SessionManager, lastTurn *agent.AssistantMessage, activity TurnActivity, trigger ContinuationTrigger, blockers GoalContinuationBlockers) GoalContinuationDecision {
	runtime.mu.Lock()
	defer runtime.mu.Unlock()
	driver := runtime.GoalDriver()
	if !driver.OwnsContinuationWakeup() {
		if driver.OwesContinuation() {
			_, _ = driver.TakeOwedContinuation(session, nil, activity)
		}
		return GoalNotOwned()
	}
	if trigger == ContinuationTriggerOwedRetry && !driver.OwesContinuation() {
		return GoalNothingOwed()
	}
	if blockers.InputQueued {
		return GoalNotMinted(false)
	}
	if blockers.WorkUnsettled {
		driver.MarkContinuationOwed()
		return GoalOwed()
	}
	dropFailedPair := lastTurn != nil && (lastTurn.StopReason == agent.StopReasonError || TurnProducedNoOutput(lastTurn))
	var message *types.CustomMessage
	var err error
	wasOwed := driver.OwesContinuation()
	if wasOwed {
		message, err = driver.TakeOwedContinuation(session, lastTurn, activity)
	} else {
		message, err = driver.NextContinuationMessage(session, lastTurn, activity)
	}
	if err == nil {
		if message == nil {
			decision := GoalNotMinted(dropFailedPair)
			decision.BackoffWakeAt = driver.BackoffWakeAt()
			return decision
		}
		return GoalContinuationDecision{
			Kind: "minted", Message: message, DropFailedPair: dropFailedPair,
			mint: &goalContinuationMint{driver: driver, goalID: driver.state.GoalID, used: driver.state.ContinuationsUsed, owed: wasOwed},
		}
	}
	failure := err.Error()
	log.Printf("beehive: goal continuation mint failed the persist: %s", failure)
	if finishErr := driver.FinishForTerminalMessage(session, agent.StopReasonError, &failure, nil); finishErr != nil {
		log.Printf("beehive: goal error finish also failed: %v", finishErr)
	}
	return GoalContinuationDecision{Kind: "error", DropFailedPair: dropFailedPair, Err: fmt.Errorf("persist goal continuation: %w", err)}
}
