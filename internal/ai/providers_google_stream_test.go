package ai

import (
	"encoding/json"
	"testing"
)

func TestGoogleStreamKeepsSignedTextBoundaryAndToolUse(t *testing.T) {
	writer, _ := NewAssistantMessageEventStream()
	state := NewGoogleStreamState()
	output := AssistantMessage{}
	model := Model{}
	chunk := map[string]any{"responseId": "resp-1", "candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "answer"}, map[string]any{"text": "signed", "thoughtSignature": "sig"}, map[string]any{"text": "tail"}, map[string]any{"functionCall": map[string]any{"name": "lookup", "args": map[string]any{"query": "x"}}, "thoughtSignature": "tool-sig"}}}, "finishReason": "STOP"}}, "usageMetadata": map[string]any{"promptTokenCount": 12, "cachedContentTokenCount": 2, "candidatesTokenCount": 3, "thoughtsTokenCount": 4, "totalTokenCount": 17}}
	if err := state.HandleChunk(chunk, &model, &output, writer); err != nil {
		t.Fatal(err)
	}
	state.Finish(&output, writer)
	if output.ResponseID == nil || *output.ResponseID != "resp-1" || len(output.Content) != 4 {
		t.Fatalf("response=%#v content=%#v", output.ResponseID, output.Content)
	}
	if output.Content[0].Text == nil || output.Content[0].Text.Text != "answer" || output.Content[1].Text == nil || output.Content[1].Text.Text != "signed" || output.Content[1].Text.TextSignature == nil || *output.Content[1].Text.TextSignature != "sig" || output.Content[2].Text == nil || output.Content[2].Text.Text != "tail" {
		t.Fatalf("text blocks=%#v", output.Content)
	}
	call := output.Content[3].ToolCall
	if call == nil || call.Name != "lookup" || call.ThoughtSignature == nil || *call.ThoughtSignature != "tool-sig" {
		t.Fatalf("tool call=%#v", call)
	}
	args, _ := json.Marshal(call.Arguments)
	if string(args) != `{"query":"x"}` {
		t.Fatalf("tool arguments=%s", args)
	}
	if output.StopReason != StopReasonToolUse || output.Usage.Input != 10 || output.Usage.Output != 7 || output.Usage.TotalTokens != 17 {
		t.Fatalf("stop=%q usage=%#v", output.StopReason, output.Usage)
	}
}

func TestGoogleStreamRejectsOverflowingUsageCounts(t *testing.T) {
	writer, _ := NewAssistantMessageEventStream()
	state := NewGoogleStreamState()
	output := AssistantMessage{}
	model := Model{}
	chunk, err := parseJSONWithRepair(`{"usageMetadata":{"totalTokenCount":18446744073709551616}}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.HandleChunk(chunk, &model, &output, writer); err != nil {
		t.Fatal(err)
	}
	if output.Usage.TotalTokens != 0 {
		t.Fatalf("overflowing count must be ignored: %#v", output.Usage)
	}
}

func TestGoogleStreamToolCallDeltaPreservesArgumentJSON(t *testing.T) {
	writer, stream := NewAssistantMessageEventStream()
	state := NewGoogleStreamState()
	output := InitialAssistantMessage("google-generative-ai", "google", "gemini")
	chunk, err := parseJSONWithRepair(`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call-1","name":"render","args":{"html":"<b>hello</b>"}}}]}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.HandleChunk(chunk, &Model{}, &output, writer); err != nil {
		t.Fatal(err)
	}
	writer.End(&output)
	events := stream.Collect()
	if len(events) != 3 {
		t.Fatalf("events: %#v", events)
	}
	delta := (AssistantMessageEventExt{Event: events[1]}).Delta()
	if delta == nil {
		t.Fatal("missing tool call delta")
	}
	if *delta != `{"html":"<b>hello</b>"}` {
		t.Fatalf("delta: %q", *delta)
	}
}
