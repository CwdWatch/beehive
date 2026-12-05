package core

import (
	"encoding/json"
	"reflect"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SessionManager) HasUserContent() bool {
	entries := m.getEntries()
	content := make([]types.FileEntry, 0, len(entries))
	for _, entry := range entries {
		if containsSessionEntryType(entry.Type) {
			content = append(content, entry)
		}
	}
	start := 0
	if start < len(content) && content[start].Type == "model_change" {
		start++
	}
	if start < len(content) && content[start].Type == "thinking_level_change" {
		start++
	}
	if start < len(content) && content[start].Type == "service_tier_change" {
		start++
	}
	return len(content) > start
}
func containsSessionEntryType(kind string) bool {
	for _, candidate := range ContentEntryTypes {
		if kind == candidate {
			return true
		}
	}
	return false
}
func (m *SessionManager) RecordGitStateIfChanged(git types.GitContext) *string {
	active := m.activeGitContext()
	if active != nil && reflect.DeepEqual(*active, git) {
		return nil
	}
	id, err := m.AppendGitState(git)
	if err != nil {
		return nil
	}
	return &id
}
func (m *SessionManager) activeGitContext() *types.GitContext {
	branch := m.GetBranch(nil)
	for i := len(branch) - 1; i >= 0; i-- {
		if branch[i].Type == "git_state" {
			var git types.GitContext
			if json.Unmarshal(branch[i].Fields.Values["git"], &git) == nil {
				return &git
			}
		}
	}
	if header := m.getHeader(); header != nil && header.Git != nil {
		return header.Git
	}
	return nil
}
func (m *SessionManager) GetUserMessagesForForking() [][2]string {
	var messages [][2]string
	for _, entry := range m.getEntries() {
		if entry.Type != "message" || entry.ID == "" {
			continue
		}
		var message struct {
			Role    string            `json:"role"`
			Content types.UserContent `json:"content"`
		}
		if json.Unmarshal(entry.Fields.Values["message"], &message) != nil || message.Role != "user" {
			continue
		}
		text := types.UserContentText(message.Content)
		if text != "" {
			messages = append(messages, [2]string{entry.ID, text})
		}
	}
	return messages
}
func (m *SessionManager) GetBranch(fromID *string) []*types.FileEntry {
	var start *string
	if fromID != nil {
		v := *fromID
		start = &v
	} else if m.leafID != nil {
		v := *m.leafID
		start = &v
	}
	var reverse []*types.FileEntry
	visited := map[string]bool{}
	for start != nil && !visited[*start] {
		visited[*start] = true
		entry := m.getEntryByID(*start)
		if entry == nil {
			break
		}
		reverse = append(reverse, entry)
		if entry.ParentID == nil {
			break
		}
		v := *entry.ParentID
		start = &v
	}
	for i, j := 0, len(reverse)-1; i < j; i, j = i+1, j-1 {
		reverse[i], reverse[j] = reverse[j], reverse[i]
	}
	return reverse
}
func (m *SessionManager) Branch(fromID string) {
	if m.getEntryByID(fromID) == nil {
		panic("Entry " + fromID + " not found")
	}
	m.setLeafID(&fromID)
}
func (m *SessionManager) GetLabel(targetID string) *string {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	if label, ok := m.labelsByID[targetID]; ok {
		value := label
		return &value
	}
	return nil
}
func (m *SessionManager) GetLabelTimestamp(targetID string) *string {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	if timestamp, ok := m.labelTimestampsByID[targetID]; ok {
		value := timestamp
		return &value
	}
	return nil
}
