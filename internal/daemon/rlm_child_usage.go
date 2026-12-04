package daemon

import (
	"encoding/json"
	"strconv"
)

const AgentMessageCustomType = "agent_message"

type ChildUsageOrigin string

const (
	ChildUsageSpawnTask    ChildUsageOrigin = "spawn_task"
	ChildUsageAgentMessage ChildUsageOrigin = "agent_message"
	ChildUsageDirectUser   ChildUsageOrigin = "direct_user"
)

type ChildUsageSessionEntry struct {
	Type   string
	ID     string
	Fields map[string]any
}
type ChildUsageBatch struct {
	Origin ChildUsageOrigin `json:"origin"`
	Usage  map[string]any   `json:"usage"`
}

func mapValue(v any) map[string]any { m, _ := v.(map[string]any); return m }
func rowMessageRole(e ChildUsageSessionEntry, role string) bool {
	return e.Type == "message" && mapValue(e.Fields["message"])["role"] == role
}
func childUsageOrigin(entries []ChildUsageSessionEntry, index int) ChildUsageOrigin {
	for i := index - 1; i >= 0; i-- {
		entry := entries[i]
		if rowMessageRole(entry, "user") {
			return ChildUsageDirectUser
		}
		if entry.Type != "custom_message" {
			continue
		}
		kind, _ := entry.Fields["customType"].(string)
		details := mapValue(entry.Fields["details"])
		id, _ := details["id"].(string)
		if kind == AgentMessageCustomType && len(id) >= 6 && id[:6] == "spawn:" {
			return ChildUsageSpawnTask
		}
		if kind == AgentMessageCustomType {
			return ChildUsageAgentMessage
		}
		return ChildUsageDirectUser
	}
	return ChildUsageDirectUser
}
func AssistantUsage(entry ChildUsageSessionEntry) map[string]any {
	if entry.Type != "message" {
		return nil
	}
	message := mapValue(entry.Fields["message"])
	if message["role"] != "assistant" || message["stopReason"] == "error" || message["stopReason"] == "aborted" {
		return nil
	}
	return mapValue(message["usage"])
}

// ChildUsageBatches attributes eligible assistant completions by nearest preceding user/agent message.
func ChildUsageBatches(entries []ChildUsageSessionEntry, from int) ([]ChildUsageBatch, int) {
	if from < 0 {
		from = 0
	}
	if from > len(entries) {
		from = len(entries)
	}
	batches := []ChildUsageBatch{}
	for i := from; i < len(entries); i++ {
		usage := AssistantUsage(entries[i])
		if usage == nil {
			continue
		}
		origin := childUsageOrigin(entries, i)
		found := false
		for j := range batches {
			if batches[j].Origin == origin {
				mergeUsage(batches[j].Usage, usage)
				found = true
				break
			}
		}
		if !found {
			copy := map[string]any{}
			mergeUsage(copy, usage)
			batches = append(batches, ChildUsageBatch{Origin: origin, Usage: copy})
		}
	}
	return batches, len(entries)
}
func mergeUsage(total, next map[string]any) {
	for key, value := range next {
		switch n := value.(type) {
		case float64:
			if old, ok := total[key].(float64); ok {
				total[key] = old + n
			} else {
				total[key] = n
			}
		case json.Number:
			if old, ok := total[key].(json.Number); ok {
				a, _ := old.Int64()
				b, _ := n.Int64()
				total[key] = json.Number(stringInt(a + b))
			} else {
				total[key] = n
			}
		default:
			total[key] = value
		}
	}
}
func stringInt(v int64) string { return strconv.FormatInt(v, 10) }
