package ai

import (
	"encoding/json"
	"testing"
)

func TestCompletionStreamDropRequiresFinishOrDone(t *testing.T) {
	s := NewOpenAICompletionStreamState()
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{"content":"partial"},"finish_reason":null}]}`)); err != nil {
		t.Fatal(err)
	}
	if !s.Dropped() {
		t.Fatal("unfinished SSE body must be classified as dropped")
	}
	if _, err := s.HandleChunk(json.RawMessage(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`)); err != nil {
		t.Fatal(err)
	}
	if s.Dropped() {
		t.Fatal("finish reason prevents drop classification")
	}
}
