package daemon

import (
	"encoding/json"
	"sync/atomic"
)

const RosterPushDisableEnv = "PA_WORKER_DISABLE_ROSTER_PUSH"

var RosterSessionEventTriggers = []string{"turn_start", "turn_end", "agent_end", "rlm_progress_note", "bash_start", "bash_end", "compaction_start", "compaction_end", "auto_retry_start", "auto_retry_end", "tool_execution_start", "tool_execution_end", "message_end", "session_action_update", "session_info_changed", "thinking_level_changed"}

type RosterOutboundFrame struct {
	OutboundType string
	Payload      []byte
}

// FrameTriggersRosterFlush matches session event types and close/replacement tags.
func FrameTriggersRosterFlush(frame RosterOutboundFrame) bool {
	if frame.OutboundType != "session_event" {
		return false
	}
	var envelope struct {
		Type  string `json:"type"`
		Event struct {
			Type string `json:"type"`
		} `json:"event"`
	}
	if json.Unmarshal(frame.Payload, &envelope) != nil {
		return false
	}
	if envelope.Type == "session_closed" || envelope.Type == "session_replaced" {
		return true
	}
	for _, kind := range RosterSessionEventTriggers {
		if envelope.Event.Type == kind {
			return true
		}
	}
	return false
}

// RosterPushQueue coalesces activity updates into a single pending flush.
type RosterPushQueue struct {
	pending atomic.Bool
	notify  chan struct{}
}

func DisabledRosterPushQueue() *RosterPushQueue { return &RosterPushQueue{} }
func NewRosterPushQueue() *RosterPushQueue      { return &RosterPushQueue{notify: make(chan struct{}, 1)} }
func (q *RosterPushQueue) Push() {
	if q == nil || q.notify == nil {
		return
	}
	if q.pending.CompareAndSwap(false, true) {
		select {
		case q.notify <- struct{}{}:
		default:
		}
	}
}

// Next waits for work and clears the pending bit immediately before flush.
func (q *RosterPushQueue) Next(done <-chan struct{}) bool {
	if q == nil || q.notify == nil {
		return false
	}
	select {
	case <-q.notify:
		q.pending.Store(false)
		return true
	case <-done:
		return false
	}
}
func (q *RosterPushQueue) Pending() bool { return q != nil && q.pending.Load() }
