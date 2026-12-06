package types

import (
	"bytes"
	"encoding/json"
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
					var buf bytes.Buffer
					encoder := json.NewEncoder(&buf)
					encoder.SetEscapeHTML(false)
					_ = encoder.Encode(a)
					z := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
					// encoding/json escapes these two Unicode characters even with
					// HTML escaping disabled; serde_json writes them as characters.
					for i := 0; i < len(z); i++ {
						if z[i] == '\\' && i+1 < len(z) {
							if bytes.HasPrefix(z[i:], []byte(`\u2028`)) || bytes.HasPrefix(z[i:], []byte(`\u2029`)) {
								chars++
								i += 5
								continue
							}
							chars += 2
							i++
							continue
						}
						if z[i]&0xc0 != 0x80 {
							chars++
						}
					}
				}
			case "image":
				chars += 4800
			case "video":
				chars += int(VideoEstimatedTokens * 4)
			}
		}
	}
	return uint64((chars + 3) / 4)
}
