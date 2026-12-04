package daemon

import "encoding/json"

type ReceivingSessionSummary struct {
	ActiveSessionID *string `json:"activeSessionId"`
	SessionID       string  `json:"sessionId"`
	RuntimeKind     *string `json:"runtimeKind"`
	SessionName     *string `json:"sessionName"`
}

// receivingTarget builds the a2a delivery receipt endpoint from a session summary.
func receivingTarget(summary ReceivingSessionSummary) json.RawMessage {
	active, runtime := "", "top-level"
	if summary.ActiveSessionID != nil {
		active = *summary.ActiveSessionID
	}
	if summary.RuntimeKind != nil {
		runtime = *summary.RuntimeKind
	}
	result := struct {
		ActiveSessionID string  `json:"activeSessionId"`
		SessionID       string  `json:"sessionId"`
		RuntimeKind     string  `json:"runtimeKind"`
		SessionName     *string `json:"sessionName,omitempty"`
	}{active, summary.SessionID, runtime, nil}
	if summary.SessionName != nil && *summary.SessionName != "" {
		result.SessionName = summary.SessionName
	}
	encoded, _ := json.Marshal(result)
	return encoded
}
