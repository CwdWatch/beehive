package daemon

import (
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// AcpCancelledResponse is the ACP prompt result for a cancelled turn.
func AcpCancelledResponse(id any) map[string]any {
	return AcpJSONRPCResponse(id, map[string]any{"stopReason": "cancelled"})
}

// AcpPromptBlockError returns the invalid-params frame used when an ACP
// prompt contains an unsupported or malformed block.
func AcpPromptBlockError(id any, reason error) map[string]any {
	message := "invalid prompt block"
	if reason != nil {
		message = reason.Error()
	}
	return ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": message})
}

// AcpTurnFailure renders a daemon prompt failure using the ACP error frame.
func AcpTurnFailure(id any, failure, details string) map[string]any {
	return AcpTurnFailureError(id, failure, details)
}

// AcpPromptBackend is the daemon boundary used by one ACP prompt turn.
type AcpPromptBackend interface {
	Prompt(sessionID, admissionID, text string, images []AcpImageBlock) (<-chan map[string]any, error)
	CancelPrompt(sessionID, admissionID string) error
	WaitForIdle(sessionID string) error
	OutstandingSubagents(sessionID string) (uint64, error)
	PromptAutonomousStatus(sessionID string, waitForRLMQuiescence bool) (*core.AgentAutonomousStatus, uint64, error)
}
type AcpPromptResult struct {
	StopReason AcpStopReason
	Cancelled  bool
	Failure    string
}

func AcpPromptQuiescence(status *core.AgentAutonomousStatus, subagents, backgroundJobs uint64) BeehiveQuiescenceMeta {
	remaining := uint64(0)
	if status != nil && status.Enabled && status.Limits.MaxContinuations > status.ContinuationsUsed {
		remaining = status.Limits.MaxContinuations - status.ContinuationsUsed
	}
	return BeehiveQuiescenceMeta{OutstandingSubagents: subagents, RemainingAutonomousContinuations: remaining, OutstandingBackgroundJobs: backgroundJobs}
}
func AcpTurnIsCancelled(state *AcpDaemonState, admissionID string) bool {
	return state.AcpTurnCancelled(admissionID)
}
func AcpReleaseTurnSlot(state *AcpDaemonState, admissionID string) bool {
	state.mu.Lock()
	if state.Session == nil || state.Session.Turn == nil || state.Session.Turn.AdmissionID != admissionID {
		state.mu.Unlock()
		return false
	}
	cancelDone := state.CancelDone
	state.mu.Unlock()
	if cancelDone != nil {
		<-cancelDone
	}
	return state.AcpFinishPrompt(admissionID)
}
func AcpPromptErrorBoundary(producer *AcpUpdateProducer, turnID uint64) {
	outcome := BeehiveError
	update := AcpUpdate("session_info_update", map[string]any{"_meta": map[string]any{BeehiveMetaNamespace: map[string]any{"phase": BeehiveResponseBoundary, "outcome": outcome, "terminalQuiescenceExpected": false}}})
	producer.Publish(update, turnID, BeehiveResponseBoundary, &outcome)
}
func AcpPromptFailure(id any, failure, message string, producer *AcpUpdateProducer, state *AcpDaemonState, admissionID string) map[string]any {
	if producer != nil {
		turnID := producer.ActivePromptTurn()
		AcpPromptErrorBoundary(producer, turnID)
		producer.FinishPrompt(turnID)
	}
	state.AcpFinishPrompt(admissionID)
	return AcpTurnFailure(id, failure, message)
}

// AcpRunPrompt validates/admit a turn, maps streamed worker events, publishes
// the response boundary, then waits for daemon quiescence before returning.
func AcpRunPrompt(id any, params map[string]any, admissionID string, state *AcpDaemonState, backend AcpPromptBackend) map[string]any {
	pp := AcpParsePromptParams(params)
	if !state.AcpAdmitPrompt(pp.SessionID, admissionID) {
		return ErrorResponse(id, INVALID_PARAMS, "Invalid params", map[string]any{"reason": "Unknown, busy, or closing ACP session"})
	}
	raw := make([]any, len(pp.Prompt))
	copy(raw, pp.Prompt)
	text, images, err := AcpParsePromptBlocks(raw)
	if err != nil {
		state.AcpFinishPrompt(admissionID)
		return AcpPromptBlockError(id, err)
	}
	state.mu.Lock()
	hosted := state.Session
	sessionID := ""
	var producer *AcpUpdateProducer
	if hosted != nil {
		sessionID = hosted.DaemonActiveSessionID
		producer = hosted.Producer
	}
	state.mu.Unlock()
	if producer == nil {
		return AcpPromptFailure(id, "hosted session is unavailable", "hosted producer is unavailable", nil, state, admissionID)
	}
	turnID := producer.ActivePromptTurn()
	if state.AcpTurnCancelled(admissionID) {
		producer.FinishPrompt(turnID)
		state.AcpFinishPrompt(admissionID)
		return AcpCancelledResponse(id)
	}
	events, err := backend.Prompt(sessionID, admissionID, text, images)
	if err != nil {
		return AcpPromptFailure(id, err.Error(), err.Error(), producer, state, admissionID)
	}
	var assistantStop *types.StopReason
	mapping := AcpWireMappingState{}
	for event := range events {
		if state.AcpTurnCancelled(admissionID) {
			_ = backend.CancelPrompt(sessionID, admissionID)
			producer.FinishPrompt(turnID)
			state.AcpFinishPrompt(admissionID)
			return AcpCancelledResponse(id)
		}
		if event["type"] == "message_end" {
			message, _ := event["message"].(map[string]any)
			if raw, ok := message["stopReason"].(string); ok {
				reason := types.StopReason(raw)
				assistantStop = &reason
				state.mu.Lock()
				if state.Session != nil && state.Session.AcpSessionID == pp.SessionID {
					state.Session.AssistantStopReason = raw
				}
				state.mu.Unlock()
			}
		}
		for _, update := range AcpWireUpdates(event, &mapping) {
			if !producer.Publish(update, turnID, BeehiveEvent, nil) {
				return AcpPromptFailure(id, "publish", "ACP update producer is closed", producer, state, admissionID)
			}
		}
	}
	if state.AcpTurnCancelled(admissionID) {
		_ = backend.CancelPrompt(sessionID, admissionID)
		producer.FinishPrompt(turnID)
		state.AcpFinishPrompt(admissionID)
		return AcpCancelledResponse(id)
	}
	initialStatus, initialJobs, err := backend.PromptAutonomousStatus(sessionID, false)
	if state.AcpTurnCancelled(admissionID) {
		_ = backend.CancelPrompt(sessionID, admissionID)
		producer.FinishPrompt(turnID)
		state.AcpFinishPrompt(admissionID)
		return AcpCancelledResponse(id)
	}
	if err != nil {
		initialStatus = nil
		initialJobs = 0
	}
	initialChildren, err := backend.OutstandingSubagents(sessionID)
	if state.AcpTurnCancelled(admissionID) {
		_ = backend.CancelPrompt(sessionID, admissionID)
		producer.FinishPrompt(turnID)
		state.AcpFinishPrompt(admissionID)
		return AcpCancelledResponse(id)
	}
	if err != nil {
		return AcpPromptFailure(id, err.Error(), err.Error(), producer, state, admissionID)
	}
	boundary := AcpUpdate("session_info_update", map[string]any{"_meta": map[string]any{BeehiveMetaNamespace: map[string]any{"terminalQuiescenceExpected": true}}})
	boundaryPublished := producer.Publish(boundary, turnID, BeehiveResponseBoundary, ptrOutcome(BeehiveResult))
	initialMeta := BeehiveSessionMeta{Quiescence: ptrQuiescence(AcpPromptQuiescence(initialStatus, initialChildren, initialJobs))}
	if initialStatus != nil && initialStatus.Enabled {
		meta := AutonomousMeta(initialStatus)
		initialMeta.Autonomous = &meta
	}
	completion := AcpUpdate("session_info_update", map[string]any{"_meta": BeehiveMeta(initialMeta)})
	completionPublished := producer.Publish(completion, turnID, BeehiveEvent, nil)
	var settledStatus *core.AgentAutonomousStatus
	var settledChildren uint64
	var settledJobs uint64
	for {
		if state.AcpTurnCancelled(admissionID) {
			_ = backend.CancelPrompt(sessionID, admissionID)
			producer.FinishPrompt(turnID)
			state.AcpFinishPrompt(admissionID)
			return AcpCancelledResponse(id)
		}
		if err = backend.WaitForIdle(sessionID); err != nil {
			return AcpPromptFailure(id, err.Error(), "ACP lifecycle reconciliation failed: "+err.Error(), producer, state, admissionID)
		}
		settledStatus, settledJobs, err = backend.PromptAutonomousStatus(sessionID, true)
		if state.AcpTurnCancelled(admissionID) {
			_ = backend.CancelPrompt(sessionID, admissionID)
			producer.FinishPrompt(turnID)
			state.AcpFinishPrompt(admissionID)
			return AcpCancelledResponse(id)
		}
		if err != nil {
			return AcpPromptFailure(id, err.Error(), "ACP lifecycle reconciliation failed: "+err.Error(), producer, state, admissionID)
		}
		settledChildren, err = backend.OutstandingSubagents(sessionID)
		if state.AcpTurnCancelled(admissionID) {
			_ = backend.CancelPrompt(sessionID, admissionID)
			producer.FinishPrompt(turnID)
			state.AcpFinishPrompt(admissionID)
			return AcpCancelledResponse(id)
		}
		if err != nil {
			return AcpPromptFailure(id, err.Error(), "ACP lifecycle reconciliation failed: "+err.Error(), producer, state, admissionID)
		}
		if settledChildren == 0 {
			break
		}
	}
	producer.FinishPrompt(turnID)
	terminalMeta := BeehiveSessionMeta{Quiescence: ptrQuiescence(AcpPromptQuiescence(settledStatus, settledChildren, settledJobs))}
	if settledStatus != nil && settledStatus.Enabled {
		meta := AutonomousMeta(settledStatus)
		terminalMeta.Autonomous = &meta
	}
	terminal := AcpUpdate("session_info_update", map[string]any{"_meta": BeehiveMeta(terminalMeta)})
	outcome := BeehiveResult
	terminalPublished := producer.Publish(terminal, turnID, BeehiveTerminalQuiescence, &outcome)
	if !boundaryPublished || !completionPublished || !terminalPublished {
		state.AcpFinishPrompt(admissionID)
		return AcpTurnFailure(id, "Failed to publish ACP completion", "Failed to publish ACP completion")
	}
	state.mu.Lock()
	if state.Session != nil && state.Session.AcpSessionID == pp.SessionID && state.Session.AssistantStopReason != "" {
		reason := types.StopReason(state.Session.AssistantStopReason)
		assistantStop = &reason
	}
	cancelled := state.Session == nil || state.Session.Turn == nil || state.Session.Turn.AdmissionID != admissionID || state.Session.Turn.Cancelled
	state.mu.Unlock()
	stop := AcpStopReasonForStatus(cancelled, settledStatus, assistantStop)
	state.AcpFinishPrompt(admissionID)
	return AcpJSONRPCResponse(id, map[string]any{"stopReason": stop})
}
func ptrQuiescence(v BeehiveQuiescenceMeta) *BeehiveQuiescenceMeta { return &v }
func ptrOutcome(v BeehiveOutcome) *BeehiveOutcome                  { return &v }

// AcpHandleSessionPrompt replies after prompt completion updates are queued.
func AcpHandleSessionPrompt(id any, params map[string]any, admissionID string, state *AcpDaemonState, backend AcpPromptBackend, sink AcpFrameSink) {
	reply := AcpRunPrompt(id, params, admissionID, state, backend)
	AcpReleaseTurnSlot(state, admissionID)
	sendAcpFrame(sink, reply)
}
