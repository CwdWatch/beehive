package ai

import (
	"encoding/json"
	"testing"
)

func TestConvertResponsesMessagesPreservesRichBlocksAndIDs(t *testing.T) {
	sig := EncodeTextSignatureV1("text-id", ptrPhase(TextSignatureCommentary))
	input := Context{SystemPrompt: strPtr("instructions"), Messages: []Message{
		{Role: "user", User: &UserMessage{Content: UserContent{Blocks: []UserContentBlock{{Type: "text", Text: "hello"}, {Type: "image", Data: "YQ==", MimeType: "image/png"}, {Type: "video"}}}}},
		{Role: "assistant", Assistant: &AssistantMessage{Content: []AssistantContentBlock{{Text: &TextContent{Text: "answer", TextSignature: &sig}}, {ToolCall: &ToolCall{ID: "call-a|fc-a", Name: "run", Arguments: mustOrdered(`{"x":1}`)}}}}},
		{Role: "toolResult", ToolResult: &ToolResultMessage{ToolCallID: "call-a|fc-a", Content: []UserContentBlock{{Type: "text", Text: "done"}}}},
	}}
	got := ConvertResponsesMessages(input, true)
	if len(got) != 5 {
		t.Fatalf("got %d items: %#v", len(got), got)
	}
	user := got[1].(map[string]any)["content"].([]any)
	if user[1].(map[string]any)["type"] != "input_image" || user[2].(map[string]any)["text"] != UnsupportedVideoPlaceholder {
		t.Fatalf("bad rich user conversion: %#v", user)
	}
	assistant := got[2].(map[string]any)
	if assistant["id"] != "text-id" || assistant["phase"] != "commentary" {
		t.Fatalf("bad signature: %#v", assistant)
	}
	call := got[3].(map[string]any)
	if call["id"] != "fc-a" || call["call_id"] != "call-a" {
		t.Fatalf("bad call ID: %#v", call)
	}
	result := got[4].(map[string]any)
	if result["call_id"] != "call-a" || result["output"] != "done" {
		t.Fatalf("bad result: %#v", result)
	}
}
func ptrPhase(p TextSignaturePhase) *TextSignaturePhase { return &p }
func strPtr(s string) *string                           { return &s }
func mustOrdered(s string) OrderedObject {
	var v OrderedObject
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		panic(err)
	}
	return v
}
