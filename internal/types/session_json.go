package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

var knownEntryTypes = map[string]bool{"message": true, "tool_started": true, "tool_progress": true, "thinking_level_change": true, "service_tier_change": true, "model_change": true, "compaction": true, "branch_summary": true, "custom": true, "child_usage_attributed": true, "label": true, "session_info": true, "session_state": true, "git_state": true, "custom_message": true, "session": true}

func (f *FileEntry) UnmarshalJSON(b []byte) error {
	var o OrderedObject
	if e := json.Unmarshal(b, &o); e != nil {
		return fmt.Errorf("session entry must be a JSON object: %w", e)
	}
	f.Fields = o
	get := func(k string) string { var s string; _ = json.Unmarshal(o.Values[k], &s); return s }
	f.Type = get("type")
	if f.Type == "message" {
		var msg AgentMessage
		if raw := o.Values["message"]; len(raw) > 0 && json.Unmarshal(raw, &msg) == nil {
			encoded, err := json.Marshal(msg)
			if err == nil {
				o.Set("message", encoded)
				f.Fields = o
			}
		}
	}
	f.ID = get("id")
	f.Timestamp = get("timestamp")
	var par string
	if json.Unmarshal(o.Values["parentId"], &par) == nil {
		f.ParentID = &par
	}
	f.Unknown = !knownEntryTypes[f.Type] || !validFileEntry(f.Type, o.Values)
	if f.Type == "session" && (f.ID == "" || f.ID == "." || f.ID == ".." || strings.ContainsAny(f.ID, "/\\:")) {
		f.Unknown = true
	}
	return nil
}
func (f FileEntry) MarshalJSON() ([]byte, error) {
	if f.Fields.Values == nil {
		return nil, fmt.Errorf("file entry has no raw fields")
	}
	b, err := json.Marshal(f.Fields)
	if err != nil {
		return nil, err
	}
	if f.Unknown {
		return b, nil
	}
	return canonicalFileEntry(b), nil
}
func (f FileEntry) ParentEntryID() *string { return f.ParentID }
func (f FileEntry) EntryID() *string {
	if f.ID == "" {
		return nil
	}
	return &f.ID
}
func (f FileEntry) TimestampValue() string { return f.Timestamp }
func (a *AgentMessage) UnmarshalJSON(b []byte) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(b, &m); e != nil {
		return e
	}
	if len(m) == 0 {
		return fmt.Errorf("agent message must be object")
	}
	if e := json.Unmarshal(m["role"], &a.Role); e != nil {
		return e
	}
	switch a.Role {
	case "user", "assistant", "toolResult", "bashExecution", "custom", "branchSummary", "compactionSummary":
		if a.Role == "custom" && len(m["timestamp"]) == 0 {
			var o OrderedObject
			if err := json.Unmarshal(b, &o); err != nil {
				return err
			}
			stamp, _ := json.Marshal(uint64(time.Now().UnixMilli()))
			o.Set("timestamp", stamp)
			b, _ = json.Marshal(o)
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
		}
		if !validAgentMessage(a.Role, m) {
			return fmt.Errorf("invalid %s message payload", a.Role)
		}
		a.Raw = append(a.Raw[:0], b...)
		return nil
	default:
		return fmt.Errorf("unknown message role %q", a.Role)
	}
}
func (a AgentMessage) MarshalJSON() ([]byte, error) {
	if len(a.Raw) > 0 {
		if order, ok := agentMessageOrder[a.Role]; ok {
			return reorderJSON(a.Raw, order), nil
		}
		return a.Raw, nil
	}
	return nil, fmt.Errorf("agent message has no raw fields")
}

func validFileEntry(kind string, m map[string]json.RawMessage) bool {
	has := func(k string) bool { return len(m[k]) > 0 && string(m[k]) != "null" }
	switch kind {
	case "session":
		var id, timestamp, cwd string
		return json.Unmarshal(m["id"], &id) == nil && id != "" && !strings.ContainsAny(id, "/\\:") && id != "." && id != ".." && json.Unmarshal(m["timestamp"], &timestamp) == nil && json.Unmarshal(m["cwd"], &cwd) == nil
	case "message":
		var msg map[string]json.RawMessage
		if json.Unmarshal(m["message"], &msg) != nil || msg == nil {
			return false
		}
		var role string
		if json.Unmarshal(msg["role"], &role) != nil {
			return false
		}
		return validAgentMessage(role, msg)
	case "tool_started":
		return has("toolCallId") && has("toolName") && has("args")
	case "tool_progress":
		return has("toolCallId") && has("toolName") && has("elapsedMs")
	case "thinking_level_change":
		return has("thinkingLevel")
	case "service_tier_change":
		return true
	case "model_change":
		return has("provider") && has("modelId")
	case "compaction":
		return has("summary") && has("firstKeptEntryId") && has("tokensBefore")
	case "branch_summary":
		return has("fromId") && has("summary")
	case "custom":
		return has("customType")
	case "child_usage_attributed":
		return has("targetId") && has("childUsage") && has("aggregateUsage")
	case "label":
		return has("targetId")
	case "session_info":
		return true
	case "session_state":
		var s map[string]json.RawMessage
		if json.Unmarshal(m["state"], &s) != nil {
			return false
		}
		var status string
		if json.Unmarshal(s["status"], &status) != nil {
			return false
		}
		return status == "active" || status == "archived" || status == "crash"
	case "git_state":
		return has("git")
	case "custom_message":
		return has("customType") && has("content") && has("display")
	default:
		return false
	}
}
func hasNested(m map[string]json.RawMessage, k string) bool {
	return len(m[k]) > 0 && string(m[k]) != "null"
}

