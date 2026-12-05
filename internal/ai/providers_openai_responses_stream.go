package ai

import (
	"encoding/json"
	"fmt"
	"strconv"
)

type ResponsesStreamEvent struct {
	Type         string         `json:"type"`
	OutputIndex  *int           `json:"output_index,omitempty"`
	ContentIndex *int           `json:"content_index,omitempty"`
	Delta        string         `json:"delta,omitempty"`
	Item         map[string]any `json:"item,omitempty"`
	Response     map[string]any `json:"response,omitempty"`
}

type ResponsesStreamState struct {
	ResponseID    string
	Events        []map[string]any
	OutputItems   map[int]map[string]any
	Content       []map[string]any
	Terminal      bool
	Failure       string
	ErrorCode     string
	StopReason    string
	Usage         map[string]any
	outputContent map[int]int
	arguments     map[int]string
}

func NewResponsesStreamState() *ResponsesStreamState {
	return &ResponsesStreamState{OutputItems: map[int]map[string]any{}, outputContent: map[int]int{}, arguments: map[int]string{}}
}

// HandleResponsesEvent applies one Responses API event while retaining the provider's
// canonical output items for replay and the assembled content for callers.
func (s *ResponsesStreamState) HandleResponsesEvent(event map[string]any) error {
	typ, _ := event["type"].(string)
	if typ == "" {
		return fmt.Errorf("Responses event is missing type")
	}
	s.Events = append(s.Events, event)
	idx, hasIndex := responsesIndex(event["output_index"])
	if hasIndex {
		item, ok := event["item"].(map[string]any)
		if ok {
			s.OutputItems[idx] = item
		}
	}
	switch typ {
	case "response.created":
		if resp, ok := event["response"].(map[string]any); ok {
			s.ResponseID, _ = resp["id"].(string)
		}
	case "response.output_item.added":
		item, _ := event["item"].(map[string]any)
		if hasIndex && item != nil {
			s.outputContent[idx] = len(s.Content)
			s.Content = append(s.Content, map[string]any{"type": item["type"], "text": "", "item": item})
			if args, ok := item["arguments"].(string); ok {
				s.arguments[idx] = args
			}
		}
	case "response.reasoning_summary_part.added":
		if slot := s.slot(idx, hasIndex); slot != nil {
			appendArray(slot["item"].(map[string]any), "summary", event["part"])
		}
	case "response.content_part.added":
		if slot := s.slot(idx, hasIndex); slot != nil {
			part, _ := event["part"].(map[string]any)
			if part["type"] == "output_text" || part["type"] == "refusal" {
				appendArray(slot["item"].(map[string]any), "content", part)
			}
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.output_text.delta", "response.refusal.delta":
		delta, _ := event["delta"].(string)
		if slot := s.slot(idx, hasIndex); slot != nil {
			field := "text"
			kind, _ := slot["type"].(string)
			if typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta" {
				field = "thinking"
			}
			if kind == "message" {
				appendPartText(slot["item"].(map[string]any), "content", typ, delta)
			}
			slot[field] = responsesStringValue(slot[field]) + delta
		}
	case "response.function_call_arguments.delta":
		if hasIndex {
			d, _ := event["delta"].(string)
			s.arguments[idx] += d
		}
	case "response.function_call_arguments.done":
		if hasIndex {
			if a, ok := event["arguments"].(string); ok {
				s.arguments[idx] = a
			}
		}
	case "response.output_item.done":
		if hasIndex {
			if item, ok := event["item"].(map[string]any); ok {
				s.OutputItems[idx] = item
				if contentIndex, ok := s.outputContent[idx]; ok && contentIndex < len(s.Content) {
					s.Content[contentIndex]["item"] = item
				}
				if item["type"] == "function_call" {
					s.arguments[idx] = responsesStringValue(item["arguments"])
				}
			}
		}
	case "response.completed", "response.done", "response.incomplete":
		s.Terminal = true
		resp, _ := event["response"].(map[string]any)
		if id, ok := resp["id"].(string); ok {
			s.ResponseID = id
		}
		s.StopReason = responsesStopReason(resp["status"])
		if usage, ok := resp["usage"].(map[string]any); ok {
			s.Usage = usage
		}
		if output, ok := resp["output"].([]any); ok {
			for i, raw := range output {
				if item, ok := raw.(map[string]any); ok {
					s.OutputItems[i] = item
				}
			}
		}
	case "response.failed", "error":
		s.Terminal = true
		s.Failure = responsesFailureMessage(event)
		if code, ok := event["code"].(string); ok && code != "" {
			s.ErrorCode = code
		}
		if response, ok := event["response"].(map[string]any); ok {
			if failure, ok := response["error"].(map[string]any); ok {
				if code, ok := failure["code"].(string); ok {
					s.ErrorCode = code
				}
			}
			if details, ok := response["incomplete_details"].(map[string]any); ok {
				if reason, ok := details["reason"].(string); ok && s.ErrorCode == "" {
					s.ErrorCode = reason
				}
			}
		}
	}
	return nil
}
func (s *ResponsesStreamState) slot(idx int, has bool) map[string]any {
	if has {
		if ci, ok := s.outputContent[idx]; ok && ci < len(s.Content) {
			return s.Content[ci]
		}
	}
	return nil
}
func responsesIndex(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, e := strconv.Atoi(string(n))
		return i, e == nil
	}
	return 0, false
}
func appendArray(m map[string]any, key string, value any) {
	a, _ := m[key].([]any)
	m[key] = append(a, value)
}
func appendPartText(item map[string]any, key, typ, delta string) {
	parts, _ := item[key].([]any)
	if len(parts) == 0 {
		return
	}
	p, _ := parts[len(parts)-1].(map[string]any)
	expected, field := "output_text", "text"
	if typ == "response.refusal.delta" {
		expected, field = "refusal", "refusal"
	}
	if p["type"] == expected {
		p[field] = responsesStringValue(p[field]) + delta
	}
}
func responsesStringValue(v any) string { s, _ := v.(string); return s }
func responsesStopReason(v any) string {
	switch v {
	case "incomplete":
		return "length"
	case "completed", "in_progress", "queued", nil:
		return "stop"
	default:
		return "error"
	}
}
func responsesFailureMessage(event map[string]any) string {
	typ, _ := event["type"].(string)
	if typ == "error" {
		code, _ := event["code"].(string)
		message, _ := event["message"].(string)
		return fmt.Sprintf("Error Code %s: %s", code, message)
	}
	if resp, ok := event["response"].(map[string]any); ok {
		if errObj, ok := resp["error"].(map[string]any); ok {
			code := responsesStringValue(errObj["code"])
			message := responsesStringValue(errObj["message"])
			return fmt.Sprintf("%s: %s", defaultString(code, "unknown"), defaultString(message, "no message"))
		}
		if details, ok := resp["incomplete_details"].(map[string]any); ok {
			if reason, ok := details["reason"].(string); ok {
				return "incomplete: " + reason
			}
		}
	}
	if errObj, ok := event["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok && msg != "" {
			return msg
		}
	}
	if msg, ok := event["message"].(string); ok && msg != "" {
		return msg
	}
	return "Unknown error (no error details in response)"
}
func defaultString(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

// Finish enforces the xAI Responses protocol requirement for a terminal response event.
func (s *ResponsesStreamState) Finish(provider string) error {
	if provider == "xai" && !s.Terminal {
		return fmt.Errorf("xAI Responses stream ended before a terminal response event")
	}
	return nil
}

func (s *ResponsesStreamState) ConsumeJSON(data []byte) error {
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		return fmt.Errorf("invalid Responses event: %w", err)
	}
	return s.HandleResponsesEvent(event)
}
