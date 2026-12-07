package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

const IpythonSentAgentMessageCustomType = "ipython_sent_agent_message"

type PersistedSentAgentMessage struct {
	ToolCallID string                 `json:"toolCallId"`
	Message    KernelSentAgentMessage `json:"message"`
}

func SentAgentMessageEntry(toolCallID string, message KernelSentAgentMessage) json.RawMessage {
	b, _ := json.Marshal(PersistedSentAgentMessage{toolCallID, message})
	return b
}
func ParsePersistedSentAgentMessage(payload json.RawMessage) (*PersistedSentAgentMessage, bool) {
	var entry PersistedSentAgentMessage
	if json.Unmarshal(payload, &entry) != nil || entry.ToolCallID == "" || entry.Message.ID == "" {
		return nil, false
	}
	return &entry, true
}
func ScanSentAgentMessageEntries(entries []types.FileEntry) []PersistedSentAgentMessage {
	out := []PersistedSentAgentMessage{}
	for _, e := range entries {
		if e.Type != "custom" {
			continue
		}
		var c types.CustomEntry
		raw, _ := json.Marshal(e.Fields)
		if json.Unmarshal(raw, &c) != nil || c.CustomType != IpythonSentAgentMessageCustomType {
			continue
		}
		if p, ok := ParsePersistedSentAgentMessage(c.Data); ok {
			out = append(out, *p)
		}
	}
	return out
}
func AppendSentAgentMessageToToolResult(row *agent.AgentMessage, toolCallID string, sent KernelSentAgentMessage) bool {
	if row.ToolResult == nil || row.ToolResult.ToolCallID != toolCallID || !types.IsPythonToolName(row.ToolResult.ToolName) {
		return false
	}
	details, _ := row.ToolResult.Details.(map[string]any)
	if details == nil {
		// Live tool results can carry raw JSON rather than a decoded object.
		// Preserve their fields and exact numeric values when adding a receipt.
		if encoded, err := json.Marshal(row.ToolResult.Details); err == nil {
			decoder := json.NewDecoder(bytes.NewReader(encoded))
			decoder.UseNumber()
			_ = decoder.Decode(&details)
		}
		if details == nil {
			details = map[string]any{}
		}
	}
	var rows []any
	if existing, ok := details["sentAgentMessages"].([]any); ok {
		rows = existing
	}
	for _, v := range rows {
		if m, ok := v.(map[string]any); ok && m["id"] == sent.ID {
			row.ToolResult.Details = details
			return true
		}
	}
	b, _ := json.Marshal(sent)
	var value any
	_ = json.Unmarshal(b, &value)
	rows = append(rows, value)
	details["sentAgentMessages"] = rows
	row.ToolResult.Details = details
	return true
}
func RecordLateSentAgentMessage(ctx context.Context, session *SessionManager, a *agent.Agent, toolCallID string, message KernelSentAgentMessage) error {
	// Persistence/index methods are supplied by the session manager implementation.
	for _, entry := range session.LateSentAgentMessages() {
		if entry.ToolCallID == toolCallID && entry.Message.ID == message.ID {
			goto patch
		}
	}
	if _, err := session.AppendCustomEntry(IpythonSentAgentMessageCustomType, SentAgentMessageEntry(toolCallID, message)); err != nil {
		return fmt.Errorf("late agent-message receipt not persisted: %w", err)
	}
patch:
	a.MutateMessages(func(rows *[]agent.AgentMessage) {
		for i := len(*rows) - 1; i >= 0; i-- {
			if AppendSentAgentMessageToToolResult(&(*rows)[i], toolCallID, message) {
				break
			}
		}
	})
	return nil
}
func RestoreLateSentAgentMessages(session *SessionManager, a *agent.Agent) {
	entries := session.LateSentAgentMessages()
	a.MutateMessages(func(rows *[]agent.AgentMessage) {
		for _, entry := range entries {
			for i := len(*rows) - 1; i >= 0; i-- {
				if AppendSentAgentMessageToToolResult(&(*rows)[i], entry.ToolCallID, entry.Message) {
					break
				}
			}
		}
	})
}
