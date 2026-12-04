package daemon

import "fmt"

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
func AcpTurnFailure(id any, failure, message string) map[string]any {
	return ErrorResponse(id, INTERNAL_ERROR, fmt.Sprintf("%s: %s", failure, message), nil)
}

// AcpPromptBackend is the daemon boundary used by one ACP prompt turn.
type AcpPromptBackend interface {
	Prompt(sessionID, admissionID, text string, images []AcpImageBlock) (<-chan map[string]any, error)
	CancelPrompt(sessionID, admissionID string) error
	WaitForIdle(sessionID string) error
	OutstandingSubagents(sessionID string) (uint64, error)
}
type AcpPromptResult struct {
	StopReason AcpStopReason
	Cancelled  bool
	Failure    string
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
		state.AcpFinishPrompt(admissionID)
		return AcpTurnFailure(id, "session", "hosted producer is unavailable")
	}
	events, err := backend.Prompt(sessionID, admissionID, text, images)
	if err != nil {
		state.AcpFinishPrompt(admissionID)
		return AcpTurnFailure(id, "prompt", err.Error())
	}
	var lastStop AcpStopReason
	mapping := AcpWireMappingState{}
	for event := range events {
		if state.AcpTurnCancelled(admissionID) {
			_ = backend.CancelPrompt(sessionID, admissionID)
			state.AcpFinishPrompt(admissionID)
			return AcpCancelledResponse(id)
		}
		if event["type"] == "message_end" {
			message, _ := event["message"].(map[string]any)
			if stop, ok := message["stopReason"].(string); ok {
				lastStop = AcpStopReason(stop)
			}
		}
		for _, update := range AcpWireUpdates(event, &mapping) {
			if !producer.Publish(update, producer.ActivePromptTurn(), BeehiveEvent, nil) {
				state.AcpFinishPrompt(admissionID)
				return AcpTurnFailure(id, "publish", "ACP update producer is closed")
			}
		}
	}
	if state.AcpTurnCancelled(admissionID) {
		_ = backend.CancelPrompt(sessionID, admissionID)
		state.AcpFinishPrompt(admissionID)
		return AcpCancelledResponse(id)
	}
	if lastStop == "" {
		lastStop = AcpStopEndTurn
	}
	boundary := AcpUpdate("session_info_update", map[string]any{"_meta": map[string]any{BeehiveMetaNamespace: map[string]any{"phase": "responseBoundary", "outcome": "result"}}})
	turnID := producer.ActivePromptTurn()
	if !producer.Publish(boundary, turnID, BeehiveResponseBoundary, ptrOutcome(BeehiveResult)) {
		state.AcpFinishPrompt(admissionID)
		return AcpTurnFailure(id, "publish", "response boundary could not be queued")
	}
	if err = backend.WaitForIdle(sessionID); err != nil {
		state.AcpFinishPrompt(admissionID)
		return AcpTurnFailure(id, "settlement", err.Error())
	}
	count, _ := backend.OutstandingSubagents(sessionID)
	terminal := AcpUpdate("session_info_update", map[string]any{"_meta": map[string]any{BeehiveMetaNamespace: map[string]any{"phase": "terminalQuiescence", "outcome": "result", "quiescence": map[string]any{"outstandingSubagents": count}}}})
	_ = producer.Publish(terminal, turnID, BeehiveTerminalQuiescence, ptrOutcome(BeehiveResult))
	producer.FinishPrompt(turnID)
	state.AcpFinishPrompt(admissionID)
	return AcpJSONRPCResponse(id, map[string]any{"stopReason": lastStop})
}
func ptrOutcome(v BeehiveOutcome) *BeehiveOutcome { return &v }
