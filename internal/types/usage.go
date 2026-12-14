package types

import (
	"encoding/json"
	"unicode/utf8"
)

func CalculateContextTokens(v json.RawMessage) uint64 {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(v, &m)
	var total uint64
	if json.Unmarshal(m["totalTokens"], &total) == nil && total > 0 {
		return total
	}
	var sum uint64
	for _, k := range []string{"input", "output", "cacheRead", "cacheWrite"} {
		var n uint64
		if json.Unmarshal(m[k], &n) == nil {
			sum += n
		}
	}
	return sum
}
func ValidAssistantUsage(v json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(v, &m)
	var role, stop string
	_ = json.Unmarshal(m["role"], &role)
	_ = json.Unmarshal(m["stopReason"], &stop)
	if role != "assistant" || stop == "aborted" || stop == "error" || len(m["usage"]) == 0 || CalculateContextTokens(m["usage"]) == 0 {
		return nil
	}
	return m["usage"]
}
func EstimateTokens(v json.RawMessage) uint64 {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(v, &m)
	var role string
	_ = json.Unmarshal(m["role"], &role)
	var text string
	chars := 0
	if (role == "user" || role == "custom" || role == "toolResult") && json.Unmarshal(m["content"], &text) == nil {
		chars = utf8.RuneCountInString(text)
	}
	var blocks []json.RawMessage
	if json.Unmarshal(m["content"], &blocks) == nil {
		for _, block := range blocks {
			var q map[string]json.RawMessage
			_ = json.Unmarshal(block, &q)
			var typ string
			_ = json.Unmarshal(q["type"], &typ)
			switch typ {
			case "text":
				var text string
				_ = json.Unmarshal(q["text"], &text)
				chars += utf8.RuneCountInString(text)
			case "thinking":
				var thinking string
				_ = json.Unmarshal(q["thinking"], &thinking)
				chars += utf8.RuneCountInString(thinking)
			case "toolCall":
				var name string
				_ = json.Unmarshal(q["name"], &name)
				chars += utf8.RuneCountInString(name)
				if args := q["arguments"]; len(args) != 0 {
					if encoded, err := NormalizeSerdeJSONValue(args); err == nil {
						chars += utf8.RuneCount(LiteralSerdeJSONEscapes(encoded))
					}
				}
			case "image":
				chars += 4800
			case "video":
				chars += int(VideoEstimatedTokens * 4)
			case "audio", "file":
				chars += int(DocumentEstimatedTokens * 4)
			}
		}
	}
	return uint64((chars + 3) / 4)
}
