package ai

import (
	"encoding/json"
	"reflect"
	"testing"

	shared "github.com/csmoke66/beehive/internal/types"
)

func TestResponsesConverterIgnoresUnknownToolResultBlocks(t *testing.T) {
	var toolBlocks []shared.UserContentBlock
	if err := json.Unmarshal([]byte(`[{"type":"text","text":"tool text"},{"type":"image","data":"Yw==","mimeType":"image/png"},{"type":"future_text","text":"not tool text"},{"type":"future_image","data":"ZA==","mimeType":"image/png"}]`), &toolBlocks); err != nil {
		t.Fatal(err)
	}
	messages := []shared.Message{
		{Role: "assistant", Assistant: &shared.AssistantMessage{Api: APIOpenAIResponses, Provider: "openai", Model: "test", Content: []shared.AssistantContentBlock{{Type: "toolCall", ToolCall: &shared.ToolCall{ID: "call_1", Name: "run", Arguments: mustOrdered(`{}`)}}}}},
		{Role: "toolResult", ToolResult: &shared.ToolResultMessage{ToolCallID: "call_1", ToolName: "run", Content: toolBlocks}},
	}
	model := Model{ID: "test", Provider: "openai", Api: APIOpenAIResponses, Input: []ModelInput{ModelInput("image")}}
	got := ConvertResponsesMessagesForModel(model, Context{Messages: messages}, []string{"openai"}, false)
	want := []any{
		map[string]any{"type": "function_call", "call_id": "call_1", "name": "run", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": []any{map[string]any{"type": "input_text", "text": "tool text"}, map[string]any{"type": "input_image", "detail": "auto", "image_url": "data:image/png;base64,Yw=="}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("converted = %#v; want %#v", got, want)
	}
}
