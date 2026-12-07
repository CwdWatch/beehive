package ai

import "testing"

func TestResponsesCreatedPreservesIDWhenMissing(t *testing.T) {
	for _, prior := range []bool{false, true} {
		for _, response := range []any{nil, map[string]any{}, map[string]any{"id": nil}, map[string]any{"id": 42}} {
			writer, _ := CreateAssistantMessageEventStream()
			processor := NewResponsesStreamProcessor(Model{Api: APIOpenAIResponses}, writer)
			if prior {
				if err := processor.HandleEvent(map[string]any{"type": "response.created", "response": map[string]any{"id": "previous"}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := processor.HandleEvent(map[string]any{"type": "response.created", "response": response}); err != nil {
				t.Fatal(err)
			}
			id := processor.Message().ResponseID
			if prior {
				if id == nil || *id != "previous" || processor.state.ResponseID != "previous" {
					t.Errorf("response=%#v: id=%v state=%q, want previous", response, id, processor.state.ResponseID)
				}
			} else if id != nil {
				t.Errorf("response=%#v: id=%v, want nil", response, *id)
			}
		}
	}
}
