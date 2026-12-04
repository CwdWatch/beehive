package daemon

import (
	"encoding/json"
	"strings"
)

// MessageWindowScalars summarizes the active branch without retaining another transcript copy.
type MessageWindowScalars struct {
	LastTimestampMS *uint64
	MessageCount    int
}

func rawObject(raw json.RawMessage) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m
}
func rawStringValue(raw json.RawMessage) string   { var s string; _ = json.Unmarshal(raw, &s); return s }
func messageRoleValue(raw json.RawMessage) string { return rawStringValue(rawObject(raw)["role"]) }
func messageTimestampValue(raw json.RawMessage) *uint64 {
	var n uint64
	if json.Unmarshal(rawObject(raw)["timestamp"], &n) != nil {
		return nil
	}
	return &n
}
func entryMessageRaw(e SessionEntry) (json.RawMessage, bool) {
	if e.Type != "message" {
		return nil, false
	}
	m, ok := e.Fields["message"]
	return m, ok
}

// BranchContains reports whether an ID is on the active parent chain.
func (s *SessionFile) BranchContains(id string) bool {
	for _, e := range s.Branch() {
		if e.ID == id {
			return true
		}
	}
	return false
}

// BranchBridged bridges missing parent IDs to the preceding persisted row for accounting.
func (s *SessionFile) BranchBridged() []SessionEntry {
	current := s.LeafID
	seen := map[string]bool{}
	out := []SessionEntry{}
	for current != "" && !seen[current] {
		seen[current] = true
		e, ok := s.Entry(current)
		if !ok {
			break
		}
		out = append(out, e)
		if e.ParentID != nil {
			if _, ok := s.Entry(*e.ParentID); ok {
				current = *e.ParentID
				continue
			}
			if i, ok := s.byID[e.ID]; ok && i > 0 {
				current = s.Entries[i-1].ID
				continue
			}
		}
		break
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

// SessionName reads the latest nonblank session_info name on the active branch.
func (s *SessionFile) SessionName() *string {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "session_info" {
			continue
		}
		name := strings.TrimSpace(rawStringValue(branch[i].Fields["name"]))
		if name != "" {
			return &name
		}
		return nil
	}
	return nil
}

// SessionState reads the latest lifecycle status on the active branch.
func (s *SessionFile) SessionState() *string {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type != "session_state" {
			continue
		}
		status := rawStringValue(rawObject(branch[i].Fields["state"])["status"])
		if status != "" {
			return &status
		}
	}
	return nil
}

// CompactionCount counts compaction markers on the active ancestry.
func (s *SessionFile) CompactionCount() int {
	n := 0
	for _, e := range s.Branch() {
		if e.Type == "compaction" {
			n++
		}
	}
	return n
}

// ScanMessageScalars counts active-branch messages and returns the last stored timestamp.
func (s *SessionFile) ScanMessageScalars() MessageWindowScalars {
	var result MessageWindowScalars
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if !ok {
			continue
		}
		result.MessageCount++
		if ts := messageTimestampValue(raw); ts != nil {
			result.LastTimestampMS = ts
		}
	}
	return result
}

// MessageCount counts message entries on the active branch.
func (s *SessionFile) MessageCount() int { return s.ScanMessageScalars().MessageCount }

// FirstMessage returns the first user message text on the active branch.
func (s *SessionFile) FirstMessage() *string {
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if !ok || messageRoleValue(raw) != "user" {
			continue
		}
		text := messageContentText(rawObject(raw)["content"])
		if text != "" {
			return &text
		}
	}
	return nil
}

func messageContentText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var b strings.Builder
	for _, block := range blocks {
		if block.Type == "text" {
			if b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(block.Text)
		}
	}
	return b.String()
}

// HasUserContent reports whether the active branch carries user-role messages.
func (s *SessionFile) HasUserContent() bool {
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if ok && messageRoleValue(raw) == "user" {
			return true
		}
	}
	return false
}

// ToolCallCount counts tool-call blocks in active assistant messages.
func (s *SessionFile) ToolCallCount() uint64 {
	var count uint64
	for _, e := range s.Branch() {
		raw, ok := entryMessageRaw(e)
		if !ok || messageRoleValue(raw) != "assistant" {
			continue
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(raw, &m)
		var calls []json.RawMessage
		_ = json.Unmarshal(m["toolCalls"], &calls)
		count += uint64(len(calls))
	}
	return count
}

// LastUserPromptMS returns the timestamp of the newest user message on the active branch.
func (s *SessionFile) LastUserPromptMS() *uint64 {
	branch := s.Branch()
	for i := len(branch) - 1; i >= 0; i-- {
		raw, ok := entryMessageRaw(branch[i])
		if ok && messageRoleValue(raw) == "user" {
			return messageTimestampValue(raw)
		}
	}
	return nil
}

// HasThinkingLevel reports whether a thinking-level change appears on the active branch.
func (s *SessionFile) HasThinkingLevel() bool {
	for _, e := range s.Branch() {
		if e.Type == "thinking_level_change" {
			return true
		}
	}
	return false
}

// HasServiceTier reports whether a service-tier change appears on the active branch.
func (s *SessionFile) HasServiceTier() bool {
	for _, e := range s.Branch() {
		if e.Type == "service_tier_change" {
			return true
		}
	}
	return false
}
