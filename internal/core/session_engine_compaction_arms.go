package core

import (
	"encoding/json"
	agent "github.com/csmoke66/beehive/internal/agent"
)

// LatestCompactionTimestamp returns the newest timestamp carried by a compaction summary.
func LatestCompactionTimestamp(messages []agent.AgentMessage) (uint64, bool) {
	var latest uint64
	found := false
	for _, m := range messages {
		if m.RoleName() != "custom" || customType(m) != "compaction_summary" {
			continue
		}
		raw, ok := m.Payload["timestamp"]
		if !ok {
			continue
		}
		b, _ := json.Marshal(raw)
		var n uint64
		if json.Unmarshal(b, &n) == nil && (!found || n > latest) {
			latest = n
			found = true
		}
	}
	return latest, found
}

// DropTrailingAssistant removes the last assistant row, optionally only if it failed.
func DropTrailingAssistant(messages []agent.AgentMessage, errorOnly bool) []agent.AgentMessage {
	if len(messages) == 0 {
		return messages
	}
	last := messages[len(messages)-1]
	if last.Assistant == nil {
		return messages
	}
	if errorOnly && last.Assistant.StopReason != agent.StopReasonError {
		return messages
	}
	return messages[:len(messages)-1]
}
