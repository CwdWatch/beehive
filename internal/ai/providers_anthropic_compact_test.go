package ai

import (
	"encoding/json"
	"testing"
)

func TestParseAnthropicCompactionReply(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"compaction","content":"summary","signature":"sig"}],"stop_reason":"compaction","usage":{"iterations":[{"input_tokens":144,"output_tokens":276}]}}`)
	id := "req"
	got, err := parseAnthropicCompactionReply(raw, &id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary == nil || *got.Summary != "summary" || got.Input != 144 || got.Output != 276 || string(got.Payload) != `{"type":"compaction","content":"summary","signature":"sig"}` {
		t.Fatalf("%+v", got)
	}
}

func TestParseAnthropicCompactionReplyAggregatesIterationsAndOmitsBlankSummary(t *testing.T) {
	raw := json.RawMessage(`{"content":[{"type":"compaction","content":"  ","signature":"sig"}],"stop_reason":"compaction","usage":{"iterations":[{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":3,"cache_creation_input_tokens":4},{"input_tokens":5,"output_tokens":6,"cache_read_input_tokens":7,"cache_creation_input_tokens":8}]}}`)
	got, err := parseAnthropicCompactionReply(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := AnthropicCompactionReply{Payload: json.RawMessage(`{"type":"compaction","content":"  ","signature":"sig"}`), Input: 15, Output: 26, CacheRead: 10, CacheWrite: 12}
	if got.Summary != nil || got.Input != want.Input || got.Output != want.Output || got.CacheRead != want.CacheRead || got.CacheWrite != want.CacheWrite || string(got.Payload) != string(want.Payload) || got.RequestID != nil {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
func TestParseAnthropicCompactionReplyRequiresTerminalBlock(t *testing.T) {
	_, err := parseAnthropicCompactionReply(json.RawMessage(`{"content":[],"stop_reason":"max_tokens"}`), nil)
	if err == nil || err.Error() != "Anthropic returned no compaction block (stop_reason: max_tokens)" {
		t.Fatalf("%v", err)
	}
}
