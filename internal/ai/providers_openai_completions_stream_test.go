package ai

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompletionStreamDropRequiresFinishOrDone(t *testing.T) {
	s := NewOpenAICompletionStreamState()
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{"content":"partial"},"finish_reason":null}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := OpenAICompletionStreamDropError(s); err == nil || err.Info.Kind != StreamFailureStreamDrop || !strings.Contains(err.Error(), "text block") {
		t.Fatalf("expected retryable text-block drop, got %#v", err)
	}
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := OpenAICompletionStreamDropError(s); err != nil {
		t.Fatalf("finish reason prevents drop classification: %v", err)
	}
}

func TestCompletionStreamDropClassificationByLastOpenBlock(t *testing.T) {
	cases := []struct{ name, chunk, detail string }{
		{"empty", `{}`, "before any response content"},
		{"thinking", `{"choices":[{"delta":{"reasoning_content":"partial"}}]}`, "inside a thinking block"},
		{"tool", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]}}]}`, "inside a tool-call block"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := NewOpenAICompletionStreamState()
			if _, err := s.HandleChunk(json.RawMessage(tc.chunk)); err != nil {
				t.Fatal(err)
			}
			err := OpenAICompletionStreamDropError(s)
			if err == nil || err.Info.Kind != StreamFailureStreamDrop || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("expected %q drop, got %#v", tc.detail, err)
			}
		})
	}
	s := NewOpenAICompletionStreamState()
	s.MarkDone()
	if err := OpenAICompletionStreamDropError(s); err != nil {
		t.Fatalf("[DONE] prevents drop: %v", err)
	}
}
