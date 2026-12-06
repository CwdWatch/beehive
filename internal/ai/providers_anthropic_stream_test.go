package ai

import (
	"encoding/json"
	"testing"
)

func TestAnthropicUsageDeltaIgnoresInvalidCounters(t *testing.T) {
	var event map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"type":"message_delta","usage":{"input_tokens":null,"output_tokens":4,"cache_read_input_tokens":-1,"cache_creation_input_tokens":"9"}}`), &event); err != nil {
		t.Fatal(err)
	}
	out := AssistantMessage{Usage: Usage{Input: 10, Output: 2, CacheRead: 3, CacheWrite: 5, TotalTokens: 20}}
	writer, _ := CreateAssistantMessageEventStream()
	var start, stop bool
	if !handleAnthropicEvent(event, &out, &anthropicBlockState{}, writer, false, &Context{}, &Model{}, nil, &start, &stop) {
		t.Fatal("event failed")
	}
	want := Usage{Input: 10, Output: 4, CacheRead: 3, CacheWrite: 5, TotalTokens: 22}
	if out.Usage != want {
		t.Fatalf("usage = %+v, want %+v", out.Usage, want)
	}
}

func TestParseAnthropicPartialJSON(t *testing.T) {
	for _, raw := range []string{`{"nested":[1,2`, `{"text":"unfinished`, `{"value":1,`} {
		got, ok := parseAnthropicPartialJSON(raw)
		if !ok || !json.Valid(got) {
			t.Fatalf("parseAnthropicPartialJSON(%q) = %q, %v", raw, got, ok)
		}
	}
	if _, ok := parseAnthropicPartialJSON(`{"nested":[}`); ok {
		t.Fatal("accepted mismatched JSON delimiters")
	}
}
