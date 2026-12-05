package ai

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type CompletionToolCall struct{ ID, Type, Name, Arguments string }
type OpenAICompletionStreamState struct {
	Text, Thinking                         string
	Tools                                  map[int]*CompletionToolCall
	ContentOrder                           []string
	FinishReason                           string
	SawFinishReason, SawDoneMarker         bool
	Usage                                  map[string]any
	ResponseID, ResponseModel, ServiceTier string
	ReasoningDetails map[uint64]map[string]any
	NextReasoningDetailIndex uint64
}

func NewOpenAICompletionStreamState() *OpenAICompletionStreamState {
	return &OpenAICompletionStreamState{Tools: map[int]*CompletionToolCall{}, Usage: map[string]any{}}
}
func (s *OpenAICompletionStreamState) HandleChunk(raw json.RawMessage) ([]map[string]any, error) {
	var chunk map[string]any
	if err := json.Unmarshal(raw, &chunk); err != nil {
		return nil, fmt.Errorf("invalid OpenAI completion chunk: %w", err)
	}
	if id, ok := chunk["id"].(string); ok && s.ResponseID == "" {
		s.ResponseID = id
	}
	if model, ok := chunk["model"].(string); ok && model != "" && s.ResponseModel == "" {
		s.ResponseModel = model
	}
	if tier, ok := chunk["service_tier"].(string); ok {
		s.ServiceTier = tier
	}
	if usage, ok := chunk["usage"].(map[string]any); ok {
		s.Usage = usage
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return nil, nil
	}
	choice, _ := choices[0].(map[string]any)
	if _, ok := chunk["usage"].(map[string]any); !ok {
		if usage, ok := choice["usage"].(map[string]any); ok {
			s.Usage = usage
		}
	}
	delta, _ := choice["delta"].(map[string]any)
	out := []map[string]any{}
	if content, ok := delta["content"].(string); ok && content != "" {
		s.ContentOrder = append(s.ContentOrder, "text")
		s.Text += content
		out = append(out, map[string]any{"type": "text_delta", "text": content})
	}
	for _, field := range []string{"reasoning_content", "reasoning", "reasoning_text"} {
		if text, ok := delta[field].(string); ok && text != "" {
			s.ContentOrder = append(s.ContentOrder, "thinking")
			s.Thinking += text
			out = append(out, map[string]any{"type": "thinking_delta", "text": text})
			break
		}
	}
	if calls, ok := delta["tool_calls"].([]any); ok {
		for _, v := range calls {
			call, _ := v.(map[string]any)
			idx, _ := call["index"].(float64)
			index := int(idx)
			state := s.Tools[index]
			s.ContentOrder = append(s.ContentOrder, "tool_call")
			if state == nil {
				state = &CompletionToolCall{Type: "function"}
				s.Tools[index] = state
			}
			if id, ok := call["id"].(string); ok && state.ID == "" {
				state.ID = id
			}
			fn, _ := call["function"].(map[string]any)
			if name, ok := fn["name"].(string); ok && state.Name == "" {
				state.Name = name
			}
			if args, ok := fn["arguments"].(string); ok {
				state.Arguments += args
			}
			out = append(out, map[string]any{"type": "tool_call_delta", "index": index, "id": state.ID, "name": state.Name, "arguments": state.Arguments})
		}
	}
	if reason, ok := choice["finish_reason"].(string); ok {
		s.FinishReason = reason
		s.SawFinishReason = true
		stop, errMessage := MapCompletionsStopReason(reason)
		out = append(out, map[string]any{"type": "finish", "reason": string(stop), "rawReason": reason, "error": errMessage})
	}
	return out, nil
}
func (s *OpenAICompletionStreamState) MarkDone()     { s.SawDoneMarker = true }
func (s *OpenAICompletionStreamState) Dropped() bool { return !s.SawFinishReason && !s.SawDoneMarker }
func (s *OpenAICompletionStreamState) ToolCalls() []CompletionToolCall {
	indices := make([]int, 0, len(s.Tools))
	for index := range s.Tools {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	out := make([]CompletionToolCall, 0, len(indices))
	for _, index := range indices {
		if call := s.Tools[index]; call != nil {
			copy := *call
			copy.Arguments = strings.TrimSpace(copy.Arguments)
			out = append(out, copy)
		}
	}
	return out
}

// HandleSSE consumes one decoded server-sent event. It recognizes the protocol
// terminal marker and delegates JSON chunks to HandleChunk; comments and
// malformed partial frames do not produce deltas.
func (s *OpenAICompletionStreamState) HandleSSE(event ServerSentEvent) ([]map[string]any, error) {
	if strings.TrimSpace(event.Data) == "[DONE]" {
		s.MarkDone()
		return nil, nil
	}
	data := strings.TrimSpace(event.Data)
	if data == "" || !json.Valid([]byte(data)) {
		return nil, nil
	}
	return s.HandleChunk(json.RawMessage(data))
}
