package ai

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBedrockConversionJoinsUserTurnAfterToolResult(t *testing.T) {
	model := &Model{ID: "us.anthropic.claude-opus-5-5-v1", Name: "Claude Opus 5.5", Provider: "amazon-bedrock"}
	context := &Context{Messages: []types.Message{
		{User: &types.UserMessage{Content: types.UserContent{Text: "run it"}}},
		{Assistant: &types.AssistantMessage{Content: []types.AssistantContentBlock{{Type: "toolCall", ToolCall: &types.ToolCall{ID: "call 1", Name: "tool", Arguments: types.OrderedObject{}}}}}},
		{ToolResult: &types.ToolResultMessage{ToolCallID: "call_1", Content: []types.UserContentBlock{{Type: "text", Text: "finished"}}}},
		{User: &types.UserMessage{Content: types.UserContent{Text: "next"}}},
	}}
	got := convertBedrockMessages(context, model, CacheRetentionNone)
	want := []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"text": "run it"}}},
		map[string]any{"role": "assistant", "content": []any{map[string]any{"toolUse": map[string]any{"toolUseId": "call_1", "name": "tool", "input": types.OrderedObject{}}}}},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"toolResult": map[string]any{"toolUseId": "call_1", "content": []any{map[string]any{"text": "finished"}}, "status": "success"}},
			map[string]any{"text": "next"},
		}},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Fatalf("converted messages = %s, want %s", gotJSON, wantJSON)
	}
}

func TestBedrockModelGatesAndToolIDs(t *testing.T) {
	if !supportsBedrockAdaptiveThinking("us.anthropic.claude-haiku-5-5-v1", nil) {
		t.Fatal("Haiku 5 should support adaptive thinking")
	}
	if supportsBedrockAdaptiveThinking("us.anthropic.claude-haiku-4-5-v1", nil) {
		t.Fatal("Haiku 4.5 should not support adaptive thinking")
	}
	if got := normalizeBedrockToolCallID("bad id/with:punctuation"); got != "bad_id_with_punctuation" {
		t.Fatalf("normalized id = %q", got)
	}
	if got := mapBedrockStopReason(nil); got != StopReasonError {
		t.Fatalf("nil stop reason = %q", got)
	}
}

func TestBedrockConversionPreservesEmptyTextAndCachePoints(t *testing.T) {
	systemPrompt := "system"
	model := &Model{ID: "us.anthropic.claude-opus-5-5-v1", Name: "Claude Opus 5.5", Provider: "amazon-bedrock"}
	context := &Context{SystemPrompt: &systemPrompt, Messages: []types.Message{
		{User: &types.UserMessage{Content: types.UserContent{Text: ""}}},
		{User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{{Type: "text", Text: "blocks"}}}}},
	}}
	system := buildBedrockSystemPrompt(context.SystemPrompt, model, CacheRetentionLong)
	if len(system) != 2 || system[1].(map[string]any)["cachePoint"].(map[string]any)["ttl"] != "1h" {
		t.Fatalf("system blocks = %#v", system)
	}
	got := convertBedrockMessages(context, model, CacheRetentionLong)
	first := got[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if first["text"] != "" {
		t.Fatalf("empty text block = %#v", first)
	}
	last := got[len(got)-1].(map[string]any)["content"].([]any)
	if last[len(last)-1].(map[string]any)["cachePoint"].(map[string]any)["type"] != "default" {
		t.Fatalf("last user content = %#v", last)
	}
}

func TestBedrockToolConfigPreservesIntegerConstraints(t *testing.T) {
	tools := []Tool{{Name: "test", Parameters: json.RawMessage(`{"type":"object","properties":{"count":{"type":"integer","minimum":9007199254740993}}}`)}}
	got, err := json.Marshal(convertBedrockToolConfig(tools, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"minimum":9007199254740993`)) {
		t.Fatalf("integer constraint lost: %s", got)
	}
}
