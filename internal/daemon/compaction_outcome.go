package daemon

import (
	"encoding/json"
	"log"
	"time"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

// CompactionOutcomeKind classifies why an automatic compaction did not succeed.
type CompactionOutcomeKind string

const (
	CompactionSkipped   CompactionOutcomeKind = "skipped"
	CompactionFailed    CompactionOutcomeKind = "failed"
	CompactionCancelled CompactionOutcomeKind = "cancelled"
)

// CompactionOutcomeReason identifies which path requested the compaction.
type CompactionOutcomeReason string

const (
	CompactionThreshold CompactionOutcomeReason = "threshold"
	CompactionOverflow  CompactionOutcomeReason = "overflow"
	CompactionRequested CompactionOutcomeReason = "requested"
)

// UnsuccessfulCompactionEvents returns the durable disclosure and terminal event
// in wire order. Cancellation records no user-facing error message.
func UnsuccessfulCompactionEvents(reason CompactionOutcomeReason, kind CompactionOutcomeKind, message string, instructions *string) (map[string]any, map[string]any) {
	aborted := kind == CompactionCancelled
	var text, severity *string
	if kind == CompactionSkipped {
		text = &message
		warning := "warning"
		severity = &warning
	}
	if kind == CompactionFailed {
		text = &message
	}
	row := map[string]any{
		"customType": "compaction_outcome",
		"content":    message,
		"display":    true,
		"details":    map[string]any{"reason": string(reason), "outcome": string(kind)},
		"timestamp":  uint64(time.Now().UnixMilli()),
	}
	event := CompactionEndUnsuccessful(string(reason), aborted, text, severity, instructions)
	return row, event
}

func (e *AgentSessionEngine) emitUnsuccessfulCompaction(reason CompactionOutcomeReason, kind CompactionOutcomeKind, message string, instructions *string, emit func(EngineEvent) bool) bool {
	row, endPayload := UnsuccessfulCompactionEvents(reason, kind, message, instructions)
	rowJSON, err := json.Marshal(row)
	if err != nil {
		return false
	}
	var customMessage core.CustomMessage
	if err := json.Unmarshal(rowJSON, &customMessage); err != nil {
		return false
	}
	handles := e.BuiltHandles()
	if handles != nil && handles.Session != nil && handles.Session.Session != nil && handles.TurnAgent != nil {
		live := handles.Session.Session
		if live.CompactionFlight != nil {
			live.CompactionFlight.Lock()
		}
		if live.Session != nil {
			if _, err := live.Session.AppendCustomMessageRetained(customMessage.CustomType, customMessage.Content, customMessage.Display, customMessage.Details); err != nil {
				log.Printf("bh-daemon: compaction outcome persistence failed: %v", err)
			}
		}
		if loopMessage, ok := core.SessionMessageToLoop(core.SessionAgentMessage{Custom: customMessage}); ok {
			handles.TurnAgent.MutateMessages(func(messages *[]agent.AgentMessage) { *messages = append(*messages, loopMessage) })
		}
		if live.CompactionFlight != nil {
			live.CompactionFlight.Unlock()
		}
	}
	custom, err := EngineEventValue("custom_message", map[string]any{"message": customMessage})
	if err != nil || emit != nil && !emit(custom) {
		return false
	}
	end, err := EngineEventValue("compaction_end", endPayload)
	return err == nil && (emit == nil || emit(end))
}
