package ai

import (
	"reflect"
	"testing"
)

func TestResponsesEmptyPartsAndFinalItems(t *testing.T) {
	for _, summary := range []any{nil, []any{}} {
		writer, stream := CreateAssistantMessageEventStream()
		p := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
		finalReasoning := map[string]any{"type": "reasoning", "id": "r"}
		if summary != nil {
			finalReasoning["summary"] = summary
		}
		events := []map[string]any{
			{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "reasoning", "id": "r"}},
			{"type": "response.reasoning_summary_text.delta", "output_index": 0, "delta": "ignored"},
			{"type": "response.reasoning_text.delta", "output_index": 0, "delta": "thought"},
			{"type": "response.output_item.done", "output_index": 0, "item": finalReasoning},
			{"type": "response.output_item.added", "output_index": 1, "item": map[string]any{"type": "message", "id": "m", "content": []any{}}},
			{"type": "response.output_text.delta", "output_index": 1, "delta": ""},
			{"type": "response.output_item.done", "output_index": 1, "item": map[string]any{"type": "message", "id": "m", "content": []any{map[string]any{"type": "output_text", "text": "final"}}}},
			{"type": "response.completed", "response": map[string]any{"status": "completed"}},
		}
		for _, e := range events {
			if err := p.HandleEvent(e); err != nil {
				t.Fatal(err)
			}
		}
		result := p.finish(ResponsesStreamHooks{})
		if got := result.Content[0].Thinking.Thinking; got != "thought" {
			t.Errorf("summary=%v reasoning=%q", summary, got)
		}
		if got := result.Content[1].Text.Text; got != "final" {
			t.Errorf("text=%q", got)
		}
		var kinds []string
		for {
			e, ok := stream.NextEvent()
			if !ok {
				break
			}
			kinds = append(kinds, e.Type)
		}
		want := []string{"thinking_start", "thinking_delta", "thinking_end", "text_start", "text_end", "done"}
		if !reflect.DeepEqual(kinds, want) {
			t.Errorf("summary=%v events=%v want=%v", summary, kinds, want)
		}
	}
}
