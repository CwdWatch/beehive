package ai

import (
	"encoding/json"
	"reflect"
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
	if json.Unmarshal(previous, &body) != nil || body == nil {
		return json.RawMessage(`{}`)
	}
	id, _ := json.Marshal(responseID)
	body["previous_response_id"] = id
	body["input"], _ = json.Marshal(items)
	out, _ := json.Marshal(body)
	return out
}

// GetCachedWebsocketInputDelta returns the suffix after the prior request and its response items,
// but only when every other request parameter and the entire prefix match.
func GetCachedWebsocketInputDelta(body json.RawMessage, continuation ContinuationState) ([]json.RawMessage, bool) {
	var current, prior map[string]json.RawMessage
	if json.Unmarshal(body, &current) != nil || json.Unmarshal(continuation.LastRequestBody, &prior) != nil || current == nil || prior == nil {
		return nil, false
	}
	strip := func(value map[string]json.RawMessage) map[string]json.RawMessage {
		copy := make(map[string]json.RawMessage, len(value))
		for key, item := range value {
			if key != "input" && key != "previous_response_id" {
				copy[key] = item
			}
		}
		return copy
	}
	var currentOther, priorOther any
	if json.Unmarshal(mustJSON(strip(current)), &currentOther) != nil || json.Unmarshal(mustJSON(strip(prior)), &priorOther) != nil || !reflect.DeepEqual(currentOther, priorOther) {
		return nil, false
	}
	var currentInput, priorInput []json.RawMessage
	if json.Unmarshal(current["input"], &currentInput) != nil || json.Unmarshal(prior["input"], &priorInput) != nil {
		return nil, false
	}
	baseline := append(append([]json.RawMessage(nil), priorInput...), continuation.LastResponseItems...)
	if len(currentInput) < len(baseline) {
		return nil, false
	}
	for i := range baseline {
		var left, right any
		if json.Unmarshal(currentInput[i], &left) != nil || json.Unmarshal(baseline[i], &right) != nil || !reflect.DeepEqual(left, right) {
			return nil, false
		}
	}
	return currentInput[len(baseline):], true
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

// BuildCachedWebsocketContinuationBody uses a response-id delta only on the connection that
// produced it. Otherwise it returns the full request body unchanged.
func BuildCachedWebsocketContinuationBody(body json.RawMessage, continuation *ContinuationState, connectionID uint64) json.RawMessage {
	if continuation == nil || continuation.ConnectionID != connectionID || continuation.LastResponseID == "" {
		return body
	}
	delta, ok := GetCachedWebsocketInputDelta(body, *continuation)
	if !ok {
		return body
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(body, &request) != nil || request == nil {
		return body
	}
	request["previous_response_id"], _ = json.Marshal(continuation.LastResponseID)
	request["input"], _ = json.Marshal(delta)
	out, err := json.Marshal(request)
	if err != nil {
		return body
	}
	return out
}
