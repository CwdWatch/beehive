package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

func TestRPCUserEntryTextJoinsTextBlocks(t *testing.T) {
	message := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"first"},{"type":"image","data":"ignored","mimeType":"image/png"},{"type":"text","text":"second"}],"timestamp":1}`)
	text, user := rpcUserEntryText(message)
	if !user || text != "first second" {
		t.Fatalf("user entry text = %q, user = %v", text, user)
	}
}

func TestRPCSetSessionNameReleasesHandleOnce(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	instance := agent.NewAgent(agent.AgentOptions{})
	engine := &core.SessionEngine{Session: &core.AgentSession{Agent: instance, Session: manager}}
	writer := NewLineWriter(&bytes.Buffer{})
	defer writer.Close()
	session := NewRPCSession(&RPCEngineHandle{Engine: engine}, nil, writer)
	defer session.FireShutdown()
	response, handled := rpcSessionCommand(context.Background(), &RPCState{Session: session}, RPCCommand{
		Command: "set_session_name", Payload: map[string]any{"name": "renamed"},
	})
	if !handled || response["success"] != true {
		t.Fatalf("rename response = %#v, handled = %v", response, handled)
	}
}

func TestRPCLiveSessionStatsCountsCompactionSpend(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	_, err := manager.AppendCompaction(types.CompactionEntry{Summary: "summary", Usage: &types.Usage{Input: 17, Output: 3, Cost: types.UsageCost{Total: 0.25}}})
	if err != nil {
		t.Fatal(err)
	}
	stats := rpcLiveSessionStats(manager, nil, 0)
	want := map[string]uint64{"input": 17, "output": 3, "cacheRead": 0, "cacheWrite": 0, "total": 20}
	if !reflect.DeepEqual(stats["tokens"], want) || stats["cost"] != 0.25 {
		t.Fatalf("compaction spend = %#v, cost = %#v", stats["tokens"], stats["cost"])
	}
	if _, ok := stats["contextUsage"]; ok {
		t.Fatal("contextUsage must be omitted when the model has no context window")
	}
}

func TestRPCLiveSessionStatsInMemorySession(t *testing.T) {
	manager := core.NewSessionManager(t.TempDir())
	var user types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"user","content":"hello","timestamp":1}`), &user); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(user); err != nil {
		t.Fatal(err)
	}
	var assistant types.AgentMessage
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2}`), &assistant); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AppendMessage(assistant); err != nil {
		t.Fatal(err)
	}
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"hello","timestamp":1}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"toolCall","id":"call-1","name":"echo","arguments":{}}],"api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2}`),
		json.RawMessage(`{"role":"toolResult","toolCallId":"call-1","content":"ok","isError":false,"timestamp":3}`),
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
