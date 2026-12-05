package daemon

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRPCLiveSessionStatsInMemorySession(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	var user types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"user","content":"hello"}`), &user); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(user); err != nil {
		t.Fatal(err)
	}
	var assistant types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}]}`), &assistant); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(assistant); err != nil {
		t.Fatal(err)
	}
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"hello"}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}]}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"call-1","content":"ok"}`),
	}
	stats := rpcLiveSessionStats(manager, messages, 100)
	if stats["sessionFile"] != nil {
		t.Fatalf("in-memory session file should be null, got %#v", stats["sessionFile"])
	}
	if stats["sessionId"] != manager.GetSessionID() {
		t.Fatalf("session ID mismatch: %#v", stats["sessionId"])
	}
	for key, want := range map[string]uint64{"userMessages": 1, "assistantMessages": 1, "toolCalls": 1, "toolResults": 1, "totalMessages": 2} {
		if got := stats[key]; got != want {
			t.Errorf("%s = %#v, want %d", key, got, want)
		}
	}
	contextUsage, ok := stats["contextUsage"].(map[string]any)
	if !ok {
		t.Fatalf("context usage missing: %#v", stats["contextUsage"])
	}
	if contextUsage["contextWindow"] != uint64(100) {
		t.Fatalf("context window mismatch: %#v", contextUsage)
	}
}
