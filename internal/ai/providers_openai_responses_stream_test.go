package ai

import "testing"

func TestResponsesStreamStateReconstructsOutputItemsAndArguments(t *testing.T) {
	s := NewResponsesStreamState()
	events := []map[string]any{
		{"type": "response.output_item.added", "output_index": float64(0), "item": map[string]any{"id": "msg_1", "type": "message", "content": []any{map[string]any{"type": "output_text", "text": ""}}}},
		{"type": "response.output_text.delta", "output_index": float64(0), "delta": "hello"},
		{"type": "response.output_item.added", "output_index": float64(1), "item": map[string]any{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": ""}},
		{"type": "response.function_call_arguments.delta", "output_index": float64(1), "delta": "{\"q\":\"x\"}"},
		{"type": "response.output_item.done", "output_index": float64(1), "item": map[string]any{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": ""}},
	}
	for _, event := range events {
		if err := s.HandleResponsesEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.Content[0]["text"]; got != "hello" {
		t.Fatalf("text = %#v", got)
	}
	if got := s.arguments[1]; got != "{\"q\":\"x\"}" {
		t.Fatalf("arguments = %q", got)
	}
	if got := s.OutputItems[1]["type"]; got != "function_call" {
		t.Fatalf("output item type = %#v", got)
	}
}

func TestResponsesStreamStateTerminalUsageAndFailure(t *testing.T) {
	s := NewResponsesStreamState()
	if err := s.HandleResponsesEvent(map[string]any{"type": "response.incomplete", "response": map[string]any{"id": "resp_1", "status": "incomplete", "usage": map[string]any{"input_tokens": 9}}}); err != nil {
		t.Fatal(err)
	}
	if !s.Terminal || s.ResponseID != "resp_1" || s.StopReason != "length" || s.Usage["input_tokens"] != 9.0 {
		t.Fatalf("state = %#v", s)
	}
	failed := NewResponsesStreamState()
	if err := failed.HandleResponsesEvent(map[string]any{"type": "response.failed", "response": map[string]any{"error": map[string]any{"message": "quota exceeded"}}}); err != nil {
		t.Fatal(err)
	}
	if !failed.Terminal || failed.Failure != "unknown: quota exceeded" {
		t.Fatalf("failure state = %#v", failed)
	}
}
