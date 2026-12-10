package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestPersistEventTypedAssistantUsage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("BEEHIVE_CODING_AGENT_DIR", home)
	manager := Persisted("/work", home)
	session := &AgentSession{Session: manager}
	message := agent.AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{
		Content: []agent.AssistantContent{
			{Type: "text", Text: &agent.TextContent{Text: "answer"}},
			{Type: "thinking", Thinking: &agent.ThinkingContent{Thinking: "reason"}},
			{Type: "toolCall", ToolCall: &agent.ToolCall{ID: "call-1", Name: "tool", Arguments: json.RawMessage(`{"x":1}`)}},
		},
		API: "openai-completions", Provider: "openai", Model: "model-a",
		Usage: agent.Usage{Input: 10, Output: 2, CacheRead: 3, CacheWrite: 4, TotalTokens: 19,
			Cost: agent.UsageCost{Input: 0.1, Output: 0.2, CacheRead: 0.3, CacheWrite: 0.4, Total: 1}},
		StopReason: agent.StopReasonStop, Timestamp: 42,
	}}
	persistEvent(session, agent.AgentEvent{Kind: "messageEnd", Message: &message})
	store, err := TranscriptsForHome(home)
	if err != nil {
		t.Fatal(err)
	}
	lines, _, err := store.Lines(context.Background(), manager.SessionFile(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var usages []json.RawMessage
	var contents []json.RawMessage
	for _, line := range lines {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Usage   json.RawMessage `json:"usage"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if row.Type == "message" {
			usages = append(usages, row.Message.Usage)
			contents = append(contents, row.Message.Content)
		}
	}
	wantContent := `[{"type":"text","text":"answer"},{"type":"thinking","thinking":"reason"},{"type":"toolCall","id":"call-1","name":"tool","arguments":{"x":1}}]`
	if len(contents) != 1 || string(contents[0]) != wantContent {
		t.Fatalf("persisted contents = %s, want [%s]", contents, wantContent)
	}
	want := `{"input":10,"output":2,"cacheRead":3,"cacheWrite":4,"totalTokens":19,"cost":{"input":0.1,"output":0.2,"cacheRead":0.3,"cacheWrite":0.4,"total":1}}`
	if len(usages) != 1 || string(usages[0]) != want {
		t.Fatalf("persisted usages = %s, want [%s]", usages, want)
	}
}
