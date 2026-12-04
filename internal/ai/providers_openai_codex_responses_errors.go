package ai

import (
	"encoding/json"
	"fmt"
	"strings"
)

type CodexAPIError struct {
	Message      string
	Code         *string
	Status       *uint16
	RetryAfterMS *uint64
}
type CodexProtocolError struct{ Message string }
type WebSocketTransportError struct {
	Message string
	Code    *uint16
}

func (e WebSocketTransportError) Error() string { return e.Message }

const (
	WebsocketCloseCodeStatus       uint16 = 1005
	WebsocketCloseCodeAbnormal     uint16 = 1006
	WebsocketCloseCodeProtocol     uint16 = 1002
	WebsocketCloseCodeTooBig       uint16 = 1009
	WebsocketConnectionEndedReason        = "Connection ended"
)

func NewWebSocketCloseError(code uint16, reason string) WebSocketTransportError {
	if reason == "" && code == WebsocketCloseCodeTooBig {
		reason = "message too big"
	}
	msg := fmt.Sprintf("WebSocket closed %d", code)
	if reason != "" {
		msg += " " + reason
	}
	return WebSocketTransportError{Message: msg, Code: &code}
}
func NewWebSocketRuntimeError(message string) WebSocketTransportError {
	return WebSocketTransportError{Message: message}
}
func (e WebSocketTransportError) ErrorName() string {
	if e.Code != nil {
		return "WebSocketCloseError"
	}
	return "Error"
}

type CodexStreamError struct {
	API       *CodexAPIError
	Protocol  *CodexProtocolError
	Transport *WebSocketTransportError
	Aborted   bool
}
type MappedCodexEvent struct {
	Event map[string]any
	Done  bool
}

func IsStaleCodexContinuationError(err CodexStreamError) bool {
	return err.API != nil && err.API.Code != nil && strings.EqualFold(*err.API.Code, "previous_response_not_found")
}
func MapCodexEvent(event map[string]any) (MappedCodexEvent, *CodexStreamError) {
	typ, _ := event["type"].(string)
	if typ == "error" {
		code, _ := event["code"].(string)
		message, _ := event["message"].(string)
		var codePtr *string
		if code != "" {
			codePtr = &code
		}
		statusRaw, _ := event["status_code"].(float64)
		var status *uint16
		if statusRaw > 0 {
			v := uint16(statusRaw)
			status = &v
		}
		if message == "" {
			message = code
		}
		api := CodexAPIError{Message: "Codex error: " + message, Code: codePtr, Status: status}
		return MappedCodexEvent{}, &CodexStreamError{API: &api}
	}
	if typ == "response.failed" {
		api := CodexAPIError{Message: "Codex response failed"}
		if resp, ok := event["response"].(map[string]any); ok {
			if er, ok := resp["error"].(map[string]any); ok {
				if m, ok := er["message"].(string); ok {
					api.Message = m
				}
				if c, ok := er["code"].(string); ok {
					api.Code = &c
				}
			}
		}
		return MappedCodexEvent{}, &CodexStreamError{API: &api}
	}
	done := typ == "response.done" || typ == "response.completed" || typ == "response.incomplete"
	if done {
		if resp, ok := event["response"].(map[string]any); ok {
			if st, ok := resp["status"].(string); ok {
				switch st {
				case "completed", "incomplete", "failed", "cancelled", "queued", "in_progress":
				default:
					resp["status"] = nil
				}
			}
		}
		event["type"] = "response.completed"
	}
	return MappedCodexEvent{Event: event, Done: done}, nil
}
func GetCodexServiceTierCostMultiplier(modelID string, tier *string) float64 {
	if tier == nil {
		return 1
	}
	switch *tier {
	case "flex":
		return .5
	case "priority":
		if strings.HasPrefix(modelID, "gpt-5.5") {
			return 2.5
		}
		return 2
	}
	return 1
}
func ResolveCodexServiceTier(response, request *string) *string {
	if response != nil && *response == "default" && request != nil && (*request == "flex" || *request == "priority") {
		return request
	}
	if response != nil {
		return response
	}
	return request
}
func ParseCodexErrorEvent(raw json.RawMessage) (MappedCodexEvent, *CodexStreamError) {
	var event map[string]any
	if json.Unmarshal(raw, &event) != nil {
		return MappedCodexEvent{Event: map[string]any{}}, nil
	}
	return MapCodexEvent(event)
}