func validAgentMessage(role string, m map[string]json.RawMessage) bool {
	has := func(k string) bool { return len(m[k]) > 0 && string(m[k]) != "null" }
	isString := func(k string) bool { var s string; return has(k) && json.Unmarshal(m[k], &s) == nil }
	isBool := func(k string) bool { var b bool; return has(k) && json.Unmarshal(m[k], &b) == nil }
	isNumber := func(k string) bool {
		var n json.Number
		d := json.NewDecoder(strings.NewReader(string(m[k])))
		d.UseNumber()
		var v any
		return has(k) && d.Decode(&v) == nil && (nString(v, &n))
	}
	switch role {
	case "user":
		return has("content") && isNumber("timestamp")
	case "assistant":
		return validAssistantBlocks(m["content"]) && isString("api") && isString("provider") && isString("model") && validUsage(m["usage"]) && validStopReason(m["stopReason"]) && isNumber("timestamp")
	case "toolResult":
		return isString("toolCallId") && validUserBlocks(m["content"]) && isBool("isError") && isNumber("timestamp")
	case "bashExecution":
		return isString("command") && isString("output") && isBool("cancelled") && isBool("truncated") && isNumber("timestamp")
	case "custom":
		return isString("customType") && has("content") && isBool("display") && isNumber("timestamp")
	case "branchSummary":
		return isString("summary") && isString("fromId") && isNumber("timestamp")
	case "compactionSummary":
		return isString("summary") && isNumber("tokensBefore") && isNumber("timestamp")
	default:
		return false
	}
}
func nString(v any, out *json.Number) bool {
	n, ok := v.(json.Number)
	if ok {
		*out = n
		return true
	}
	return false
}

func validUserContent(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	if raw[0] == '"' {
		var s string
		return json.Unmarshal(raw, &s) == nil
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		var typ string
		if len(b["type"]) == 0 {
			continue
		}
		if json.Unmarshal(b["type"], &typ) != nil {
			continue
		}
		switch typ {
		case "text":
			var s string
			if json.Unmarshal(b["text"], &s) != nil {
				return false
			}
		case "image":
			var data, mime string
			if json.Unmarshal(b["data"], &data) != nil || json.Unmarshal(b["mimeType"], &mime) != nil {
				return false
			}
		case "video":
			continue // malformed video blocks fall back to raw content
		default:
			continue // unknown block kinds are preserved verbatim
		}
	}
	return true
}

func validStopReason(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	switch s {
	case "stop", "length", "toolUse", "tool_calls", "error", "aborted":
		return true
	}
	return false
}
func validUsage(raw json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return false
	}
	for _, k := range []string{"input", "output", "cacheRead", "cacheWrite", "totalTokens"} {
		var n json.Number
		d := json.NewDecoder(strings.NewReader(string(m[k])))
		d.UseNumber()
		var v any
		if len(m[k]) == 0 || d.Decode(&v) != nil || nString(v, &n) == false {
			return false
		}
	}
	var cost map[string]json.RawMessage
	if json.Unmarshal(m["cost"], &cost) != nil || cost == nil {
		return false
	}
	for _, k := range []string{"input", "output", "cacheRead", "cacheWrite", "total"} {
		var x float64
		if json.Unmarshal(cost[k], &x) != nil {
			return false
		}
	}
	return true
}
func validAssistantBlocks(raw json.RawMessage) bool {
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		var x AssistantContentBlock
		if json.Unmarshal(b, &x) != nil {
			return false
		}
	}
	return true
}
func validUserBlocks(raw json.RawMessage) bool {
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return false
	}
	for _, b := range blocks {
		var x UserContentBlock
		if json.Unmarshal(b, &x) != nil {
			return false
		}
		if x.Type == "" && len(x.Raw) == 0 {
			return false
		}
	}
	return true
}
