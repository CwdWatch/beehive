package agent

import (
	"encoding/json"
	"testing"
)

func TestAssistantMessageContentAndTimestampRequireExactKeys(t *testing.T) {
	var message AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","Content":[],"Timestamp":42}`), &message); err == nil {
		t.Fatal("missing exact content must be rejected")
	}
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[],"Content":"ignored","timestamp":7,"Timestamp":"ignored"}`), &message); err != nil {
		t.Fatal(err)
	}
	if message.Assistant == nil || message.Assistant.Content == nil || message.Timestamp != 7 || message.Assistant.Timestamp != 7 {
		t.Fatalf("assistant = %#v, timestamp = %d", message.Assistant, message.Timestamp)
	}
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[],"Timestamp":42}`), &message); err != nil {
		t.Fatal(err)
	}
	if message.Timestamp != 0 || message.Assistant.Timestamp != 0 {
		t.Fatalf("timestamp = %d, assistant timestamp = %d; want zero", message.Timestamp, message.Assistant.Timestamp)
	}
}

func TestAssistantContentMarshalRustFieldOrder(t *testing.T) {
	signature := "sig"
	redacted := false
	tests := []struct {
		name    string
		content AssistantContent
		want    string
	}{
		{"text", AssistantContent{Text: &TextContent{Text: "hello", TextSignature: &signature}}, `{"type":"text","text":"hello","textSignature":"sig"}`},
		{"thinking", AssistantContent{Thinking: &ThinkingContent{Thinking: "hmm", ThinkingSignature: &signature, Redacted: &redacted}}, `{"type":"thinking","thinking":"hmm","thinkingSignature":"sig","redacted":false}`},
		{"tool call", AssistantContent{ToolCall: &ToolCall{ID: "id", Name: "tool", Arguments: json.RawMessage(`{"x":1}`), ThoughtSignature: &signature}}, `{"type":"toolCall","id":"id","name":"tool","arguments":{"x":1},"thoughtSignature":"sig"}`},
		{"empty arguments", AssistantContent{Type: "toolCall", ToolCall: &ToolCall{ID: "id", Name: "tool"}}, `{"type":"toolCall","id":"id","name":"tool","arguments":{}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.content)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}
