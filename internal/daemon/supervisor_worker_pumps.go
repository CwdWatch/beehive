package daemon

import "encoding/json"

// WorkerResponseFrame encodes the routing header for a response sent by a worker.
// The payload remains opaque bytes, as it does on the private worker transport.
type WorkerResponseFrame struct {
	OutboundType    string          `json:"outboundType"`
	RequestID       string          `json:"requestId"`
	OK              *bool           `json:"ok,omitempty"`
	ActiveSessionID *string         `json:"activeSessionId,omitempty"`
	Payload         json.RawMessage `json:"-"`
}

// WorkerEventPayload safely decodes a worker event payload, rejecting malformed JSON.
func WorkerEventPayload(payload []byte) (json.RawMessage, error) {
	if !json.Valid(payload) {
		return nil, &json.SyntaxError{}
	}
	return append(json.RawMessage(nil), payload...), nil
}
