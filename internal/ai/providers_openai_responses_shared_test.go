package ai

import (
	"encoding/json"
	shared "github.com/csmoke66/beehive/internal/types"
	"reflect"
	"testing"
)

func TestConvertResponsesMessagesPreservesRichBlocksAndIDs(t *testing.T) {
	sig := EncodeTextSignatureV1("text-id", ptrPhase(TextSignatureCommentary))
	input := Context{SystemPrompt: responsesTestString("instructions"), Messages: []shared.Message{
		{Role: "user", User: &UserMessage{Content: UserContent{Blocks: []UserContentBlock{{Type: "text", Text: "hello"}, {Type: "image", Data: "YQ==", MimeType: "image/png"}, {Type: "video"}}}}},
		{Role: "assistant", Assistant: &AssistantMessage{Provider: "openai", Api: "openai-responses", Model: "gpt-5.5", Content: []AssistantContentBlock{{Type: "text", Text: &TextContent{Text: "answer", TextSignature: &sig}}, {Type: "toolCall", ToolCall: &ToolCall{ID: "call-a|fc_a", Name: "run", Arguments: mustOrdered(`{"x":1}`)}}}}},
		{Role: "toolResult", ToolResult: &ToolResultMessage{ToolCallID: "call-a|fc_a", Content: []UserContentBlock{{Type: "text", Text: "done"}}}},
	}}
	got := ConvertResponsesMessagesForModel(Model{ID: "gpt-5.5", Provider: "openai", Api: "openai-responses", Input: []ModelInput{ModelInput("image")}}, input, []string{"openai", "openai-codex", "opencode"}, true)
	if len(got) != 5 {
		t.Fatalf("got %d items: %#v", len(got), got)
	}
	user := got[1].(map[string]any)["content"].([]any)
	if user[1].(map[string]any)["type"] != "input_image" || user[2].(map[string]any)["text"] != nonVideoUserVideoPlaceholder {
		t.Fatalf("bad rich user conversion: %#v", user)
	}
	assistant := got[2].(map[string]any)
	if assistant["id"] != "text-id" || assistant["phase"] != "commentary" {
		t.Fatalf("bad signature: %#v", assistant)
	}
	call := got[3].(map[string]any)
	if call["id"] != "fc_a" || call["call_id"] != "call-a" {
		t.Fatalf("bad call ID: %#v", call)
	}
	result := got[4].(map[string]any)
	if result["call_id"] != "call-a" || result["output"] != "done" {
		t.Fatalf("bad result: %#v", result)
	}
}
func ptrPhase(p TextSignaturePhase) *TextSignaturePhase { return &p }
func responsesTestString(s string) *string              { return &s }
func mustOrdered(s string) shared.OrderedObject {
	var v shared.OrderedObject
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		panic(err)
	}
	return v
}

func TestConvertResponsesMessagesForModelReplaysProviderData(t *testing.T) {
	model := Model{ID: "gpt-5.6", Provider: "openai-codex", Api: "openai-codex-responses", Reasoning: true, Input: []ModelInput{ModelInput("image")}}
	reasoning := `{"type":"reasoning","status":"completed","id":"rs_1"}`
	input := Context{SystemPrompt: responsesTestString("sys"), Messages: []shared.Message{
		{Role: "assistant", Assistant: &AssistantMessage{Provider: "openai", Api: "openai-responses", Model: "gpt-5.6", Content: []AssistantContentBlock{{Type: "thinking", Thinking: &ThinkingContent{ThinkingSignature: &reasoning}}, {Type: "toolCall", ToolCall: &ToolCall{ID: "call-a|item-a", Name: "run", Arguments: mustOrdered(`{"a":2}`)}}}}},
		{Role: "toolResult", ToolResult: &ToolResultMessage{ToolCallID: "call-a|item-a", Content: []UserContentBlock{{Type: "image", Data: "YQ==", MimeType: "image/png"}}}},
	}}
	got := ConvertResponsesMessagesForModel(model, input, []string{"openai", "openai-codex", "opencode"}, true)
	if got[0].(map[string]any)["role"] != "developer" {
		t.Fatalf("system role: %#v", got[0])
	}
	if got[1].(map[string]any)["type"] == "reasoning" {
		t.Fatalf("foreign reasoning item replayed: %#v", got)
	}
	call := got[1].(map[string]any)
	if call["id"] != "fc_"+ShortHash("item-a") {
		t.Fatalf("foreign item id: %#v", call)
	}
	if _, ok := call["arguments"].(string); !ok {
		t.Fatalf("arguments must be encoded JSON: %#v", call)
	}
	result := got[2].(map[string]any)
	if len(result["output"].([]any)) != 1 {
		t.Fatalf("image output: %#v", result)
	}
}

