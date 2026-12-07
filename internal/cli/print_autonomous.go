package cli

import (
	"context"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

// GoalContinuationKind identifies which goal arm owns the natural turn boundary.
type GoalContinuationKind uint8

const (
	GoalContinuationFallThrough GoalContinuationKind = iota
	GoalContinuationQueuedInput
	GoalContinuationRequestedCompaction
	GoalContinuationThresholdDue
	GoalContinuationHeldForRLMWork
	GoalContinuationGoalRow
)

type GoalContinuationDecision struct {
	Kind GoalContinuationKind
	Rows []agent.AgentMessage
}

// PrintGoalContinuation computes the goal arm before autonomous policy is consulted.
type PrintGoalContinuation func(context.Context, agent.ShouldStopAfterTurnContext, bool) (GoalContinuationDecision, error)

// PrintRLMWork reports whether inline descendants still have unsettled work.
type PrintRLMWork func(context.Context) bool

// WirePrintAutonomousContinuation installs the goal-first natural-turn continuation hook.
// The goal callback owns its queue/compaction decisions; autonomous policy is the fall-through.
func WirePrintAutonomousContinuation(a *agent.Agent, autonomous *HeadlessAutonomous, goal PrintGoalContinuation, rlmWork PrintRLMWork) {
	a.SetContinuationHook(func(ctx context.Context, turn agent.ShouldStopAfterTurnContext, _ agent.AbortSignal) ([]agent.AgentMessage, error) {
		unsettled := rlmWork != nil && rlmWork(ctx)
		decision := GoalContinuationDecision{Kind: GoalContinuationFallThrough}
		var err error
		if goal != nil {
			decision, err = goal(ctx, turn, unsettled)
			if err != nil {
				return nil, err
			}
		}
		switch decision.Kind {
		case GoalContinuationQueuedInput, GoalContinuationRequestedCompaction, GoalContinuationHeldForRLMWork:
			return nil, nil
		case GoalContinuationGoalRow:
			return append([]agent.AgentMessage(nil), decision.Rows...), nil
		case GoalContinuationThresholdDue:
			if unsettled && autonomous.HoldRLMContinuation() {
				return nil, nil
			}
			if text, ok := autonomous.FollowUpMessage(ctx, &turn.Message); ok {
				autonomous.HoldThresholdContinuation(text)
			}
			return nil, nil
		case GoalContinuationFallThrough:
			if unsettled && autonomous.HoldRLMContinuation() {
				return nil, nil
			}
			if text, ok := autonomous.FollowUpMessage(ctx, &turn.Message); ok {
				return []agent.AgentMessage{AutonomousContinuationRow(text)}, nil
			}
			return nil, nil
		default:
			return nil, nil
		}
	})
}

// AutonomousContinuationRow is the next user turn minted by autonomous policy.
func AutonomousContinuationRow(text string) agent.AgentMessage {
	return core.AutonomousContinuationLoopRow(text, uint64(time.Now().UnixMilli()))
}
