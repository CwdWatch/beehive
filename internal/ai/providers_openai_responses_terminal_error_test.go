package ai

import (
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestResponsesFailedErrorDetailsMatchRust(t *testing.T) {
	cases := []struct {
		event map[string]any
		want  string
	}{
		{map[string]any{"type": "response.failed", "response": map[string]any{"error": map[string]any{"code": "", "message": ""}}}, ": "},
		{map[string]any{"type": "response.failed", "response": map[string]any{"error": nil, "incomplete_details": map[string]any{"reason": "rate_limit"}}}, "unknown: no message"},
		{map[string]any{"type": "response.failed", "message": "outside"}, "Unknown error (no error details in response)"},
	}
	for _, tc := range cases {
		writer, _ := CreateAssistantMessageEventStream()
		processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
		err := processor.HandleEvent(tc.event)
		if err == nil || err.Error() != tc.want {
			t.Errorf("event %#v: error = %v, want %q", tc.event, err, tc.want)
		}
	}
}

func TestResponsesTerminalUsagePreservesLargeCounters(t *testing.T) {
	writer, _ := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
	event, err := parseResponsesSSEEvent(`{"type":"response.completed","response":{"status":"failed","usage":{"input_tokens":9007199254740993,"output_tokens":9007199254740995,"total_tokens":18014398509481988,"input_tokens_details":{"cached_tokens":9007199254740991}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := processor.HandleEvent(event); err != nil {
		t.Fatal(err)
	}
	want := types.Usage{Input: 2, Output: 9007199254740995, CacheRead: 9007199254740991, TotalTokens: 18014398509481988}
	if processor.output.Usage != want {
		t.Fatalf("usage = %#v, want %#v", processor.output.Usage, want)
	}
}
