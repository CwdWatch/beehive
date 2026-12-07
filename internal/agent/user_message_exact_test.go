package agent

import (
	"encoding/json"
	"testing"
)

func TestUserMessageIgnoresMismatchedContentAndTimestampKeys(t *testing.T) {
	var message AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"user","Content":"wrong","Timestamp":42}`), &message); err != nil {
		t.Fatal(err)
	}
	if message.User == nil || message.User.Content != "" || message.Timestamp != 0 {
		t.Fatalf("user = %#v, timestamp = %d; want empty content and zero timestamp", message.User, message.Timestamp)
	}
	if err := json.Unmarshal([]byte(`{"role":"user","content":"right","Content":"wrong","timestamp":7,"Timestamp":42}`), &message); err != nil {
		t.Fatal(err)
	}
	if message.User == nil || message.User.Content != "right" || message.Timestamp != 7 {
		t.Fatalf("user = %#v, timestamp = %d; want exact-key content and timestamp", message.User, message.Timestamp)
	}
}
