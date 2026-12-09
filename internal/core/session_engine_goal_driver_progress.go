package core

import (
	"github.com/csmoke66/beehive/internal/agent"
	"math"
	"strings"
)

const continuationNoProgressBackoffBaseMS uint64 = 10_000
const continuationNoProgressBackoffMaxMS uint64 = 5 * 60 * 1_000

const GoalBackoffWakeCronLabel = "goal-backoff-wake"
const GoalBackoffWakeMarkerText = "<goal_backoff_wake>\nThe goal continuation backoff window has elapsed; this wake is automatic. Continue the goal work from where it stopped.\n</goal_backoff_wake>"

// TurnActivity says whether a settled turn called any tool. A goal turn that only talks (for
// example "waiting on the workers") makes no progress and backs the continuation off.
type TurnActivity uint8

const (
	TurnUsedTools TurnActivity = iota
	TurnWithoutTools
)

// TurnProducedNoOutput reports whether every content block is empty.
func TurnProducedNoOutput(message *agent.AssistantMessage) bool {
	for _, part := range message.Content {
		typeName := part.Type
		if typeName == "" {
			switch {
			case part.Text != nil:
				typeName = "text"
			case part.Thinking != nil:
				typeName = "thinking"
			case part.ToolCall != nil:
				typeName = "toolCall"
			}
		}
		switch typeName {
		case "text":
			if part.Text != nil && part.Text.Text != "" {
				return false
			}
		case "thinking":
			if part.Thinking != nil && part.Thinking.Thinking != "" {
				return false
			}
		case "toolCall":
			return false
		}
	}
	return true
}

// TerminalProviderFailure returns the diagnostic for a terminal non-quota provider failure.
func TerminalProviderFailure(message *agent.AssistantMessage) *string {
	if message.StopReason != agent.StopReasonError || ProviderStreamFailureKind(message) == "rate_limit" {
		return nil
	}
	value := "Assistant response failed"
	if message.ErrorMessage != nil && *message.ErrorMessage != "" {
		value = *message.ErrorMessage
	}
	return &value
}

func (d *GoalDriver) progressGate(session *SessionManager, turn *agent.AssistantMessage, activity TurnActivity) (bool, error) {
	thisGoal := d.state.CreatedAt == nil || turn.Timestamp > int64(*d.state.CreatedAt)
	newTurn := d.countedNoProgressTurnMS == nil || turn.Timestamp > *d.countedNoProgressTurnMS
	if thisGoal {
		if failure := TerminalProviderFailure(turn); failure != nil {
			kind := ProviderStreamFailureKind(turn)
			if kind == "refusal" || kind == "safety" || ClassifyErrorMessage(*failure).Subtype == "refusal" {
				if err := d.recordFailedTurn(session, failure, stringPointerOrNil(kind)); err != nil {
					return false, err
				}
				return false, nil
			}
			if newTurn {
				if err := d.recordFailedTurn(session, failure, stringPointerOrNil(kind)); err != nil {
					return false, err
				}
				d.countedNoProgressTurnMS = int64Pointer(turn.Timestamp)
				return false, nil
			}
			return true, nil
		}
	}
	if thisGoal && newTurn {
		if ProviderStreamFailureKind(turn) == "rate_limit" {
			d.countedNoProgressTurnMS = int64Pointer(turn.Timestamp)
			d.noProgressBackoffUntilMS = 0
			d.parkedRefusalUntilMS = nowMillis() + continuationNoProgressBackoffBaseMS
			return false, nil
		}
		if TurnProducedNoOutput(turn) || activity == TurnWithoutTools {
			d.countedNoProgressTurnMS = int64Pointer(turn.Timestamp)
			if d.noProgressStreak < math.MaxUint32 {
				d.noProgressStreak++
			}
			exponent := d.noProgressStreak - 1
			multiplier := uint64(math.MaxUint64)
			if exponent < 64 {
				multiplier = uint64(1) << exponent
			}
			delay := continuationNoProgressBackoffBaseMS
			if multiplier > math.MaxUint64/delay {
				delay = continuationNoProgressBackoffMaxMS
			} else {
				delay *= multiplier
			}
			if delay > continuationNoProgressBackoffMaxMS {
				delay = continuationNoProgressBackoffMaxMS
			}
			d.noProgressBackoffUntilMS = nowMillis() + delay
			next := d.state
			next.NoProgressStreak = uint32Pointer(d.noProgressStreak)
			next.NoProgressTurnMs = int64Pointer(turn.Timestamp)
			if err := d.setState(session, next); err != nil {
				return false, err
			}
			return false, nil
		}
		if d.noProgressStreak != 0 {
			d.noProgressStreak = 0
			d.noProgressBackoffUntilMS = 0
			d.parkedRefusalUntilMS = 0
			d.countedNoProgressTurnMS = int64Pointer(turn.Timestamp)
			next := d.state
			next.NoProgressStreak = uint32Pointer(0)
			next.NoProgressTurnMs = int64Pointer(turn.Timestamp)
			if err := d.setState(session, next); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func stringPointerOrNil(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
func int64Pointer(v int64) *int64    { return &v }
func uint32Pointer(v uint32) *uint32 { return &v }
