package ai

import "encoding/json"

func AppendCompactionTrigger(body map[string]any) {
	if input, ok := body["input"].([]any); ok {
		body["input"] = append(input, map[string]any{"type": "compaction_trigger"})
	}
}
func ExtractCompactionItem(events []map[string]any) (json.RawMessage, bool) {
	for _, event := range events {
		if event["type"] != "response.output_item.done" {
			continue
		}
		item, ok := event["item"].(map[string]any)
		if !ok || item["type"] != "compaction" {
			continue
		}
		raw, err := json.Marshal(item)
		if err == nil {
			return raw, true
		}
	}
	return nil, false
}
func CompactionTokenUsage(events []map[string]any) (input, output uint64) {
	for _, event := range events {
		response, ok := event["response"].(map[string]any)
		if !ok {
			continue
		}
		usage, ok := response["usage"].(map[string]any)
		if !ok {
			continue
		}
		input, _ = usage["input_tokens"].(uint64)
		output, _ = usage["output_tokens"].(uint64)
		if n, ok := usage["input_tokens"].(float64); ok {
			input = uint64(n)
		}
		if n, ok := usage["output_tokens"].(float64); ok {
			output = uint64(n)
		}
	}
	return
}
