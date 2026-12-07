package ai

import (
	"encoding/json"
	"strconv"
)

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
		var raw json.RawMessage
		switch item := event["item"].(type) {
		case json.RawMessage:
			raw = item
		case map[string]any:
			var err error
			raw, err = json.Marshal(item)
			if err != nil {
				continue
			}
		default:
			continue
		}
		var item struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &item) == nil && item.Type == "compaction" {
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
		rawUsage, ok := response["usage"]
		if !ok {
			continue
		}
		usage, _ := rawUsage.(map[string]any)
		input = compactionTokenCount(usage["input_tokens"])
		output = compactionTokenCount(usage["output_tokens"])
	}
	return
}

func compactionTokenCount(value any) uint64 {
	switch n := value.(type) {
	case uint64:
		return n
	case uint:
		return uint64(n)
	case int:
		if n >= 0 {
			return uint64(n)
		}
	case int64:
		if n >= 0 {
			return uint64(n)
		}
	case float64:
		if n >= 0 && n == float64(uint64(n)) {
			return uint64(n)
		}
	case json.Number:
		v, err := strconv.ParseUint(string(n), 10, 64)
		if err == nil {
			return v
		}
	}
	return 0
}
