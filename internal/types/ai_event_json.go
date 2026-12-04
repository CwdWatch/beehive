package types

import (
	"encoding/json"
	"fmt"
	"strings"
)

var assistantEventOrder = map[string][]string{"start": {"type", "partial"}, "text_start": {"type", "contentIndex", "partial"}, "text_delta": {"type", "contentIndex", "delta", "partial"}, "text_end": {"type", "contentIndex", "content", "partial"}, "thinking_start": {"type", "contentIndex", "partial"}, "thinking_delta": {"type", "contentIndex", "delta", "partial"}, "thinking_end": {"type", "contentIndex", "content", "partial"}, "toolcall_start": {"type", "contentIndex", "partial"}, "toolcall_delta": {"type", "contentIndex", "delta", "partial"}, "toolcall_end": {"type", "contentIndex", "toolCall", "partial"}, "done": {"type", "reason", "message"}, "error": {"type", "reason", "error"}}

func (e *AssistantMessageEvent) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if m == nil {
		return fmt.Errorf("assistant event must be object")
	}
	if err := json.Unmarshal(m["type"], &e.Type); err != nil {
		return err
	}
	order, ok := assistantEventOrder[e.Type]
	if !ok {
		return fmt.Errorf("unknown assistant event type %q", e.Type)
	}
	required := map[string]bool{}
	for _, k := range order {
		if k != "type" {
			required[k] = true
		}
	}
	for k := range required {
		if len(m[k]) == 0 || string(m[k]) == "null" {
			return fmt.Errorf("assistant %s event missing %s", e.Type, k)
		}
	}
	if _, ok := required["contentIndex"]; ok {
		var n uint64
		if json.Unmarshal(m["contentIndex"], &n) != nil {
			return fmt.Errorf("invalid contentIndex")
		}
	}
	for _, k := range []string{"delta", "content", "reason"} {
		if _, ok := required[k]; ok {
			var s string
			if json.Unmarshal(m[k], &s) != nil {
				return fmt.Errorf("invalid %s field", k)
			}
			if k == "reason" && e.Type == "done" && s != "stop" && s != "length" && s != "toolUse" {
				return fmt.Errorf("invalid done reason")
			}
			if k == "reason" && e.Type == "error" && s != "aborted" && s != "error" {
				return fmt.Errorf("invalid error reason")
			}
		}
	}
	if e.Type == "toolcall_end" {
		var tc ToolCall
		if json.Unmarshal(m["toolCall"], &tc) != nil {
			return fmt.Errorf("invalid toolCall")
		}
	}
	for _, k := range []string{"partial", "message", "error"} {
		if _, ok := required[k]; ok {
			var v map[string]json.RawMessage
			if json.Unmarshal(m[k], &v) != nil || v == nil {
				return fmt.Errorf("invalid %s object", k)
			}
			if !validAssistantMessageShape(v) {
				return fmt.Errorf("invalid assistant message in %s", k)
			}
		}
	}
	e.Raw = reorderJSON(b, order)
	return nil
}
func (e AssistantMessageEvent) MarshalJSON() ([]byte, error) {
	if len(e.Raw) > 0 {
		if order, ok := assistantEventOrder[e.Type]; ok {
			return reorderJSON(e.Raw, order), nil
		}
		return nil, fmt.Errorf("unknown assistant event type %q", e.Type)
	}
	return nil, fmt.Errorf("assistant event has no raw JSON")
}
func AssistantEventType(v string) bool { _, ok := assistantEventOrder[strings.ToLower(v)]; return ok }

func validAssistantMessageShape(m map[string]json.RawMessage) bool {
	for _, k := range []string{"api", "provider", "model", "stopReason"} {
		var s string
		if json.Unmarshal(m[k], &s) != nil {
			return false
		}
	}
	var content []json.RawMessage
	if json.Unmarshal(m["content"], &content) != nil {
		return false
	}
	var usage Usage
	if json.Unmarshal(m["usage"], &usage) != nil {
		return false
	}
	var ts uint64
	if json.Unmarshal(m["timestamp"], &ts) != nil {
		return false
	}
	for _, raw := range content {
		var block AssistantContentBlock
		if json.Unmarshal(raw, &block) != nil {
			return false
		}
	}
	return true
}
