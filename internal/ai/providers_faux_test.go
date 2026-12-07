package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/types"
)

func TestFauxUserBlockTextUsesCanonicalPayload(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{ "type": "other", "value": "<x>" }`, `{"type":"other","value":"<x>"}`},
	} {
		var block types.UserContentBlock
		if err := json.Unmarshal([]byte(tc.raw), &block); err != nil {
			t.Fatal(err)
		}
		if got := fauxUserBlockText(block); got != tc.want {
			t.Errorf("fauxUserBlockText(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFauxMessageUserBlockTextUsesSharedPayload(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"type":"other","text":"hello"}`, "hello"},
		{`{"type":"other","data":"abc","mimeType":"image/png"}`, "[image:image/png:3]"},
		{`{"type":"other","value":1}`, `{"type":"other","value":1}`},
	} {
		var block types.UserContentBlock
		if err := json.Unmarshal([]byte(tc.raw), &block); err != nil {
			t.Fatal(err)
		}
		if got := fauxMessageUserBlockText(block); got != tc.want {
			t.Errorf("fauxMessageUserBlockText(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}
	var block types.UserContentBlock
	if err := json.Unmarshal([]byte(`{"type":"other","text":"hello"}`), &block); err != nil {
		t.Fatal(err)
	}
	session := "session"
	state := &fauxState{promptCache: map[string]string{}}
	ctx := Context{Messages: []types.Message{{Role: "user", User: &types.UserMessage{Content: types.UserContent{Blocks: []types.UserContentBlock{block}}}}}}
	estimateFauxUsage(types.AssistantMessage{}, ctx, &StreamOptions{SessionID: &session}, state)
	if got := state.promptCache[session]; got != "\n\nuser:\nhello" {
		t.Errorf("cached user prompt = %q", got)
	}
}

func TestParseFauxScriptResponsesAndToolUseInference(t *testing.T) {
	script, err := ParseFauxScript(json.RawMessage(`{"modelId":"fixture","responses":[{"content":[{"type":"thinking","thinking":"plan"},{"type":"toolCall","name":"lookup","arguments":{"q":"x"}}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if script.Model.ID != "fixture" || len(script.Responses) != 1 {
		t.Fatalf("unexpected script: %#v", script)
	}
	message := script.Responses[0].Message
	if message == nil || message.StopReason != types.StopReasonToolUse || len(message.Content) != 2 || message.Content[0].Thinking == nil || message.Content[1].ToolCall == nil {
		t.Fatalf("script response was not decoded: %#v", message)
	}
	if got := string(message.Content[1].ToolCall.Arguments.Values["q"]); got != `"x"` {
		t.Fatalf("tool arguments were not preserved: %s", got)
	}
	if _, err := ParseFauxScript(json.RawMessage(`{"responses":[{"content":[{"type":"unknown"}]}]}`)); err == nil {
		t.Fatal("unknown content type was accepted")
	}
}

func TestFauxProviderStreamsQueuedResponsesAndExhaustion(t *testing.T) {
	api := RandomFauxID("faux-test")
	registration := RegisterFauxProvider(RegisterFauxProviderOptions{API: &api})
	defer registration.Unregister()
	registration.SetResponses([]FauxResponseStep{FauxAssistantMessageStep(FauxAssistantTextMessage("hello world", FauxAssistantMessageOptions{}))})
	provider, ok := GetAPIProvider(api).(*fauxProvider)
	if !ok {
		t.Fatalf("provider not registered for %s", api)
	}
	ctx := Context{Messages: []types.Message{{Role: "user", User: &types.UserMessage{Content: types.UserContent{Text: "hello"}}}}}
	stream := provider.Stream(registration.GetModel(), ctx, nil)
	message := stream.Result()
	if message == nil || message.Content[0].Text.Text != "hello world" || message.Usage.Input == 0 || message.Usage.Output == 0 {
		t.Fatalf("unexpected response: %#v", message)
	}
	events := stream.Collect()
	if len(events) == 0 || events[len(events)-1].Type != "done" {
		t.Fatalf("missing terminal done event: %#v", events)
	}
	failed := provider.Stream(registration.GetModel(), ctx, nil).Result()
	if failed == nil || failed.StopReason != types.StopReasonError || failed.ErrorMessage == nil || !strings.Contains(*failed.ErrorMessage, "No more faux responses") {
		t.Fatalf("unexpected exhausted response: %#v", failed)
	}
	if registration.CallCount() != 2 {
		t.Fatalf("call count = %d, want 2", registration.CallCount())
	}
}
