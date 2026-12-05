package ai

import (
	"encoding/json"
	"testing"
)

func sendBedrockWireEvent(t *testing.T, eventName string, event any, model Model, output *AssistantMessage, writer *AssistantMessageEventWriter, state *BedrockStreamState) {
	t.Helper()
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := HandleBedrockEvent(EventStreamMessage{EventType: &eventName, Payload: payload}, model, output, writer, state, nil); err != nil {
		t.Fatal(err)
	}
}
func TestBedrockEventThinkingBlocksRotateAfterSignatures(t *testing.T) {
	output := AssistantMessage{}
	writer, _ := NewAssistantMessageEventStream()
	state := NewBedrockStreamState()
	model := Model{}
	events := []struct {
		name  string
		value any
	}{
		{"messageStart", map[string]any{"role": "assistant"}},
		{"contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"reasoningContent": map[string]any{"text": "first"}}}},
		{"contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"reasoningContent": map[string]any{"signature": "SIG1"}}}},
		{"contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"reasoningContent": map[string]any{"text": "second"}}}},
		{"contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"reasoningContent": map[string]any{"signature": "SIG2"}}}},
		{"contentBlockStop", map[string]any{"contentBlockIndex": 0}},
	}
	for _, event := range events {
		sendBedrockWireEvent(t, event.name, event.value, model, &output, writer, state)
	}
	if len(output.Content) != 2 || output.Content[0].Thinking.Thinking != "first" || *output.Content[0].Thinking.ThinkingSignature != "SIG1" || output.Content[1].Thinking.Thinking != "second" || *output.Content[1].Thinking.ThinkingSignature != "SIG2" {
		t.Fatalf("thinking blocks = %#v", output.Content)
	}
}
func TestBedrockEventToolInputUsesStreamingJSONAccumulator(t *testing.T) {
	output := AssistantMessage{}
	writer, _ := NewAssistantMessageEventStream()
	state := NewBedrockStreamState()
	model := Model{}
	sendBedrockWireEvent(t, "contentBlockStart", map[string]any{"contentBlockIndex": 2, "start": map[string]any{"toolUse": map[string]any{"toolUseId": "call", "name": "lookup"}}}, model, &output, writer, state)
	for _, input := range []string{`{"nested":{"value":`, `7}}`} {
		sendBedrockWireEvent(t, "contentBlockDelta", map[string]any{"contentBlockIndex": 2, "delta": map[string]any{"toolUse": map[string]any{"input": input}}}, model, &output, writer, state)
	}
	sendBedrockWireEvent(t, "contentBlockStop", map[string]any{"contentBlockIndex": 2}, model, &output, writer, state)
	call := output.Content[0].ToolCall
	if call == nil {
		t.Fatal("missing tool call")
	}
	raw, _ := json.Marshal(call.Arguments)
	if call.Name != "lookup" || string(raw) != `{"nested":{"value":7}}` {
		t.Fatalf("tool call = %#v, arguments %s", call, raw)
	}
}
func TestBedrockEventRedactedReasoningJoinsDecodedBytes(t *testing.T) {
	output := AssistantMessage{}
	writer, _ := NewAssistantMessageEventStream()
	state := NewBedrockStreamState()
	model := Model{}
	for _, chunk := range []string{"AQIDBA==", "/wA="} {
		sendBedrockWireEvent(t, "contentBlockDelta", map[string]any{"contentBlockIndex": 0, "delta": map[string]any{"reasoningContent": map[string]any{"redactedContent": chunk}}}, model, &output, writer, state)
	}
	sendBedrockWireEvent(t, "contentBlockStop", map[string]any{"contentBlockIndex": 0}, model, &output, writer, state)
	block := output.Content[0].Thinking
	if block == nil || block.Redacted == nil || !*block.Redacted || block.ThinkingSignature == nil || *block.ThinkingSignature != "AQIDBP8A" {
		t.Fatalf("redacted reasoning = %#v", block)
	}
}
