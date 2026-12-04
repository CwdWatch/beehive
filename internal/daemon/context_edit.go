package daemon

import (
	"bytes"
	"encoding/json"
	"fmt"
)

type contextJSONField struct {
	key   string
	value json.RawMessage
}

func orderedObject(raw json.RawMessage) ([]contextJSONField, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	fields := make([]contextJSONField, 0)
	for decoder.More() {
		token, err = decoder.Token()
		if err != nil {
			return nil, false
		}
		key, ok := token.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		found := false
		for i := range fields {
			if fields[i].key == key {
				fields[i].value = value
				found = true
				break
			}
		}
		if !found {
			fields = append(fields, contextJSONField{key, value})
		}
	}
	if _, err = decoder.Token(); err != nil {
		return nil, false
	}
	if decoder.Decode(new(any)) == nil {
		return nil, false
	}
	return fields, true
}
func contextField(fields []contextJSONField, key string) (json.RawMessage, bool) {
	for _, f := range fields {
		if f.key == key {
			return f.value, true
		}
	}
	return nil, false
}
func putContextField(fields *[]contextJSONField, key string, value any) {
	if _, ok := contextField(*fields, key); ok {
		return
	}
	encoded, err := json.Marshal(value)
	if err == nil {
		*fields = append(*fields, contextJSONField{key, encoded})
	}
}
func writeContextObject(fields []contextJSONField) json.RawMessage {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(f.key)
		out.Write(key)
		out.WriteByte(':')
		out.Write(f.value)
	}
	out.WriteByte('}')
	return out.Bytes()
}

// ContextMessageDefaults applies the same defaults as the daemon's set_session_context path.
func ContextMessageDefaults(raw json.RawMessage, model map[string]any, now uint64) json.RawMessage {
	fields, ok := orderedObject(raw)
	if !ok {
		return raw
	}
	putContextField(&fields, "timestamp", now)
	var role string
	if v, ok := contextField(fields, "role"); ok {
		_ = json.Unmarshal(v, &role)
	}
	if role == "system" {
		for i := range fields {
			if fields[i].key == "role" {
				fields[i].value = json.RawMessage(`"custom"`)
			}
		}
		putContextField(&fields, "customType", "system")
		putContextField(&fields, "display", true)
		role = "custom"
	}
	if role == "assistant" {
		if content, ok := contextField(fields, "content"); ok {
			var text string
			if json.Unmarshal(content, &text) == nil {
				value, _ := json.Marshal([]map[string]any{{"type": "text", "text": text}})
				for i := range fields {
					if fields[i].key == "content" {
						fields[i].value = value
					}
				}
			}
		}
		for _, name := range []string{"api", "provider", "model"} {
			src := name
			if name == "model" {
				src = "id"
			}
			value := any("")
			if model != nil && model[src] != nil {
				value = model[src]
			}
			putContextField(&fields, name, value)
		}
		putContextField(&fields, "usage", map[string]any{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "totalTokens": 0, "cost": map[string]int{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0, "total": 0}})
		var blocks []struct {
			Type string `json:"type"`
		}
		content, _ := contextField(fields, "content")
		_ = json.Unmarshal(content, &blocks)
		reason := "stop"
		for _, b := range blocks {
			if b.Type == "toolCall" {
				reason = "toolUse"
				break
			}
		}
		putContextField(&fields, "stopReason", reason)
	} else if role == "toolResult" {
		putContextField(&fields, "isError", false)
	}
	return writeContextObject(fields)
}

// ContextEditUnavailableError is the stable state error for edits during a turn or compaction.
func ContextEditUnavailableError(busy, compacting bool) error {
	if busy || compacting {
		return fmt.Errorf("Cannot edit the context while a turn or compaction is running")
	}
	return nil
}