func TestResponsesCacheBreakpointModelIDs(t *testing.T) {
	for _, id := range []string{"gpt-5.6", "gpt-5.6-terra-2026-08-01", "gpt-5.10", "gpt-6", "gpt-10"} {
		if !SupportsMessageCacheBreakpoints(id) {
			t.Errorf("expected supported: %s", id)
		}
	}
	for _, id := range []string{"gpt-4.10", "gpt-5", "gpt-5.5-codex", "gpt-5.06", "gpt-5.6foo", "gpt-5.+6", "gpt-6.", "gpt-6.2.1", "gpt-6-", "gpt-6foo", "openai/gpt-6"} {
		if SupportsMessageCacheBreakpoints(id) {
			t.Errorf("unexpectedly supported: %s", id)
		}
	}
}

func TestConvertResponsesToolResultVideoUsesPlaceholder(t *testing.T) {
	model := Model{ID: "gpt-5.6", Provider: "openai", Api: "openai-responses", Input: []ModelInput{ModelInput("video")}}
	call := ToolCall{ID: "call-1", Name: "python_repl"}
	input := Context{Messages: []shared.Message{{
		Role:      "assistant",
		Assistant: &AssistantMessage{Content: []AssistantContentBlock{{Type: "toolCall", ToolCall: &call}}, Provider: model.Provider, Api: model.Api, Model: model.ID},
	}, {
		Role:       "toolResult",
		ToolResult: &ToolResultMessage{ToolCallID: "call-1", Content: []UserContentBlock{{Type: "video", Data: "AAAA", MimeType: "video/mp4"}}},
	}}}
	got := ConvertResponsesMessagesForModel(model, input, []string{"openai"}, true)
	result := got[1].(map[string]any)
	if result["output"] != UnsupportedVideoPlaceholder {
		t.Fatalf("video tool result was not replaced with placeholder: %#v", result)
	}
}

func TestConvertResponsesMessagesKeepsDecodedHistory(t *testing.T) {
	var messages []shared.Message
	raw := `[{"role":"user","content":"hi","timestamp":1},{"role":"assistant","content":[{"type":"text","text":"hello"}],"api":"anthropic-messages","provider":"anthropic","model":"claude","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"stop","timestamp":2}]`
	if err := json.Unmarshal([]byte(raw), &messages); err != nil {
		t.Fatal(err)
	}
	model := Model{ID: "gpt-5.5", Provider: "openai-codex", Api: APIOpenAICodexResponses}
	items := ConvertResponsesMessagesForModel(model, Context{Messages: messages}, openAIResponsesToolCallProviders(), false)
	if len(items) != 2 {
		t.Fatalf("items = %#v, want the user and assistant messages", items)
	}
}

func TestConvertResponsesMessagesPairsEveryForeignToolCall(t *testing.T) {
	var messages []shared.Message
	raw := `[{"role":"user","content":"run it","timestamp":1},{"role":"assistant","content":[{"type":"toolCall","id":"toolu_012gaDZjVMNBLzXts7xgPXvU","name":"python_repl","arguments":{"code":"1"}}],"api":"anthropic-messages","provider":"anthropic","model":"claude","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":0,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}},"stopReason":"toolUse","timestamp":2},{"role":"user","content":"continue","timestamp":3}]`
	if err := json.Unmarshal([]byte(raw), &messages); err != nil {
		t.Fatal(err)
	}
	model := Model{ID: "gpt-5.5", Provider: "openai-codex", Api: APIOpenAICodexResponses}
	calls, outputs := map[any]bool{}, map[any]bool{}
	for _, item := range ConvertResponsesMessagesForModel(model, Context{Messages: messages}, openAIResponsesToolCallProviders(), false) {
		entry, _ := item.(map[string]any)
		switch entry["type"] {
		case "function_call":
			calls[entry["call_id"]] = true
		case "function_call_output":
			outputs[entry["call_id"]] = true
		}
	}
	if len(calls) != 1 || !reflect.DeepEqual(calls, outputs) {
		t.Fatalf("calls %v, outputs %v", calls, outputs)
	}
}
