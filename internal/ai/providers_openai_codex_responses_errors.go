package ai

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	shared "github.com/csmoke66/beehive/internal/types"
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
		var nested map[string]any
		if value, ok := event["error"].(map[string]any); ok {
			nested = value
		}
		if code == "" && nested != nil {
			code, _ = nested["code"].(string)
			if code == "" {
				code, _ = nested["type"].(string)
			}
		}
		if message == "" && nested != nil {
			message, _ = nested["message"].(string)
		}
		var codePtr *string
		if code != "" {
			codePtr = &code
		}
		var status *uint16
		switch n := event["status_code"].(type) {
		case json.Number:
			if value, err := strconv.ParseUint(string(n), 10, 64); err == nil {
				v := uint16(value)
				status = &v
			}
		case float64:
			if n > 0 {
				v := uint16(n)
				status = &v
			}
		}
		friendly := "Codex error: " + message
		if message == "" {
			if code != "" {
				friendly = "Codex error: " + code
			} else {
				raw, _ := json.Marshal(event)
				friendly = "Codex error: " + string(raw)
			}
		}
		var retry *uint64
		if nested != nil {
			c, _ := nested["code"].(string)
			if c == "" {
				c, _ = nested["type"].(string)
			}
			plan, _ := nested["plan_type"].(string)
			var resets *int64
			switch n := nested["resets_at"].(type) {
			case json.Number:
				if v, err := n.Int64(); err == nil {
					resets = &v
				}
			case float64:
				v := int64(n)
				resets = &v
			}
			var usage bool
			friendly, retry, usage = CodexUsageLimitMessage(c, plan, resets, status, time.Now().UnixMilli())
			if !usage {
				friendly = "Codex error: " + message
				if message == "" {
					if code != "" {
						friendly = "Codex error: " + code
					} else {
						raw, _ := json.Marshal(event)
						friendly = "Codex error: " + string(raw)
					}
				}
			}
		}
		api := CodexAPIError{Message: friendly, Code: codePtr, Status: status, RetryAfterMS: retry}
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
			status, exists := resp["status"]
			if exists {
				st, ok := status.(string)
				if !ok {
					resp["status"] = nil
				} else {
					switch st {
					case "completed", "incomplete", "failed", "cancelled", "queued", "in_progress":
					default:
						resp["status"] = nil
					}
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

// CodexApiError keeps the Rust provider's plain-name spelling for shared callers.
type CodexApiError = CodexAPIError

func (e CodexStreamError) Error() string {
	if e.API != nil {
		return e.API.Message
	}
	if e.Protocol != nil {
		return e.Protocol.Message
	}
	if e.Transport != nil {
		return e.Transport.Message
	}
	return "Request was aborted"
}
func (e CodexStreamError) IsNonTransportError() bool { return e.API != nil || e.Protocol != nil }
func CodexUsageLimitMessage(code, plan string, resetsAt *int64, status *uint16, nowMS int64) (string, *uint64, bool) {
	matched := strings.Contains(code, "usage_limit_reached") || strings.Contains(code, "usage_not_included") || strings.Contains(code, "rate_limit_exceeded") || (status != nil && *status == 429)
	if !matched {
		return "", nil, false
	}
	var retry *uint64
	if resetsAt != nil {
		var ms int64
		switch {
		case *resetsAt > math.MaxInt64/1000:
			ms = math.MaxInt64
		case *resetsAt < math.MinInt64/1000:
			ms = math.MinInt64
		default:
			ms = *resetsAt * 1000
		}
		switch {
		case nowMS > 0 && ms < math.MinInt64+nowMS:
			ms = math.MinInt64
		case nowMS < 0 && ms > math.MaxInt64+nowMS:
			ms = math.MaxInt64
		default:
			ms -= nowMS
		}
		if ms < 0 {
			ms = 0
		}
		v := uint64(ms)
		retry = &v
	}
	suffix := ""
	if plan != "" {
		suffix = " (" + plan + " plan)"
	}
	when := ""
	if retry != nil {
		minutes := uint64(math.Round(float64(*retry) / 60000))
		when = fmt.Sprintf(" Try again in ~%d min.", minutes)
	}
	return strings.TrimSpace("You have hit your ChatGPT usage limit" + suffix + "." + when), retry, true
}

func ParseCodexHTTPError(status uint16, body string, retryAfterHeader string, nowMS int64) CodexApiError {
	message := http.StatusText(int(status))
	if message == "" {
		message = "Request failed"
	}
	if body != "" {
		message = body
	}
	var code *string
	retry := ParseRetryAfterMilliseconds(retryAfterHeader, nowMS)
	var root map[string]any
	if json.Unmarshal([]byte(body), &root) == nil {
		if nested, ok := root["error"].(map[string]any); ok {
			c, _ := nested["code"].(string)
			if c == "" {
				c, _ = nested["type"].(string)
			}
			if c != "" {
				code = &c
			}
			m, _ := nested["message"].(string)
			plan, _ := nested["plan_type"].(string)
			var resets *int64
			if n, ok := nested["resets_at"].(float64); ok {
				v := int64(n)
				resets = &v
			}
			friendly, bodyRetry, usage := CodexUsageLimitMessage(c, plan, resets, &status, nowMS)
			if usage {
				message = friendly
				if bodyRetry != nil && (retry == nil || *bodyRetry > *retry) {
					retry = bodyRetry
				}
			} else if m != "" {
				message = m
			}
		}
	}
	return CodexAPIError{Message: message, Code: code, Status: &status, RetryAfterMS: retry}
}

func ApplyCodexServiceTierPricing(usage *Usage, serviceTier *string, modelID string) {
	multiplier := GetCodexServiceTierCostMultiplier(modelID, serviceTier)
	if multiplier == 1 {
		return
	}
	usage.Cost.Input *= shared.JsNumber(multiplier)
	usage.Cost.Output *= shared.JsNumber(multiplier)
	usage.Cost.CacheRead *= shared.JsNumber(multiplier)
	usage.Cost.CacheWrite *= shared.JsNumber(multiplier)
	usage.Cost.Total = usage.Cost.Input + usage.Cost.Output + usage.Cost.CacheRead + usage.Cost.CacheWrite
}
func CodexTransportFailureDetails(configured string, eventsEmitted bool, requestBytes int) map[string]any {
	details := map[string]any{"configuredTransport": configured, "eventsEmitted": eventsEmitted, "phase": "before_message_stream_start", "requestBytes": requestBytes}
	if eventsEmitted {
		details["phase"] = "after_message_stream_start"
	} else {
		details["fallbackTransport"] = "sse"
	}
	return details
}
func AppendCodexTransportFailureDiagnostic(output *AssistantMessage, err WebSocketTransportError, configured string, eventsEmitted bool, requestBytes int) {
	name := err.ErrorName()
	errorInfo := shared.DiagnosticErrorInfo{Name: &name, Message: err.Message}
	if err.Code != nil {
		code := shared.JsNumber(*err.Code)
		errorInfo.Code = &shared.DiagnosticCode{Number: &code}
	}
	diagnostic := shared.AssistantMessageDiagnostic{Type: "provider_transport_failure", Timestamp: uint64(time.Now().UnixMilli()), Error: &errorInfo, Details: shared.NewOrderedObject()}
	for key, value := range CodexTransportFailureDetails(configured, eventsEmitted, requestBytes) {
		raw, _ := json.Marshal(value)
		diagnostic.Details.Set(key, raw)
	}
	output.Diagnostics = append(output.Diagnostics, diagnostic)
}

func ParseRetryAfterMilliseconds(value string, nowMS int64) *uint64 {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
		ms := uint64(seconds * 1000)
		return &ms
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return nil
	}
	delta := date.UnixMilli() - nowMS
	if delta < 0 {
		delta = 0
	}
	ms := uint64(delta)
	return &ms
}
func (e CodexAPIError) Error() string                { return e.Message }
func (e CodexProtocolError) Error() string           { return e.Message }
func (e CodexProtocolError) IntoMessage() string     { return e.Message }
func (e WebSocketTransportError) CloseCode() *uint16 { return e.Code }
