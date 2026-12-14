package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

var knownEntryTypes = map[string]bool{"message": true, "tool_started": true, "tool_progress": true, "thinking_level_change": true, "service_tier_change": true, "model_change": true, "compaction": true, "branch_summary": true, "custom": true, "child_usage_attributed": true, "label": true, "session_info": true, "session_state": true, "git_state": true, "custom_message": true, "session": true}

func (f *FileEntry) UnmarshalJSON(b []byte) error {
	if err := ValidateSerdeJSONNumbers(b); err != nil {
		return err
	}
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
	if raw, ok := o.Values["parentId"]; ok && string(raw) != "null" && json.Unmarshal(raw, &par) == nil {
		f.ParentID = &par
	}
	f.Unknown = !knownEntryTypes[f.Type] || !validFileEntry(f.Type, o.Values)
	if f.Type == "session" && !validSessionID(f.ID) {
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
	if raw, ok := f.Fields.Values["id"]; ok && string(raw) != "null" {
		var id string
		if json.Unmarshal(raw, &id) == nil {
			return &id
		}
		return nil
	}
	if f.Fields.Values == nil && f.ID != "" {
		return &f.ID
	}
	return nil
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
		return jsonStringValue(m["id"], &id) && id != "" && !strings.ContainsAny(id, "/\\:") && id != "." && id != ".." && jsonStringValue(m["timestamp"], &timestamp) && jsonStringValue(m["cwd"], &cwd) && validOptionalUint32(m, "version") && validOptionalString(m, "parentSession") && validOptionalUint64(m, "rlmDepth") && validOptionalGit(m, "git")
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
		return isStringObjectField(m, "toolCallId") && isStringObjectField(m, "toolName") && len(m["args"]) > 0
	case "tool_progress":
		return isStringObjectField(m, "toolCallId") && isStringObjectField(m, "toolName") && isUintObjectField(m, "elapsedMs")
	case "thinking_level_change":
		return isStringObjectField(m, "thinkingLevel")
	case "service_tier_change":
		if !has("serviceTier") {
			return true
		}
		if string(m["serviceTier"]) == "null" {
			return true
		}
		var v string
		if json.Unmarshal(m["serviceTier"], &v) != nil {
			return false
		}
		return v == "auto" || v == "default" || v == "flex" || v == "scale" || v == "priority"
	case "model_change":
		return isStringObjectField(m, "provider") && isStringObjectField(m, "modelId")
	case "compaction":
		var fromHook *bool
		var remote map[string]json.RawMessage
		remoteValid := len(m["remote"]) == 0 || string(m["remote"]) == "null" ||
			(json.Unmarshal(m["remote"], &remote) == nil && remote != nil && isStringObjectField(remote, "provider") && isStringObjectField(remote, "model") && len(remote["payload"]) > 0)
		usageValid := len(m["usage"]) == 0 || string(m["usage"]) == "null"
		if !usageValid && validUsage(m["usage"]) {
			var usage map[string]json.RawMessage
			if json.Unmarshal(m["usage"], &usage) == nil {
				usageValid = true
				for _, key := range []string{"input", "output", "cacheRead", "cacheWrite", "totalTokens"} {
					usageValid = usageValid && isUintObjectField(usage, key)
				}
			}
		}
		return isStringObjectField(m, "summary") && isStringObjectField(m, "firstKeptEntryId") && isUintObjectField(m, "tokensBefore") &&
			(len(m["fromHook"]) == 0 || json.Unmarshal(m["fromHook"], &fromHook) == nil) &&
			validOptionalString(m, "customInstructions") && validOptionalString(m, "harnessDigest") && validOptionalString(m, "harnessStateFingerprint") &&
			validOptionalString(m, "id") && validOptionalString(m, "parentId") && validOptionalString(m, "timestamp") && remoteValid &&
			usageValid
	case "branch_summary":
		return isStringObjectField(m, "fromId") && isStringObjectField(m, "summary") && (len(m["usage"]) == 0 || string(m["usage"]) == "null" || validUsage(m["usage"]))
	case "custom":
		return isStringObjectField(m, "customType") && validOptionalString(m, "id") && validOptionalString(m, "parentId") && validOptionalString(m, "timestamp")
	case "child_usage_attributed":
		return isStringObjectField(m, "targetId") && validUsage(m["childUsage"]) && validUsage(m["aggregateUsage"])
	case "label":
		return isStringObjectField(m, "targetId") && validOptionalString(m, "label") && validOptionalString(m, "id") && validOptionalString(m, "parentId") && validOptionalString(m, "timestamp")
	case "session_info":
		return len(m["name"]) == 0 || string(m["name"]) == "null" || isStringObjectField(m, "name")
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
		return validGitObject(m["git"])
	case "custom_message":
		var display bool
		return isStringObjectField(m, "customType") && validUserContent(m["content"]) && len(m["display"]) > 0 && string(m["display"]) != "null" && json.Unmarshal(m["display"], &display) == nil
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
		return validUserContent(m["content"]) && isUintObjectField(m, "timestamp")
	case "assistant":
		return validAssistantBlocks(m["content"]) && isString("api") && isString("provider") && isString("model") && validUsage(m["usage"]) && validStopReason(m["stopReason"]) && isNumber("timestamp")
	case "toolResult":
		return isString("toolCallId") && validUserBlocks(m["content"]) && isBool("isError") && isNumber("timestamp")
	case "bashExecution":
		return isString("command") && isString("output") && isBool("cancelled") && isBool("truncated") && isNumber("timestamp")
	case "custom":
		return isString("customType") && validUserContent(m["content"]) && isBool("display") && isUintObjectField(m, "timestamp")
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
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return false
	}
	for _, block := range blocks {
		var b map[string]json.RawMessage
		if json.Unmarshal(block, &b) != nil {
			continue
		}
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
			if !jsonStringValue(b["text"], &s) {
				return false
			}
		case "image":
			var data, mime string
			if !jsonStringValue(b["data"], &data) || !jsonStringValue(b["mimeType"], &mime) {
				return false
			}
		case "video", "audio", "file":
			continue // malformed media blocks fall back to raw content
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
		if strings.TrimSpace(string(cost[k])) == "null" || json.Unmarshal(cost[k], &x) != nil {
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

func isStringObjectField(m map[string]json.RawMessage, key string) bool {
	var s string
	return jsonStringValue(m[key], &s)
}
func isUintObjectField(m map[string]json.RawMessage, key string) bool {
	var n uint64
	return len(m[key]) > 0 && string(m[key]) != "null" && json.Unmarshal(m[key], &n) == nil
}
func validOptionalString(m map[string]json.RawMessage, key string) bool {
	return len(m[key]) == 0 || string(m[key]) == "null" || isStringObjectField(m, key)
}
func validOptionalUint32(m map[string]json.RawMessage, key string) bool {
	if len(m[key]) == 0 || string(m[key]) == "null" {
		return true
	}
	var n uint32
	return json.Unmarshal(m[key], &n) == nil
}
func validOptionalUint64(m map[string]json.RawMessage, key string) bool {
	return len(m[key]) == 0 || string(m[key]) == "null" || isUintObjectField(m, key)
}
func validOptionalGit(m map[string]json.RawMessage, key string) bool {
	return len(m[key]) == 0 || string(m[key]) == "null" || validGitObject(m[key])
}
func validGitObject(raw json.RawMessage) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return false
	}
	return validOptionalString(m, "repoUrl") && validOptionalString(m, "commit") && validOptionalString(m, "branch")
}
