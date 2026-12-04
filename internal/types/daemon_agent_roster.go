package types

import (
	"encoding/json"
	"fmt"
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
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	str := func(k string) string { v, _ := m[k].(string); return v }
	active := func(k string) bool { v, _ := m[k].(bool); return v }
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
	if n, ok := m["backgroundWakesPausedUnread"].(float64); ok {
		return fmt.Sprintf("background wakes paused (%d unread)", int(n))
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
	return o.IdleLabel
}

type AgentRosterEntry struct {
	AgentID string          `json:"agentId"`
	Summary json.RawMessage `json:"summary"`
}
