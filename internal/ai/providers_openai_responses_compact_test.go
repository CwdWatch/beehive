package ai

import (
	"encoding/json"
	"testing"
)

func TestOpenAIResponsesCompactionHelpers(t *testing.T) {
	body := map[string]any{"input": []any{map[string]any{"role": "user"}}}
	AppendCompactionTrigger(body)
	input := body["input"].([]any)
	if len(input) != 2 || input[1].(map[string]any)["type"] != "compaction_trigger" {
		t.Fatalf("trigger not appended: %#v", body)
	}
	events := []map[string]any{{"type": "response.output_item.done", "item": map[string]any{"type": "compaction", "encrypted_content": "opaque"}}}
	raw, ok := ExtractCompactionItem(events)
	if !ok {
		t.Fatal("compaction not found")
	}
	var item map[string]any
	if err := json.Unmarshal(raw, &item); err != nil || item["type"] != "compaction" {
		t.Fatalf("bad item: %s %v", raw, err)
	}
	inputTokens, outputTokens := CompactionTokenUsage([]map[string]any{{"response": map[string]any{"usage": map[string]any{"input_tokens": float64(14), "output_tokens": float64(6)}}}})
	if inputTokens != 14 || outputTokens != 6 {
		t.Fatalf("usage %d/%d", inputTokens, outputTokens)
	}
}

func TestCompactionTokenUsageUsesLastPresentUsage(t *testing.T) {
	events := []map[string]any{
		{"response": map[string]any{"usage": map[string]any{"input_tokens": float64(14), "output_tokens": float64(6)}}},
		{"response": map[string]any{"usage": nil}},
		{"response": map[string]any{}},
	}
	input, output := CompactionTokenUsage(events)
	if input != 0 || output != 0 {
		t.Fatalf("usage = %d/%d, want 0/0", input, output)
	}
}
