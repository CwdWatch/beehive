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
