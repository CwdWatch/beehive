package types

import "encoding/json"

var fileEntryOrder = map[string][]string{
	"session":                {"type", "version", "id", "timestamp", "cwd", "parentSession", "rlmDepth", "git"},
	"message":                {"type", "message", "id", "parentId", "timestamp"},
	"tool_started":           {"type", "toolCallId", "toolName", "args", "id", "parentId", "timestamp"},
	"tool_progress":          {"type", "toolCallId", "toolName", "elapsedMs", "id", "parentId", "timestamp"},
	"thinking_level_change":  {"type", "thinkingLevel", "id", "parentId", "timestamp"},
	"service_tier_change":    {"type", "serviceTier", "id", "parentId", "timestamp"},
	"model_change":           {"type", "provider", "modelId", "id", "parentId", "timestamp"},
	"compaction":             {"type", "summary", "firstKeptEntryId", "tokensBefore", "details", "fromHook", "customInstructions", "usage", "harnessDigest", "harnessStateFingerprint", "remote", "id", "parentId", "timestamp"},
	"branch_summary":         {"type", "fromId", "summary", "details", "fromHook", "usage", "id", "parentId", "timestamp"},
	"custom":                 {"type", "customType", "data", "id", "parentId", "timestamp"},
	"child_usage_attributed": {"type", "targetId", "childUsage", "aggregateUsage", "origin", "id", "parentId", "timestamp"},
	"label":                  {"type", "targetId", "label", "id", "parentId", "timestamp"},
	"session_info":           {"type", "name", "id", "parentId", "timestamp"},
	"session_state":          {"type", "state", "id", "parentId", "timestamp"},
	"git_state":              {"type", "git", "id", "parentId", "timestamp"},
	"custom_message":         {"type", "customType", "content", "details", "display", "id", "parentId", "timestamp"},
}
var agentMessageOrder = map[string][]string{
	"user":              {"role", "content", "timestamp"},
	"assistant":         {"role", "content", "api", "provider", "model", "responseModel", "responseId", "diagnostics", "usage", "stopReason", "stopReasonRaw", "errorMessage", "timestamp"},
	"toolResult":        {"role", "toolCallId", "toolName", "content", "details", "isError", "timestamp"},
	"bashExecution":     {"role", "command", "output", "exitCode", "cancelled", "truncated", "fullOutputPath", "timestamp", "excludeFromContext"},
	"custom":            {"role", "customType", "content", "details", "display", "timestamp"},
	"branchSummary":     {"role", "fromId", "summary", "details", "fromHook", "usage", "timestamp"},
	"compactionSummary": {"role", "summary", "tokensBefore", "retainedMessageCount", "customInstructions", "harnessDigest", "harnessStateFingerprint", "remote", "timestamp"},
}

func reorderJSON(raw json.RawMessage, order []string) json.RawMessage {
	var o OrderedObject
	if json.Unmarshal(raw, &o) != nil {
		return raw
	}
	n := NewOrderedObject()
	for _, k := range order {
		if v, ok := o.Values[k]; ok {
			n.Set(k, v)
		}
	}
	known := map[string]bool{}
	for _, k := range order {
		known[k] = true
	}
	for _, k := range o.Keys {
		if !known[k] {
			n.Set(k, o.Values[k])
		}
	}
	b, e := json.Marshal(n)
	if e != nil {
		return raw
	}
	return b
}
func canonicalFileEntry(raw json.RawMessage) json.RawMessage {
	var o OrderedObject
	if json.Unmarshal(raw, &o) != nil {
		return raw
	}
	var typ string
	_ = json.Unmarshal(o.Values["type"], &typ)
	order, ok := fileEntryOrder[typ]
	if !ok {
		return raw
	}
	if typ == "session" {
		var header SessionHeader
		if json.Unmarshal(raw, &header) == nil {
			delete(header.Rest.Values, "type")
			b, err := json.Marshal(header)
			if err == nil {
				var fields OrderedObject
				if json.Unmarshal(b, &fields) == nil {
					out := NewOrderedObject()
					out.Set("type", json.RawMessage(`"session"`))
					for _, key := range fields.Keys {
						out.Set(key, fields.Values[key])
					}
					b, err = json.Marshal(out)
					if err == nil {
						return b
					}
				}
			}
		}
	}
	if typ == "custom" {
		// The flattened payload's rest map includes base fields; serde then emits
		// the flattened base separately, including nulls for missing fields.
		out := []byte(`{"type":"custom"`)
		appendField := func(key string, value json.RawMessage) {
			encodedKey, _ := json.Marshal(key)
			out = append(out, ',')
			out = append(out, encodedKey...)
			out = append(out, ':')
			out = append(out, value...)
		}
		appendField("customType", o.Values["customType"])
		if data, exists := o.Values["data"]; exists && string(data) != "null" {
			if normalized, err := NormalizeSerdeJSONValue(data); err == nil {
				data = normalized
			}
			appendField("data", data)
		}
		for _, key := range o.Keys {
			if key != "type" && key != "customType" && key != "data" {
				value := o.Values[key]
				if normalized, err := NormalizeSerdeJSONValue(value); err == nil {
					value = normalized
				}
				appendField(key, value)
			}
		}
		for _, key := range []string{"id", "parentId", "timestamp"} {
			value, exists := o.Values[key]
			if !exists {
				value = json.RawMessage("null")
			}
			appendField(key, value)
		}
		return append(out, '}')
	}
	if typ == "compaction" {
		for _, key := range []string{"details", "fromHook", "customInstructions", "usage", "harnessDigest", "harnessStateFingerprint", "remote"} {
			if string(o.Values[key]) == "null" {
				delete(o.Values, key)
			}
		}
		for _, key := range []string{"id", "parentId", "timestamp"} {
			if _, exists := o.Values[key]; !exists {
				o.Set(key, json.RawMessage("null"))
			}
		}
		b, err := json.Marshal(o)
		if err == nil {
			return reorderJSON(b, order)
		}
	}
	if typ == "model_change" {
		if _, exists := o.Values["parentId"]; !exists {
			o.Set("parentId", json.RawMessage("null"))
			if b, err := json.Marshal(o); err == nil {
				return reorderJSON(b, order)
			}
		}
	}
	if typ == "label" || typ == "session_info" {
		known := make(map[string]bool, len(order))
		for _, key := range order {
			known[key] = true
		}
		for _, key := range o.Keys {
			if known[key] {
				continue
			}
			if normalized, err := NormalizeSerdeJSONValue(o.Values[key]); err == nil {
				o.Values[key] = normalized
			}
		}
		optional := "label"
		if typ == "session_info" {
			optional = "name"
		}
		if string(o.Values[optional]) == "null" {
			delete(o.Values, optional)
		}
		for _, key := range []string{"id", "parentId", "timestamp"} {
			if _, exists := o.Values[key]; !exists {
				o.Set(key, json.RawMessage("null"))
			}
		}
		b, err := json.Marshal(o)
		if err == nil {
			return reorderJSON(b, order)
		}
	}
	if typ == "message" {
		if v, ok := o.Values["message"]; ok {
			var m map[string]json.RawMessage
			_ = json.Unmarshal(v, &m)
			var role string
			_ = json.Unmarshal(m["role"], &role)
			if ord, yes := agentMessageOrder[role]; yes {
				o.Set("message", reorderJSON(v, ord))
			}
		}
	}
	return reorderJSON(raw, order)
}
