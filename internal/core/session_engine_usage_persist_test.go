package core

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
)

func TestPersistEventTypedAssistantUsage(t *testing.T) {
	manager := Persisted("/work", t.TempDir())
	session := &AgentSession{Session: manager}
	message := agent.AgentMessage{Role: "assistant", Assistant: &agent.AssistantMessage{
		Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: "answer"}}},
		API:     "openai-completions", Provider: "openai", Model: "model-a",
		Usage: agent.Usage{Input: 10, Output: 2, CacheRead: 3, CacheWrite: 4, TotalTokens: 19,
			Cost: agent.UsageCost{Input: 0.1, Output: 0.2, CacheRead: 0.3, CacheWrite: 0.4, Total: 1}},
		StopReason: agent.StopReasonStop, Timestamp: 42,
	}}
	persistEvent(session, agent.AgentEvent{Kind: "messageEnd", Message: &message})
	file, err := os.Open(manager.SessionFile())
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var usages []json.RawMessage
	for scanner.Scan() {
		var row struct {
			Type    string `json:"type"`
			Message struct {
				Usage json.RawMessage `json:"usage"`
			} `json:"message"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if row.Type == "message" {
			usages = append(usages, row.Message.Usage)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	want := `{"input":10,"output":2,"cacheRead":3,"cacheWrite":4,"totalTokens":19,"cost":{"input":0.1,"output":0.2,"cacheRead":0.3,"cacheWrite":0.4,"total":1}}`
	if len(usages) != 1 || string(usages[0]) != want {
		t.Fatalf("persisted usages = %s, want [%s]", usages, want)
	}
}
