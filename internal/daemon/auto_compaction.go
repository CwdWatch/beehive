package daemon

import (
	"context"
	"encoding/json"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
)

// AutoCompactionRun records whether a threshold check ran or committed a summary.
type AutoCompactionRun uint8

const (
	AutoCompactionNotDue AutoCompactionRun = iota
	AutoCompactionRan
	AutoCompactionCompacted
	AutoCompactionCancelled
)

// ContinuesThresholdChecks determines whether another threshold check is allowed.
// A failed or skipped attempt suppresses subsequent checks for this turn.
func (r AutoCompactionRun) ContinuesThresholdChecks() bool { return r != AutoCompactionRan }

// AutoCompactionDecision reports whether usage crosses the configured reserve.
func AutoCompactionDecision(contextTokens, contextLimit, reserveTokens uint64) bool {
	if contextLimit == 0 {
		return false
	}
	threshold := contextLimit
	if reserveTokens < contextLimit {
		threshold -= reserveTokens
	} else {
		threshold = 0
	}
	return contextTokens >= threshold
}

// RunAutoCompaction checks context reserve and, when due, emits the threshold event pair around a compaction.
func (e *AgentSessionEngine) RunAutoCompaction(ctx context.Context, emit func(EngineEvent) bool) AutoCompactionRun {
	if !e.autoCompactionEnabled.Load() {
		return AutoCompactionNotDue
	}
	model, err := e.SessionModel()
	if err != nil {
		return AutoCompactionNotDue
	}
	handles := e.BuiltHandles()
	if handles == nil || handles.Session == nil || handles.Session.Session == nil || handles.TurnAgent == nil {
		return AutoCompactionNotDue
	}
	live := handles.Session.Session
	if !AutoCompactionDecision(core.EstimateContextTokens(handles.TurnAgent.State().Messages).Tokens, model.ContextWindow, live.Compaction.ReserveTokens) {
		return AutoCompactionNotDue
	}
	start, err := EngineEventValue("compaction_start", CompactionStartEvent("threshold", nil))
	if err != nil || (emit != nil && !emit(start)) {
		return AutoCompactionCancelled
	}
	compactCtx, cancel := context.WithCancel(ctx)
	controller := e.SetAutoCompactionAbort(cancel)
	defer func() {
		e.clearAutoCompactionAbort(controller)
		cancel()
	}()
	outcome, runErr := e.RunCompaction(compactCtx, CompactionRequest{})
	if runErr != nil {
		outcome = CompactionOutcome{Kind: "failed", Error: runErr.Error()}
	}
	if outcome.Kind == "compacted" && outcome.Run != nil {
		if len(outcome.Run.IpythonState) > 0 {
			var notice any
			if err := json.Unmarshal(outcome.Run.IpythonState, &notice); err != nil {
				return AutoCompactionRan
			}
			event, err := EngineEventValue("custom_message", notice)
			if err != nil || (emit != nil && !emit(event)) {
				return AutoCompactionCancelled
			}
		}
		result, err := CompactionResultValue(outcome.Run.Result, outcome.Run.Entry)
		if err != nil {
			return AutoCompactionRan
		}
		var resultValue, entryValue any
		if err := json.Unmarshal(result, &resultValue); err != nil {
			return AutoCompactionRan
		}
		if err := json.Unmarshal(outcome.Run.Entry, &entryValue); err != nil {
			return AutoCompactionRan
		}
		compaction := map[string]any{"entry": entryValue, "event": CompactionEndSuccess("threshold", resultValue, false, nil)}
		end, err := EngineEventValue("compaction", compaction)
		if err != nil || (emit != nil && !emit(end)) {
			return AutoCompactionCancelled
		}
		return AutoCompactionCompacted
	}
	kind := CompactionFailed
	message := "Auto-compaction failed: " + outcome.Error
	if outcome.Kind == "skipped" {
		kind = CompactionSkipped
		message = "Auto-compaction skipped: " + outcome.Message
	}
	if outcome.Kind == "aborted" {
		kind = CompactionCancelled
		message = "Compaction cancelled"
	}
	row, endPayload := UnsuccessfulCompactionEvents(CompactionThreshold, kind, message)
	rowJSON, err := json.Marshal(row)
	if err != nil {
		return AutoCompactionRan
	}
	var customMessage core.CustomMessage
	if err := json.Unmarshal(rowJSON, &customMessage); err != nil {
		return AutoCompactionRan
	}
	if live.CompactionFlight != nil {
		live.CompactionFlight.Lock()
		defer live.CompactionFlight.Unlock()
	}
	if _, err := live.Session.AppendCustomMessageRetained(customMessage.CustomType, customMessage.Content, customMessage.Display, customMessage.Details); err != nil {
		eprintln("bh-daemon: compaction outcome persistence failed:", err)
	}
	if loopMessage, ok := core.SessionMessageToLoop(core.SessionAgentMessage{Custom: customMessage}); ok {
		handles.TurnAgent.MutateMessages(func(messages *[]agent.AgentMessage) { *messages = append(*messages, loopMessage) })
	}
	custom, err := EngineEventValue("custom_message", customMessage)
	if err != nil || (emit != nil && !emit(custom)) {
		return AutoCompactionCancelled
	}
	end, err := EngineEventValue("compaction", map[string]any{"entry": nil, "event": endPayload})
	if err != nil || (emit != nil && !emit(end)) {
		return AutoCompactionCancelled
	}
	return AutoCompactionRan
}
