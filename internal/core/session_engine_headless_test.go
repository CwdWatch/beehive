package core

import (
	"reflect"
	"testing"

	agent "github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestHeadlessSkipsEndTurnToolCall(t *testing.T) {
	answer := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: "answer"}}}}
	end := &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "toolCall", ToolCall: &agent.ToolCall{Name: "end_turn"}}}}
	got := SelectHeadlessTerminalResult([]agent.AgentMessage{{Role: "assistant", Assistant: answer}, {Role: "assistant", Assistant: end}})
	if got.Primary == nil || got.Primary.Assistant == nil || !reflect.DeepEqual(*got.Primary.Assistant, *answer) {
		t.Fatalf("selected %#v", got.Primary)
	}
}

func TestHeadlessCollectsOutcomesAndJoinsCustomTextBlocks(t *testing.T) {
	text := func(value string) *agent.AssistantMessage {
		return &agent.AssistantMessage{Content: []agent.AssistantContent{{Type: "text", Text: &agent.TextContent{Text: value}}}}
	}
	messages := []agent.AgentMessage{
		{Role: "assistant", Assistant: text("answer")},
		{Role: "custom", Payload: map[string]any{"customType": COMPACTION_OUTCOME_CUSTOM_TYPE, "content": "first", "details": map[string]any{"outcome": "success"}}},
		{Role: "custom", Payload: map[string]any{"customType": REFINEMENT_NOTICE_CUSTOM_TYPE, "content": "internal"}},
		{Role: "custom", Payload: map[string]any{"customType": COMPACTION_OUTCOME_CUSTOM_TYPE, "content": []any{map[string]any{"type": "text", "text": "part one"}, map[string]any{"type": "image", "url": "ignored"}, map[string]any{"type": "text", "text": "part two"}}, "details": map[string]any{"outcome": "failed"}}},
	}
	got := SelectHeadlessTerminalResult(messages)
	if got.Primary == nil || got.Primary.StdoutText() == nil || *got.Primary.StdoutText() != "answer" {
		t.Fatalf("unexpected primary result: %#v", got.Primary)
	}
	if len(got.CompactionOutcomes) != 2 || got.CompactionOutcomes[0].Content != "first" || got.CompactionOutcomes[1].Content != "part one part two" || got.CompactionOutcomes[1].Outcome != "failed" {
		t.Fatalf("unexpected compaction outcomes: %#v", got.CompactionOutcomes)
	}
}

func TestHeadlessTerminalErrorsAndSlashCommandFailures(t *testing.T) {
	message := "provider exploded"
	result := SelectHeadlessTerminalResult([]agent.AgentMessage{{Role: "assistant", Assistant: &agent.AssistantMessage{StopReason: agent.StopReasonError, ErrorMessage: &message}}})
	if result.Primary == nil {
		t.Fatal("textless error row must remain the primary result")
	}
	code := 0
	if got := result.Primary.StderrText(&code); got == nil || *got != message || code != 1 {
		t.Fatalf("unexpected terminal error: stderr=%v exit=%d", got, code)
	}

	result = SelectHeadlessTerminalResult([]agent.AgentMessage{{Role: "custom", Payload: map[string]any{"customType": SESSION_SLASH_COMMAND_RESULT_CUSTOM_TYPE, "content": "command failed", "details": map[string]any{"success": false, "severity": "error"}}}})
	if result.Primary == nil || result.Primary.SlashCommandResult == nil {
		t.Fatalf("expected slash command result: %#v", result.Primary)
	}
	code = 0
	if got := result.Primary.StdoutText(); got == nil || *got != "command failed" || result.Primary.StderrText(&code) != nil || code != 1 {
		t.Fatalf("unexpected slash command terminal result: stdout=%v exit=%d", got, code)
	}
}

func TestHeadlessReadsCustomTextFromSessionRow(t *testing.T) {
	custom := CustomMessage{
		CustomType: COMPACTION_OUTCOME_CUSTOM_TYPE,
		Content:    types.UserContent{Blocks: []types.UserContentBlock{{Type: "text", Text: "visible"}, {Type: "image", Text: "ignored"}}},
		Display:    true,
	}
	message, ok := SessionMessageToLoop(SessionAgentMessage{Custom: custom})
	if !ok {
		t.Fatal("session custom row should convert to loop message")
	}
	got := SelectHeadlessTerminalResult([]agent.AgentMessage{message})
	if len(got.CompactionOutcomes) != 1 || got.CompactionOutcomes[0].Content != "visible" {
		t.Fatalf("expected custom content text, got %#v", got.CompactionOutcomes)
	}
}
