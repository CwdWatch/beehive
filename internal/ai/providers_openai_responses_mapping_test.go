package ai

import (
	"encoding/json"
	"testing"
)

func TestResponsesProcessorIgnoresHostedToolItemsWithoutShiftingText(t *testing.T) {
	writer, stream := CreateAssistantMessageEventStream()
	processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses, Provider: "openai"}, writer)
	fixtures := []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"ws_1","type":"web_search_call","status":"in_progress"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"ws_1","type":"web_search_call","status":"completed"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","content":[]}}`,
		`{"type":"response.content_part.added","output_index":1,"part":{"type":"output_text","text":""}}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"Hello"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"Hello"}]}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
	}
	for _, fixture := range fixtures {
		var event map[string]any
		if err := json.Unmarshal([]byte(fixture), &event); err != nil {
			t.Fatal(err)
		}
		if err := processor.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	result := processor.finish(ResponsesStreamHooks{})
	if len(result.Content) != 1 || result.Content[0].Text == nil || result.Content[0].Text.Text != "Hello" {
		t.Fatalf("content = %#v", result.Content)
	}
	foundDelta := false
	for {
		event, ok := stream.NextEvent()
		if !ok {
			break
		}
		if event.Type == "text_delta" {
			foundDelta = true
		}
	}
	if !foundDelta {
		t.Fatal("missing text_delta")
	}
}
