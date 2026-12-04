package daemon

import (
	"encoding/json"
	"fmt"
)

type Lane uint8

const (
	LaneSteering Lane = iota
	LaneFollowUp
)

func (l Lane) String() string {
	if l == LaneFollowUp {
		return "follow_up"
	}
	return "steering"
}

type TurnPolicy uint8

const (
	TurnQueued TurnPolicy = iota
	TurnInjected
	TurnDirect
)

func (p TurnPolicy) JournalValue() string {
	switch p {
	case TurnInjected:
		return "injected"
	case TurnDirect:
		return "direct"
	default:
		return "queued"
	}
}
func restoredTurnPolicy(payload json.RawMessage) TurnPolicy {
	var obj struct {
		ExecutionPolicy struct {
			NextTurnContextTiming string `json:"nextTurnContextTiming"`
		} `json:"executionPolicy"`
	}
	if json.Unmarshal(payload, &obj) == nil && obj.ExecutionPolicy.NextTurnContextTiming == "preparation" {
		return TurnDirect
	}
	return TurnQueued
}

type QueuePriority uint8

const (
	PriorityBackground QueuePriority = iota
	PriorityHuman
	PriorityPinned
)

func (p QueuePriority) rank() uint8 { return uint8(p) }

type QueuedItem struct {
	Message       string
	Priority      QueuePriority
	Preview       *string
	CustomMessage json.RawMessage
	AgentMessage  *string
	QueueKey      *string
	AdmissionID   *string
	QueueVisible  bool
	Policy        TurnPolicy
	ForcedBatch   bool
}

// EnqueuePriority inserts ahead of only the lower-priority suffix, preserving FIFO ties.
func EnqueuePriority(queue []QueuedItem, item QueuedItem) []QueuedItem {
	index := len(queue)
	for index > 0 && queue[index-1].Priority.rank() < item.Priority.rank() {
		index--
	}
	queue = append(queue, QueuedItem{})
	copy(queue[index+1:], queue[index:])
	queue[index] = item
	return queue
}

type TurnSettleKind uint8

const (
	TurnCompleted TurnSettleKind = iota
	TurnAborted
	TurnWithdrawn
	TurnFailed
)

type TurnSettle struct {
	Kind TurnSettleKind
	Text string
}

func (s TurnSettle) WireError() (string, bool) {
	switch s.Kind {
	case TurnCompleted:
		return "", false
	case TurnAborted:
		return "No response produced.", true
	case TurnWithdrawn, TurnFailed:
		return s.Text, true
	default:
		return fmt.Sprint(s.Kind), true
	}
}

const (
	AbortedTurnSettleError      = "No response produced."
	PromptAbortedBeforeDelivery = "Prompt aborted before delivery."
	QueuedPromptDeleted         = "Queued prompt was deleted before delivery."
	QueuedInputSuspended        = "Cannot admit a session action while queued session input is suspended."
)
