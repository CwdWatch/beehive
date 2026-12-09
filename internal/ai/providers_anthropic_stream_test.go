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

func TestAnthropicUsageStartCacheCreationPricing(t *testing.T) {
	model := Model{Cost: ModelCost{Input: 4, CacheWrite: 5}}
	initial := 5.0
	state := anthropicBlockState{cacheWriteCost: &initial}
	out := AssistantMessage{}
	writer, _ := CreateAssistantMessageEventStream()
	var start, stop bool
	for _, raw := range []string{
		`{"type":"message_start","message":{"usage":{"input_tokens":10,"cache_creation_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":500}}}}`,
		`{"type":"message_delta","usage":{"output_tokens":4}}`,
	} {
		var event map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		handleAnthropicEvent(event, &out, &state, writer, false, &Context{}, &model, &CacheControl{}, &start, &stop)
	}
	if got, want := float64(out.Usage.Cost.CacheWrite), 0.0065; got != want {
		t.Fatalf("cache write cost = %v, want %v", got, want)
	}
}

func TestAnthropicUsageDeltaNullCacheCreationPreservesPricing(t *testing.T) {
	model := Model{Cost: ModelCost{Input: 4, CacheWrite: 5}}
	initial := 5.0
	state := anthropicBlockState{cacheWriteCost: &initial}
	out := AssistantMessage{}
	writer, _ := CreateAssistantMessageEventStream()
	var start, stop bool
	for _, raw := range []string{
		`{"type":"message_delta","usage":{"cache_creation_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":500}}}`,
		`{"type":"message_delta","usage":{"cache_creation":null}}`,
	} {
		var event map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			t.Fatal(err)
		}
		handleAnthropicEvent(event, &out, &state, writer, false, &Context{}, &model, &CacheControl{}, &start, &stop)
	}
	if got, want := float64(out.Usage.Cost.CacheWrite), 0.0065; got != want {
		t.Fatalf("cache write cost = %v, want %v", got, want)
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

// A refusal used to reach the session with no message, shown as "Unknown error" and retried.
func TestAnthropicRefusalCarriesAMessage(t *testing.T) {
	var event map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"type":"message_delta","delta":{"stop_reason":"refusal"},"usage":{"output_tokens":0}}`), &event); err != nil {
		t.Fatal(err)
	}
	out := AssistantMessage{}
	writer, _ := CreateAssistantMessageEventStream()
	var start, stop bool
	handleAnthropicEvent(event, &out, &anthropicBlockState{}, writer, false, &Context{}, &Model{}, nil, &start, &stop)
	if out.ErrorMessage == nil || *out.ErrorMessage != "Model refused to respond (refusal)" {
		t.Fatalf("error message = %v", out.ErrorMessage)
	}
}
