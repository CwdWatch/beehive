package types

import (
	"encoding/json"
	"fmt"
	"strings"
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
	f.ID = get("id")
	f.Timestamp = get("timestamp")
	var par string
	if json.Unmarshal(o.Values["parentId"], &par) == nil {
		f.ParentID = &par
	}
	f.Unknown = !knownEntryTypes[f.Type]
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
