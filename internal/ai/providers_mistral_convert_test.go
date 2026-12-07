package ai

import (
	"encoding/json"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestBuildMistralChatPayloadPreservesSerdeObjectOrder(t *testing.T) {
	context := &Context{Tools: []types.Tool{{
		Name:        "lookup",
		Description: "find a value",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
	}}}
	payload := buildMistralChatPayload(&Model{ID: "m"}, context, nil, MistralOptions{})
	got, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"m","stream":true,"messages":[],"tools":[{"type":"function","function":{"name":"lookup","description":"find a value","parameters":{"type":"object","properties":{"query":{"type":"string"}}},"strict":false}}]}`
	if string(got) != want {
		t.Fatalf("payload = %s, want %s", got, want)
	}
}

func TestMistralToolNumbersKeepIntegerPrecision(t *testing.T) {
	const numbers = `{"large":9007199254740993,"nested":{"max":18446744073709551615}}`
	var arguments types.OrderedObject
	if err := json.Unmarshal([]byte(numbers), &arguments); err != nil {
		t.Fatal(err)
	}
	context := &Context{Tools: []types.Tool{{Name: "lookup", Parameters: json.RawMessage(numbers)}}}
	messages := []types.Message{{Assistant: &types.AssistantMessage{Content: []types.AssistantContentBlock{{
		Type: "toolCall", ToolCall: &types.ToolCall{ID: "call", Name: "lookup", Arguments: arguments},
	}}}}}
	got, err := json.Marshal(buildMistralChatPayload(&Model{ID: "m"}, context, messages, MistralOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []struct {
			ToolCalls []struct {
				Function struct {
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Tools []struct {
			Function struct {
				Parameters json.RawMessage `json:"parameters"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(got, &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload.Tools[0].Function.Parameters) != numbers || payload.Messages[0].ToolCalls[0].Function.Arguments != numbers {
		t.Fatalf("tool numbers changed: %s", got)
	}
}

func TestMistralUserBlocksUseSharedPayloadConversion(t *testing.T) {
	messages := []types.Message{{User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{
		{Type: "image", Data: "AAAA", MimeType: "image/png"},
		{Raw: json.RawMessage(`{"type":"custom","value":1}`)},
	}}}}}

	got, err := json.Marshal(mistralChatMessages(messages, false))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"user","content":[{"type":"text","text":"{\"type\":\"custom\",\"value\":1}"}]}]`
	if string(got) != want {
		t.Fatalf("unsupported image and opaque block = %s, want %s", got, want)
	}
}

func TestMistralImageWireShape(t *testing.T) {
	messages := []types.Message{
		{User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{
			{Type: "image", Data: "AQID", MimeType: "image/png"},
		}}}},
		{ToolResult: &types.ToolResultMessage{ToolCallID: "call_1", ToolName: "view", Content: []types.UserContentBlock{
			{Type: "image", Data: "BAUG", MimeType: "image/jpeg"},
		}}},
	}
	got, err := json.Marshal(mistralChatMessages(messages, true))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"role":"user","content":[{"type":"image_url","image_url":"data:image/png;base64,AQID"}]},{"role":"tool","tool_call_id":"call_1","name":"view","content":[{"type":"text","text":"(see attached image)"},{"type":"image_url","image_url":"data:image/jpeg;base64,BAUG"}]}]`
	if string(got) != want {
		t.Fatalf("image messages = %s, want %s", got, want)
	}
}

func TestMistralToolResultVideoBecomesPlaceholder(t *testing.T) {
	model := &Model{Input: []types.ModelInput{types.ModelInputText, types.ModelInputVideo}}
	context := &Context{Messages: []types.Message{{ToolResult: &types.ToolResultMessage{
		ToolCallID: "call_1",
		ToolName:   "python_repl",
		Content: []types.UserContentBlock{
			{Type: "text", Text: "Loaded clip.mp4"},
			{Type: "video", Data: "AAAA", MimeType: "video/mp4"},
		},
	}}}}
	payload := buildMistralChatPayload(model, context, context.Messages, MistralOptions{})
	got, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"model":"","stream":true,"messages":[{"role":"tool","tool_call_id":"call_1","name":"python_repl","content":[{"type":"text","text":"Loaded clip.mp4\n(video omitted: this provider does not support video input)"}]}]}`
	if string(got) != want {
		t.Fatalf("tool-result conversion = %s, want %s", got, want)
	}
}

func TestBuildMistralToolResultText(t *testing.T) {
	for _, test := range []struct {
		text                         string
		hasImages, supports, isError bool
		want                         string
	}{
		{text: "done", want: "done"},
		{text: "boom", isError: true, want: "[tool error] boom"},
		{hasImages: true, supports: true, want: "(see attached image)"},
		{hasImages: true, want: "(image omitted: model does not support images)"},
		{isError: true, want: "[tool error] (no tool output)"},
	} {
		if got := buildMistralToolResultText(test.text, test.hasImages, test.supports, test.isError); got != test.want {
			t.Errorf("buildMistralToolResultText(%q, %t, %t, %t) = %q, want %q", test.text, test.hasImages, test.supports, test.isError, got, test.want)
		}
	}
}
