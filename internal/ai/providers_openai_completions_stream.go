package ai

import (
	"encoding/json"
	"fmt"
	"strings"
)

type CompletionToolCall struct{ ID, Type, Name, Arguments string }
type OpenAICompletionStreamState struct {
	Text, Thinking                 string
	Tools                          map[int]*CompletionToolCall
	FinishReason                   string
	SawFinishReason, SawDoneMarker bool
	Usage                          map[string]any
}

func NewOpenAICompletionStreamState() *OpenAICompletionStreamState {
	return &OpenAICompletionStreamState{Tools: map[int]*CompletionToolCall{}, Usage: map[string]any{}}
}
func (s *OpenAICompletionStreamState) HandleChunk(raw json.RawMessage) ([]map[string]any, error) {
	var chunk map[string]any
	if err := json.Unmarshal(raw, &chunk); err != nil {
		return nil, fmt.Errorf("invalid OpenAI completion chunk: %w", err)
	}
	if usage, ok := chunk["usage"].(map[string]any); ok {
		s.Usage = usage
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return nil, nil
	}
	choice, _ := choices[0].(map[string]any)
	delta, _ := choice["delta"].(map[string]any)
	out := []map[string]any{}
	if content, ok := delta["content"].(string); ok && content != "" {
		s.Text += content
		out = append(out, map[string]any{"type": "text_delta", "text": content})
	}
	for _, field := range []string{"reasoning_content", "reasoning", "reasoning_text"} {
		if text, ok := delta[field].(string); ok && text != "" {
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
			if state == nil {
				state = &CompletionToolCall{Type: "function"}
				s.Tools[index] = state
			}
			if id, ok := call["id"].(string); ok {
				state.ID += id
			}
			fn, _ := call["function"].(map[string]any)
			if name, ok := fn["name"].(string); ok {
				state.Name += name
			}
			if args, ok := fn["arguments"].(string); ok {
				state.Arguments += args
			}
			out = append(out, map[string]any{"type": "tool_call_delta", "index": index, "id": state.ID, "name": state.Name, "arguments": state.Arguments})
		}
	}
	if reason, ok := choice["finish_reason"].(string); ok && reason != "" {
		s.FinishReason = reason
		s.SawFinishReason = true
		out = append(out, map[string]any{"type": "finish", "reason": reason})
	}
	return out, nil
}
func (s *OpenAICompletionStreamState) MarkDone()     { s.SawDoneMarker = true }
func (s *OpenAICompletionStreamState) Dropped() bool { return !s.SawFinishReason && !s.SawDoneMarker }
func (s *OpenAICompletionStreamState) ToolCalls() []CompletionToolCall {
	out := make([]CompletionToolCall, 0, len(s.Tools))
	for i := 0; i < len(s.Tools); i++ {
		if call := s.Tools[i]; call != nil {
			call.Arguments = strings.TrimSpace(call.Arguments)
			out = append(out, *call)
		}
	}
	return out
}
