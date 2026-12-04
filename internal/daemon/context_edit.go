package daemon

import "encoding/json"

// ContextMessageDefaults fills fields omitted from hand-authored session messages.
// Existing fields are left unchanged so edited context can round-trip persisted messages.
func ContextMessageDefaults(raw json.RawMessage, model map[string]any, now uint64) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return raw
	}
	put := func(key string, value any) {
		if _, ok := fields[key]; !ok {
			b, _ := json.Marshal(value)
			fields[key] = b
		}
	}
	var role string
	_ = json.Unmarshal(fields["role"], &role)
	put("timestamp", now)
	if role == "system" {
		role = "custom"
		fields["role"] = json.RawMessage(`"custom"`)
		put("customType", "system")
		put("display", true)
	}
	switch role {
	case "assistant":
		var text string
		if json.Unmarshal(fields["content"], &text) == nil {
			fields["content"], _ = json.Marshal([]map[string]any{{"type": "text", "text": text}})
		}
		for _, field := range []string{"api", "provider", "model"} {
			value := any("")
			source := field
			if field == "model" {
				source = "id"
			}
			if model != nil && model[source] != nil {
				value = model[source]
			}
			put(field, value)
		}
		put("usage", map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0, "cost": map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}})
		var blocks []map[string]json.RawMessage
		tools := false
		if json.Unmarshal(fields["content"], &blocks) == nil {
			for _, b := range blocks {
				var typ string
				_ = json.Unmarshal(b["type"], &typ)
				if typ == "toolCall" {
					tools = true
					break
				}
			}
		}
		if tools {
			put("stopReason", "toolUse")
		} else {
			put("stopReason", "stop")
		}
	case "toolResult":
		put("isError", false)
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}
