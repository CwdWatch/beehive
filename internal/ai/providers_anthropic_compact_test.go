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
func TestParseAnthropicCompactionReplyRequiresTerminalBlock(t *testing.T) {
	_, err := parseAnthropicCompactionReply(json.RawMessage(`{"content":[],"stop_reason":"max_tokens"}`), nil)
	if err == nil || err.Error() != "Anthropic returned no compaction block (stop_reason: max_tokens)" {
		t.Fatalf("%v", err)
	}
}
