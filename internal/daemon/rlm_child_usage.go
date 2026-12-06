package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const AgentMessageCustomType = "agent_message"

type ChildUsageOrigin string

const (
	ChildUsageSpawnTask    ChildUsageOrigin = "spawn_task"
	ChildUsageAgentMessage ChildUsageOrigin = "agent_message"
	ChildUsageDirectUser   ChildUsageOrigin = "direct_user"
)

type ChildUsageSessionEntry = SessionEntry

type ChildUsageBatch struct {
	Origin ChildUsageOrigin `json:"origin"`
	Usage  types.Usage      `json:"usage"`
}

func mapValue(v any) map[string]any { m, _ := v.(map[string]any); return m }

func rowMessageRole(entry ChildUsageSessionEntry, role string) bool {
	return entry.Type == "message" && mapValue(entry.Fields["message"])["role"] == role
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
		if kind == AgentMessageCustomType && len(id) >= len("spawn:") && id[:len("spawn:")] == "spawn:" {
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

func usageFromValue(value any) (types.Usage, bool) {
	raw, err := json.Marshal(value)
	if err != nil || string(raw) == "null" {
		return types.Usage{}, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return types.Usage{}, false
	}
	for _, key := range []string{"input", "output", "cacheRead", "cacheWrite", "totalTokens"} {
		if value := fields[key]; len(value) == 0 || string(value) == "null" {
			return types.Usage{}, false
		}
	}
	var cost map[string]json.RawMessage
	if err := json.Unmarshal(fields["cost"], &cost); err != nil || cost == nil {
		return types.Usage{}, false
	}
	for _, key := range []string{"input", "output", "cacheRead", "cacheWrite", "total"} {
		if value := cost[key]; len(value) == 0 || string(value) == "null" {
			return types.Usage{}, false
		}
	}
	var usage types.Usage
	if err := json.Unmarshal(raw, &usage); err != nil {
		return types.Usage{}, false
	}
	return usage, true
}

func lateAttribution(entries []ChildUsageSessionEntry, from int, entry ChildUsageSessionEntry) (types.Usage, int, bool) {
	if entry.Type != "child_usage_attributed" {
		return types.Usage{}, 0, false
	}
	targetID, ok := entry.Fields["targetId"].(string)
	if !ok {
		return types.Usage{}, 0, false
	}
	target := -1
	for i := from - 1; i >= 0; i-- {
		if entries[i].ID == targetID {
			target = i
			break
		}
	}
	if target < 0 {
		return types.Usage{}, 0, false
	}
	if _, ok := usageFromValue(AssistantUsage(entries[target])); !ok {
		return types.Usage{}, 0, false
	}
	usage, ok := usageFromValue(entry.Fields["childUsage"])
	return usage, target, ok
}

// ChildUsageBatches attributes assistant completions and billed store rows by their turn origin.
func ChildUsageBatches(entries []ChildUsageSessionEntry, from int) ([]ChildUsageBatch, int) {
	if from < 0 {
		from = 0
	}
	if from > len(entries) {
		from = len(entries)
	}
	batches := []ChildUsageBatch{}
	batchByOrigin := map[ChildUsageOrigin]int{}
	for i := from; i < len(entries); i++ {
		entry := entries[i]
		usage, originRow, billed := lateAttribution(entries, from, entry)
		if !billed {
			originRow = i
			if raw := AssistantUsage(entry); raw != nil {
				usage, billed = usageFromValue(raw)
			}
			if !billed {
				var raw any
				switch entry.Type {
				case "compaction", "branch_summary":
					raw = entry.Fields["usage"]
				case "custom":
					if entry.Fields["customType"] == "model_usage" {
						raw = mapValue(entry.Fields["data"])["usage"]
					}
				}
				if _, valid := usageFromValue(raw); valid {
					if row := core.BilledFields(entry.Type, entry.Fields); row != nil {
						usage, billed = row.Usage, true
					}
				}
			}
		}
		if !billed {
			continue
		}
		origin := childUsageOrigin(entries, originRow)
		if index, ok := batchByOrigin[origin]; ok {
			core.AddAssistantUsage(&batches[index].Usage, usage)
			continue
		}
		batchByOrigin[origin] = len(batches)
		batches = append(batches, ChildUsageBatch{Origin: origin, Usage: usage})
	}
	return batches, len(entries)
}
