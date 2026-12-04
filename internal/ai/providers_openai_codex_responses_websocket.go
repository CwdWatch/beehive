package ai

import (
	"encoding/json"
	"sync/atomic"
)

const SessionWebsocketCacheTTLMS uint64 = 300000
const CodexWebsocketBeta = OpenAIBetaResponsesWebsockets

type ContinuationState struct {
	LastRequestBody   json.RawMessage
	LastResponseID    string
	LastResponseItems []json.RawMessage
	ConnectionID      uint64
}
type WebSocketFrame struct {
	Opcode  byte
	Payload []byte
}

var nextCodexConnectionID atomic.Uint64

func NextCodexConnectionID() uint64 { return nextCodexConnectionID.Add(1) }
func BunWebsocketConnectFailure(url, cause string) WebSocketTransportError {
	return NewWebSocketRuntimeError("WebSocket connection to '" + url + "' failed: " + cause)
}
func WebsocketCloseError(code uint16, reason string) WebSocketTransportError {
	return NewWebSocketCloseError(code, reason)
}
func WebsocketProtocolError(message string) CodexProtocolError {
	return CodexProtocolError{Message: message}
}
func BuildCachedWebsocketRequestBody(previous json.RawMessage, responseID string, items []json.RawMessage) json.RawMessage {
	var body map[string]json.RawMessage
	if json.Unmarshal(previous, &body) != nil {
		body = map[string]json.RawMessage{}
	}
	id, _ := json.Marshal(responseID)
	body["previous_response_id"] = id
	var input []json.RawMessage
	_ = json.Unmarshal(body["input"], &input)
	input = append(input, items...)
	body["input"], _ = json.Marshal(input)
	out, _ := json.Marshal(body)
	return out
}
