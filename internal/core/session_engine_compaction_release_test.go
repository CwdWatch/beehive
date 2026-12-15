package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestCompactionEstimatesReleasedResultsAcrossUsageAnchors(t *testing.T) {
	result := agent.ToolResultMessage{ToolCallID: "a", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText(strings.Repeat("x", 400))}}
	release := agent.ToolResultMessage{ToolCallID: "r", ToolName: types.PythonToolName, Content: []agent.ToolResultContent{agent.ToolResultText("ok")}, Details: map[string]any{"releaseToolOutputs": "last"}}
	anchor := agent.AssistantMessage{Usage: agent.Usage{TotalTokens: 200}, StopReason: agent.StopReasonStop}
	messages := []AgentMessage{{Role: "toolResult", ToolResult: &result}, {Role: "assistant", Assistant: &anchor}, {Role: "toolResult", ToolResult: &release}}
	placeholder := uint64((len(RELEASED_TOOL_OUTPUT_PLACEHOLDER) + 3) / 4)
	if got, want := EstimateContextTokens(messages).Tokens, uint64(200-100)+placeholder+1; got != want {
		t.Fatalf("after release = %d, want %d", got, want)
	}
	messages = append(messages, AgentMessage{Role: "assistant", Assistant: &anchor})
	if got := EstimateContextTokens(messages).Tokens; got != 200 {
		t.Fatalf("release already priced by anchor: got %d", got)
	}
}

func TestCompactionCutUsesReleasedResultSize(t *testing.T) {
	result := agent.ToolResultMessage{ToolCallID: "a", ToolName: "bash", Content: []agent.ToolResultContent{agent.ToolResultText(strings.Repeat("x", 400))}}
	release := agent.ToolResultMessage{ToolCallID: "r", ToolName: types.PythonToolName, Content: []agent.ToolResultContent{agent.ToolResultText("ok")}, Details: map[string]any{"releaseToolOutputs": "last"}}
	rows := []AgentMessage{agent.User(strings.Repeat("u", 80)), {Role: "toolResult", ToolResult: &result}, {Role: "user", User: &agent.UserMessage{Content: "next"}}, {Role: "toolResult", ToolResult: &release}}
	entries := make([]FileEntry, len(rows))
	for i, row := range rows {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		entries[i] = FileEntry{Type: "message", Fields: types.OrderedObject{Values: map[string]json.RawMessage{"message": raw}}}
	}
	if got := FindCutPoint(entries, 0, len(entries), 15).FirstKeptEntryIndex; got != 0 {
		t.Fatalf("cut = %d, want 0", got)
	}
}

func TestCompactionDiscardsRetainedUsage(t *testing.T) {
	var messages []AgentMessage
	if err := json.Unmarshal([]byte(`[
		{"role":"compactionSummary","summary":"abcdefgh","retainedMessageCount":2,"timestamp":20},
		{"role":"assistant","usage":{"totalTokens":130711},"stopReason":"stop","content":[],"timestamp":10},
		{"role":"user","content":"next","timestamp":11}
	]`), &messages); err != nil {
		t.Fatal(err)
	}
	got := EstimateContextTokens(messages)
	if got.LastUsageIndex != nil || got.Tokens != 3 || ContextTokens(messages) != 3 {
		t.Fatalf("old request survived compaction: %+v, plugin=%d", got, ContextTokens(messages))
	}
	messages = append(messages, AgentMessage{Assistant: &agent.AssistantMessage{Timestamp: 25, StopReason: agent.StopReasonStop, Usage: agent.Usage{TotalTokens: 120}}})
	if got := EstimateContextTokens(messages); got.LastUsageIndex == nil || *got.LastUsageIndex != 3 || got.Tokens != 120 {
		t.Fatalf("new request lost: %+v", got)
	}
}

func TestContextUsageForCompactedEntries(t *testing.T) {
	store := InMemory(t.TempDir())
	kept, err := store.AppendMessage(types.AgentMessage{Raw: json.RawMessage(`{"role":"user","content":"next","timestamp":0}`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendCompaction(types.CompactionEntry{Summary: "abcdefgh", FirstKeptEntryID: kept, TokensBefore: 130809}); err != nil {
		t.Fatal(err)
	}
	window := uint64(100)
	got := ContextUsageForEntries(store.RetainedEntries(), &window)
	if got.Tokens == nil || *got.Tokens != 3 {
		t.Fatalf("expected summary and retained message estimate: %+v", got)
	}
}

func TestCompactionRequestContext(t *testing.T) {
	entries := ParseSessionEntries(`{"type":"message","id":"a","parentId":null,"timestamp":"2024-01-01T00:00:00Z","message":{"role":"assistant","timestamp":1,"stopReason":"stop","api":"openai-completions","provider":"openai","model":"fixture","usage":{"input":130711,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":130711,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"content":[]}}
{"type":"compaction","id":"c","parentId":"a","timestamp":"2024-01-02T00:00:00Z","summary":"abcdefgh","harnessDigest":"12345678","firstKeptEntryId":"a","tokensBefore":130711}`)
	messages := sessionContextMessagesToLoop(BuildSessionContext(entries, nil).Messages)
	if len(messages) != 2 {
		t.Fatalf("expected summary and reply, got %d messages", len(messages))
	}
	if got := EstimateContextTokens(messages).Tokens; got != 4 {
		t.Errorf("summary with harness digest = %d, want 4", got)
	}
	request := LoopConvertToLLM(messages)
	if got := ContextTokens(request.Messages); got < 4 || got > 500 {
		t.Errorf("request plugin got stale usage: %d", got)
	}
	if messages[1].Assistant.Usage.TotalTokens != 130711 {
		t.Fatal("lost historical usage")
	}
}
