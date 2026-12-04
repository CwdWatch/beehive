package types

import (
	"encoding/json"
	"strings"
)

func CalculateContextTokens(v json.RawMessage) uint64 {
	var m map[string]any
	_ = json.Unmarshal(v, &m)
	if n, ok := m["totalTokens"].(float64); ok && n > 0 {
		return uint64(n)
	}
	var s uint64
	for _, k := range []string{"input", "output", "cacheRead", "cacheWrite"} {
		if n, ok := m[k].(float64); ok && n > 0 {
			s += uint64(n)
		}
	}
	return s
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
	var content any
	_ = json.Unmarshal(m["content"], &content)
	chars := 0
	if s, ok := content.(string); ok && (role == "user" || role == "custom" || role == "toolResult") {
		chars = len([]rune(s))
	}
	if arr, ok := content.([]any); ok {
		for _, x := range arr {
			b, _ := json.Marshal(x)
			var q map[string]any
			_ = json.Unmarshal(b, &q)
			typ, _ := q["type"].(string)
			switch typ {
			case "text":
				if s, ok := q["text"].(string); ok {
					chars += len([]rune(s))
				}
			case "thinking":
				if s, ok := q["thinking"].(string); ok {
					chars += len([]rune(s))
				}
			case "toolCall":
				if s, ok := q["name"].(string); ok {
					chars += len([]rune(s))
				}
				if a, ok := q["arguments"]; ok {
					z, _ := json.Marshal(a)
					chars += len([]rune(string(z)))
				}
			case "image":
				chars += 4800
			case "video":
				chars += int(VideoEstimatedTokens * 4)
			}
		}
	}
	_ = strings.Builder{}
	return uint64((chars + 3) / 4)
}
