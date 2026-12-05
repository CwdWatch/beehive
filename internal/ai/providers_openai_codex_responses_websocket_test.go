package ai

import (
	"encoding/json"
	"testing"
)

func TestBuildCachedWebsocketContinuationBody(t *testing.T) {
	base := json.RawMessage(`{"model":"gpt","input":[{"type":"a"}]}`)
	continuation := ContinuationState{
		LastRequestBody: base, LastResponseID: "resp_1",
		LastResponseItems: []json.RawMessage{json.RawMessage(`{"type":"assistant_item"}`)}, ConnectionID: 42,
	}
	body := json.RawMessage(`{"model":"gpt","input":[{"type":"a"},{"type":"assistant_item"},{"type":"new"}]}`)
	got := BuildCachedWebsocketContinuationBody(body, &continuation, 42)
	var value struct {
		Previous string            `json:"previous_response_id"`
		Input    []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(got, &value); err != nil {
		t.Fatal(err)
	}
	if value.Previous != "resp_1" || len(value.Input) != 1 || string(value.Input[0]) != `"new"` && string(value.Input[0]) != `{"type":"new"}` {
		t.Fatalf("unexpected cached request: %s", got)
	}
}

func TestBuildCachedWebsocketContinuationRejectsMismatches(t *testing.T) {
	continuation := ContinuationState{
		LastRequestBody: json.RawMessage(`{"model":"gpt","input":[{"type":"a"}]}`),
		LastResponseID:  "resp_1", ConnectionID: 42,
	}
	for _, tc := range []struct {
		body       string
		connection uint64
	}{
		{`{"model":"other","input":[{"type":"a"},{"type":"b"}]}`, 42},
		{`{"model":"gpt","input":[{"type":"a"},{"type":"b"}]}`, 7},
	} {
		body := json.RawMessage(tc.body)
		got := BuildCachedWebsocketContinuationBody(body, &continuation, tc.connection)
		var value map[string]json.RawMessage
		if err := json.Unmarshal(got, &value); err != nil {
			t.Fatal(err)
		}
		if _, ok := value["previous_response_id"]; ok {
			t.Fatalf("unexpected continuation: %s", got)
		}
		if len(value["input"]) == 0 {
			t.Fatalf("lost full input: %s", got)
		}
	}
}
