package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func (m *SessionManager) makeNextEntry(kind string, payload any) (types.FileEntry, string, error) {
	base := m.nextBase()
	entry, err := makeSessionFileEntry(kind, base, payload)
	return entry, base.id, err
}
func (m *SessionManager) indexPushedEntryRetained(id string) (string, error) {
	index := len(m.fileEntries) - 1
	writeErr := m.persistEntry(index)
	entry := m.fileEntries[index]
	if m.window != nil {
		m.window.AppendEntry(entry)
	}
	if entryID := entry.EntryID(); entryID != nil {
		m.byID[*entryID] = index
		m.setLeafID(entryID)
	}
	return id, writeErr
}
func (m *SessionManager) AppendMessage(message types.AgentMessage) (string, error) {
	entry, id, err := m.makeNextEntry("message", map[string]any{"message": message})
	if err != nil {
		return "", err
	}
	if err = m.appendEntry(entry); err != nil {
		return "", err
	}
	return id, nil
}
func (m *SessionManager) ReplayAdmittedUserRows(ids []string) error {
	for _, id := range ids {
		found := false
		for _, entry := range m.retainedEntries() {
			if entry.ID == id && entry.Type == "message" && entryRole(entry) == "user" {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("admitted user row %s is absent from the retained transcript", id)
		}
	}
	m.admittedUserRows = append(m.admittedUserRows[:0], ids...)
	return nil
}
func (m *SessionManager) AppendMessageRetained(message types.AgentMessage) (string, error) {
	if message.Role == "user" && len(m.admittedUserRows) > 0 {
		id := m.admittedUserRows[0]
		m.admittedUserRows = m.admittedUserRows[1:]
		return id, nil
	}
	if message.Role == "assistant" {
		m.hasAssistantEntry = true
	}
	base := m.nextBase()
	id := base.id
	entry, err := makeSessionFileEntry("message", base, map[string]any{"message": message})
	if err != nil {
		return "", err
	}
	m.fileEntries = append(m.fileEntries, entry)
	return m.indexPushedEntryRetained(id)
}
func (m *SessionManager) appendTyped(kind string, payload any) (string, error) {
	entry, id, err := m.makeNextEntry(kind, payload)
	if err != nil {
		return "", err
	}
	if err = m.appendEntry(entry); err != nil {
		return "", err
	}
	return id, nil
}
func (m *SessionManager) AppendThinkingLevelChange(level string) (string, error) {
	return m.appendTyped("thinking_level_change", types.ThinkingLevelChangeEntry{ThinkingLevel: level})
}
func (m *SessionManager) AppendServiceTierChange(tier *types.ServiceTier) (string, error) {
	return m.appendTyped("service_tier_change", types.ServiceTierChangeEntry{ServiceTier: tier})
}
func (m *SessionManager) AppendToolStarted(callID, name string, args json.RawMessage) (string, error) {
	return m.appendTyped("tool_started", types.ToolStartedEntry{ToolCallID: callID, ToolName: name, Args: args})
}
func (m *SessionManager) AppendToolProgress(callID, name string, elapsed uint64) (string, error) {
	return m.appendTyped("tool_progress", types.ToolProgressEntry{ToolCallID: callID, ToolName: name, ElapsedMs: elapsed})
}
func (m *SessionManager) AppendModelChange(provider, modelID string) (string, error) {
	return m.appendTyped("model_change", types.ModelChangeEntry{Provider: provider, ModelID: modelID})
}
func (m *SessionManager) AppendCompaction(payload types.CompactionEntry) (string, error) {
	return m.appendTyped("compaction", payload)
}
func (m *SessionManager) AppendCustomEntry(customType string, data json.RawMessage) (string, error) {
	payload := struct {
		CustomType string          `json:"customType"`
		Data       json.RawMessage `json:"data,omitempty"`
	}{customType, data}
	return m.appendTyped("custom", payload)
}
func (m *SessionManager) AppendCustomEntryRetained(customType string, data json.RawMessage) (string, error) {
	base := m.nextBase()
	payload := struct {
		CustomType string          `json:"customType"`
		Data       json.RawMessage `json:"data,omitempty"`
	}{customType, data}
	entry, err := makeSessionFileEntry("custom", base, payload)
	if err != nil {
		return "", err
	}
	m.fileEntries = append(m.fileEntries, entry)
	return m.indexPushedEntryRetained(base.id)
}
func (m *SessionManager) AppendCustomMessage(customType string, content types.UserContent, display bool, details json.RawMessage) (string, error) {
	payload := types.CustomMessageEntry{CustomType: customType, Content: content, Display: display, Details: details}
	return m.appendTyped("custom_message", payload)
}
func (m *SessionManager) AppendCustomMessageRetained(customType string, content types.UserContent, display bool, details json.RawMessage) (string, error) {
	base := m.nextBase()
	payload := types.CustomMessageEntry{CustomType: customType, Content: content, Display: display, Details: details}
	entry, err := makeSessionFileEntry("custom_message", base, payload)
	if err != nil {
		return "", err
	}
	m.fileEntries = append(m.fileEntries, entry)
	return m.indexPushedEntryRetained(base.id)
}
func (m *SessionManager) AppendChildUsageAttribution(rowID, targetID string, childUsage, aggregateUsage types.Usage, origin *types.ChildUsageOrigin) (string, error) {
	targetIndex, ok := m.byID[targetID]
	if !ok || targetIndex < 0 || targetIndex >= len(m.fileEntries) || m.fileEntries[targetIndex].Type != "message" || entryRole(m.fileEntries[targetIndex]) != "assistant" {
		return "", fmt.Errorf("Assistant message entry %s not found", targetID)
	}
	base := m.nextBase()
	base.id = rowID
	payload := types.ChildUsageAttributionEntry{TargetID: targetID, ChildUsage: childUsage, AggregateUsage: aggregateUsage, Origin: origin}
	entry, err := makeSessionFileEntry("child_usage_attributed", base, payload)
	if err != nil {
		return "", err
	}
	if err = m.appendEntry(entry); err != nil {
		return "", err
	}
	setAssistantUsage(&m.fileEntries[targetIndex], aggregateUsage)
	return rowID, nil
}
func setAssistantUsage(entry *types.FileEntry, usage types.Usage) {
	var message types.OrderedObject
	if json.Unmarshal(entry.Fields.Values["message"], &message) != nil {
		return
	}
	message.Set("usage", mustMarshalObject(usage))
	entry.Fields.Set("message", mustMarshalObject(message))
}
func (m *SessionManager) AppendSessionInfo(name string) (string, error) {
	return m.appendTyped("session_info", types.SessionInfoEntry{Name: sessionStringPointer(strings.TrimSpace(name))})
}
func sessionStringPointer(s string) *string { return &s }
func (m *SessionManager) AppendSessionState(status types.SessionStateStatus) (string, error) {
	return m.appendTyped("session_state", map[string]any{"state": map[string]string{"status": string(status)}})
}
func (m *SessionManager) setLeafIDGuard(id *string) {
	if m.window != nil {
		panic("hydrate full session history before this operation")
	}
	m.setLeafID(id)
}
func (m *SessionManager) applyLabelEntry(targetID string, label *string, timestamp string) {
	if label == nil {
		delete(m.labelsByID, targetID)
		delete(m.labelTimestampsByID, targetID)
		return
	}
	m.labelsByID[targetID] = *label
	m.labelTimestampsByID[targetID] = timestamp
}
func (m *SessionManager) AppendLabelChange(targetID string, label *string) (string, error) {
	if m.getEntryByID(targetID) == nil {
		panic("Entry " + targetID + " not found")
	}
	base := m.nextBase()
	payload := types.LabelEntry{TargetID: targetID, Label: label}
	entry, err := makeSessionFileEntry("label", base, payload)
	if err != nil {
		return "", err
	}
	if err = m.appendEntry(entry); err != nil {
		return "", err
	}
	m.applyLabelEntry(targetID, label, base.timestamp)
	return base.id, nil
}
func (m *SessionManager) AppendGitState(git types.GitContext) (string, error) {
	return m.appendTyped("git_state", types.GitStateEntry{Git: git})
}
