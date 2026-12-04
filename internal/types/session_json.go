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
	return json.Marshal(f.Fields)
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
		}
		a.Raw = append(a.Raw[:0], b...)
		return nil
	default:
		return fmt.Errorf("unknown message role %q", a.Role)
	}
}
func (a AgentMessage) MarshalJSON() ([]byte, error) {
	if len(a.Raw) > 0 {
		return a.Raw, nil
	}
	return nil, fmt.Errorf("agent message has no raw fields")
}

func validFileEntry(kind string, m map[string]json.RawMessage) bool {
	has := func(k string) bool { return len(m[k]) > 0 && string(m[k]) != "null" }
	switch kind {
	case "session":
		return has("id") && has("timestamp") && has("cwd")
	case "message":
		var msg map[string]json.RawMessage
		if json.Unmarshal(m["message"], &msg) != nil || msg == nil {
			return false
		}
		var role string
		if json.Unmarshal(msg["role"], &role) != nil {
			return false
		}
		switch role {
		case "user":
			return hasNested(msg, "content") && hasNested(msg, "timestamp")
		case "assistant":
			return hasNested(msg, "content") && hasNested(msg, "api") && hasNested(msg, "provider") && hasNested(msg, "model") && hasNested(msg, "usage") && hasNested(msg, "stopReason") && hasNested(msg, "timestamp")
		case "toolResult":
			return hasNested(msg, "toolCallId") && hasNested(msg, "content") && hasNested(msg, "isError") && hasNested(msg, "timestamp")
		case "custom":
			return hasNested(msg, "customType") && hasNested(msg, "content") && hasNested(msg, "display")
		default:
			return role == "bashExecution" || role == "branchSummary" || role == "compactionSummary"
		}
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
