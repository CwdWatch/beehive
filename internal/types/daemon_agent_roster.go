package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

type AgentRosterStatus string

const (
	AgentRosterStatusRunning  AgentRosterStatus = "running"
	AgentRosterStatusIdle     AgentRosterStatus = "idle"
	AgentRosterStatusInactive AgentRosterStatus = "inactive"
)

type AgentStatusInput struct{ Resident, QueuedChild, Busy bool }

func ClassifyAgentStatus(i AgentStatusInput) AgentRosterStatus {
	if i.QueuedChild {
		return AgentRosterStatusRunning
	}
	if !i.Resident {
		return AgentRosterStatusInactive
	}
	if i.Busy {
		return AgentRosterStatusRunning
	}
	return AgentRosterStatusIdle
}
func ClassifySessionRosterStatus(resident bool, activity string, sessionActive, queued bool) AgentRosterStatus {
	return ClassifyAgentStatus(AgentStatusInput{resident, queued, activity == "working" || sessionActive})
}
func ClassifySummaryValue(raw json.RawMessage, queued bool) AgentRosterStatus {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	id, _ := m["activeSessionId"].(string)
	act, _ := m["activity"].(string)
	busy, _ := m["isSessionActive"].(bool)
	return ClassifySessionRosterStatus(id != "", act, busy, queued)
}
func RosterAgentIDForSummary(raw json.RawMessage) string {
	var summary map[string]json.RawMessage
	if json.Unmarshal(raw, &summary) != nil || summary == nil {
		return ""
	}
	field := func(name string) string { var value string; _ = json.Unmarshal(summary[name], &value); return value }
	session, runtime := field("sessionId"), field("runtimeKind")
	if runtime == "" {
		runtime = "top-level"
	}
	childID := field("rlmChildId")
	var child *string
	if _, ok := summary["rlmChildId"]; ok {
		child = &childID
	}
	parentID := field("parentSessionPath")
	if parentID == "" {
		parentID = field("parentActiveSessionId")
	}
	var parent *string
	if parentID != "" {
		parent = &parentID
	}
	return RosterAgentID(session, runtime, child, parent)
}

func RosterAgentID(session, runtime string, child, parent *string) string {
	if runtime == "subagent" && child != nil {
		if parent != nil && *parent != "" {
			return *parent + "#" + *child
		}
		return *child
	}
	return session
}

type SessionActivityOptions struct{ HeartbeatLabel, IdleLabel string }

func SessionActivityDetail(raw json.RawMessage, o SessionActivityOptions) string {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	str := func(k string) string { var value string; _ = json.Unmarshal(m[k], &value); return value }
	active := func(k string) bool { var value bool; _ = json.Unmarshal(m[k], &value); return value }
	if s := str("workerState"); s != "" && str("statusLabel") == "" && s != "ready" {
		return s
	}
	if active("isCompacting") {
		return "compacting"
	}
	if active("isStreaming") {
		if active("isRunningTools") {
			return "running tools"
		}
		return "thinking"
	}
	if active("isRunningTools") {
		return "running tools"
	}
	if active("isBashRunning") {
		return "running bash"
	}
	if active("hasRunningSubagents") {
		return "subagents running"
	}
	if str("lifecycle") == "archived" {
		return "archived"
	}
	if raw, ok := m["backgroundWakesPausedUnread"]; ok {
		if n, err := strconv.ParseUint(string(raw), 10, 64); err == nil {
			return fmt.Sprintf("background wakes paused (%d unread)", n)
		}
	}
	if active("hasActiveHeartbeat") {
		return o.HeartbeatLabel
	}
	if str("runtimeKind") == "subagent" && active("repliedSinceTask") {
		return "replied"
	}
	if str("activity") == "working" {
		return "working"
	}
	if str("taskState") == "error" {
		return "error"
	}
	if str("taskState") == "completed" {
		return "completed"
	}
	return o.IdleLabel
}

type AgentRosterEntry struct {
	AgentID         string                     `json:"agentId"`
	QueuedChild     *bool                      `json:"queuedChild,omitempty"`
	SeededCwd       *bool                      `json:"seededCwd,omitempty"`
	Summary         json.RawMessage            `json:"summary"`
	Status          AgentRosterStatus          `json:"status"`
	StatusLabel     *string                    `json:"statusLabel,omitempty"`
	LastHeardFromAt *string                    `json:"lastHeardFromAt,omitempty"`
	WorkerID        *string                    `json:"workerId,omitempty"`
	Rest            map[string]json.RawMessage `json:"-"`
}

func SlimRosterSummary(raw json.RawMessage) json.RawMessage {
	var summary map[string]json.RawMessage
	if json.Unmarshal(raw, &summary) != nil || summary == nil {
		return append(json.RawMessage(nil), raw...)
	}
	delete(summary, "streamingMessage")
	delete(summary, "sessionActions")
	delete(summary, "diagnostics")
	encoded, err := json.Marshal(summary)
	if err != nil {
		return append(json.RawMessage(nil), raw...)
	}
	return encoded
}

func (v *AgentRosterEntry) UnmarshalJSON(raw []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	if object == nil {
		return fmt.Errorf("expected roster entry object")
	}
	for _, key := range []string{"agentId", "summary", "status"} {
		value, ok := object[key]
		if !ok || (key != "summary" && bytes.Equal(bytes.TrimSpace(value), []byte("null"))) {
			return fmt.Errorf("roster entry missing %s", key)
		}
	}
	type alias AgentRosterEntry
	var decoded alias
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	switch decoded.Status {
	case AgentRosterStatusRunning, AgentRosterStatusIdle, AgentRosterStatusInactive:
	default:
		return fmt.Errorf("unknown agent roster status %q", decoded.Status)
	}
	for _, key := range []string{"agentId", "queuedChild", "seededCwd", "summary", "status", "statusLabel", "lastHeardFromAt", "workerId"} {
		delete(object, key)
	}
	*v = AgentRosterEntry(decoded)
	v.Rest = object
	return nil
}
func (v AgentRosterEntry) MarshalJSON() ([]byte, error) {
	switch v.Status {
	case AgentRosterStatusRunning, AgentRosterStatusIdle, AgentRosterStatusInactive:
	default:
		return nil, fmt.Errorf("unknown agent roster status %q", v.Status)
	}
	type alias AgentRosterEntry
	return marshalFlattened(alias(v), v.Rest)
}
