package daemon

import (
	"encoding/json"
	"math"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// SessionStats computes transcript counts, usage totals, and estimated context load.
// A missing or zero context window omits contextUsage.
func SessionStats(store *SessionFile, contextWindow *uint64) map[string]any {
	branch := store.BranchBridged()
	counts := map[string]uint64{"userMessages": 0, "assistantMessages": 0, "toolCalls": 0, "toolResults": 0}
	boundary := -1
	for i, entry := range branch {
		if entry.Type == "compaction" {
			boundary = i
			if id := usageRawString(entry.Fields["firstKeptEntryId"]); id != "" {
				for j, candidate := range branch {
					if candidate.ID == id {
						boundary = j
						break
					}
				}
			}
		}
	}
	countedMessages := uint64(0)
	for i, entry := range branch {
		if entry.Type != "message" {
			continue
		}
		raw := entry.Fields["message"]
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil || i < boundary {
			continue
		}
		countedMessages++
		switch m["role"] {
		case "user":
			counts["userMessages"]++
		case "assistant":
			counts["assistantMessages"]++
			if blocks, ok := m["content"].([]any); ok {
				for _, b := range blocks {
					if x, ok := b.(map[string]any); ok && x["type"] == "toolCall" {
						counts["toolCalls"]++
					}
				}
			}
		case "toolResult":
			counts["toolResults"]++
		}
	}
	counts["totalMessages"] = countedMessages
	_, spend := ComputeOwnAndTotalUsage(runtimeEntries(branch), runtimeEntries(store.Entries))
	tokenTotals := map[string]uint64{"input": spend.Input, "output": spend.Output, "cacheRead": spend.CacheRead, "cacheWrite": spend.CacheWrite}
	cost := spend.Cost.Total
	olderMessages := uint64(0)
	if view, ok := store.windowView(); ok && len(view.OlderPathStats) > 0 {
		var older core.WindowStats
		if json.Unmarshal(view.OlderPathStats, &older) == nil {
			tokenTotals["input"] += older.Input
			tokenTotals["output"] += older.Output
			tokenTotals["cacheRead"] += older.CacheRead
			tokenTotals["cacheWrite"] += older.CacheWrite
			cost += older.Cost
			if boundary < 0 {
				counts["userMessages"] += older.UserMessages
				counts["assistantMessages"] += older.AssistantMessages
				counts["toolCalls"] += older.ToolCalls
				counts["toolResults"] += older.ToolResults
				olderMessages = older.TotalMessages
			}
		}
	}
	tokenTotals["total"] = tokenTotals["input"] + tokenTotals["output"] + tokenTotals["cacheRead"] + tokenTotals["cacheWrite"]
	counts["totalMessages"] += olderMessages
	result := map[string]any{"sessionFile": store.Path, "sessionId": store.Header.ID, "userMessages": counts["userMessages"], "assistantMessages": counts["assistantMessages"], "toolCalls": counts["toolCalls"], "toolResults": counts["toolResults"], "totalMessages": counts["totalMessages"], "tokens": tokenTotals, "cost": cost}
	if usage := ContextUsage(store.Branch(), contextWindow); usage != nil {
		result["contextUsage"] = usage
	}
	return result
}

type contextEstimate struct {
	tokens    uint64
	estimated bool
	unknown   bool
}

// Only usage after the last compaction measures the current prompt. Retained
// messages still carry their old usage, so rebuild the cut before folding new rows.
func branchContextEstimate(branch []SessionStoreEntry) contextEstimate {
	var result contextEstimate
	for i := len(branch) - 1; i >= 0; i-- {
		entry := branch[i]
		if entry.Type == "message" && len(types.ValidAssistantUsage(entry.Fields["message"])) > 0 {
			branch = branch[i:]
			break
		}
		if entry.Type != "compaction" {
			continue
		}
		cut := rawStringValue(entry.Fields["firstKeptEntryId"])
		start := i
		if cut != "" {
			for start > 0 && branch[start].ID != cut {
				start--
			}
		}
		if cut != "" && branch[start].ID != cut || cut == "" && rawStringValue(entry.Fields["summary"]) == "" {
			result.unknown = true
		} else {
			entries := make([]types.FileEntry, 0, i-start+1)
			for _, row := range branch[start : i+1] {
				entries = append(entries, types.FileEntry{Type: row.Type, ID: row.ID, ParentID: row.ParentID, Timestamp: row.Timestamp, Fields: types.OrderedObject{Keys: row.fieldOrder, Values: row.Fields}})
			}
			visible := core.BuildSessionContext(entries, nil)
			result.tokens = core.EstimateSessionContextTokens(visible.Messages).Tokens
			result.estimated = true
		}
		branch = branch[i+1:]
		break
	}
	for _, entry := range branch {
		result.foldContext(entry)
	}
	return result
}

func (c *contextEstimate) foldContext(e SessionStoreEntry) {
	if e.Type != "message" {
		return
	}
	raw := e.Fields["message"]
	if usage := types.ValidAssistantUsage(raw); len(usage) > 0 {
		*c = contextEstimate{tokens: types.CalculateContextTokens(usage)}
	} else {
		c.tokens += types.EstimateTokens(raw)
	}
}

func (c contextEstimate) contextUsage(window *uint64) map[string]any {
	if window == nil || *window == 0 {
		return nil
	}
	usage := map[string]any{"tokens": nil, "contextWindow": *window, "percent": nil}
	if !c.unknown {
		usage["tokens"] = c.tokens
		usage["percent"] = float64(c.tokens) / float64(*window) * 100
	}
	if c.estimated {
		usage["estimated"] = true
	}
	return usage
}

// sessionStatsWire preserves the worker response's serde_json field order and float representation.
type sessionStatsWire map[string]any

func (stats sessionStatsWire) MarshalJSON() ([]byte, error) {
	var cost *json.Number
	if value, ok := stats["cost"].(float64); ok && !math.IsInf(value, 0) && !math.IsNaN(value) {
		number := json.Number(types.FormatSerdeJSONFloat(value))
		cost = &number
	}
	tokens := stats["tokens"].(map[string]uint64)
	type tokenFields struct {
		Input      uint64 `json:"input"`
		Output     uint64 `json:"output"`
		CacheRead  uint64 `json:"cacheRead"`
		CacheWrite uint64 `json:"cacheWrite"`
		Total      uint64 `json:"total"`
	}
	return json.Marshal(struct {
		SessionFile       any          `json:"sessionFile"`
		SessionID         any          `json:"sessionId"`
		UserMessages      any          `json:"userMessages"`
		AssistantMessages any          `json:"assistantMessages"`
		ToolCalls         any          `json:"toolCalls"`
		ToolResults       any          `json:"toolResults"`
		TotalMessages     any          `json:"totalMessages"`
		Tokens            tokenFields  `json:"tokens"`
		Cost              *json.Number `json:"cost"`
		ContextUsage      any          `json:"contextUsage,omitempty"`
	}{stats["sessionFile"], stats["sessionId"], stats["userMessages"], stats["assistantMessages"], stats["toolCalls"], stats["toolResults"], stats["totalMessages"], tokenFields{tokens["input"], tokens["output"], tokens["cacheRead"], tokens["cacheWrite"], tokens["total"]}, cost, stats["contextUsage"]})
}

// contextUsageWire preserves serde_json's field order and float representation at wire boundaries.
type contextUsageWire map[string]any

func (usage contextUsageWire) MarshalJSON() ([]byte, error) {
	var percent *json.Number
	if value, ok := usage["percent"].(float64); ok {
		number := json.Number(types.FormatSerdeJSONFloat(value))
		percent = &number
	}
	return json.Marshal(struct {
		Tokens        any          `json:"tokens"`
		ContextWindow any          `json:"contextWindow"`
		Percent       *json.Number `json:"percent"`
		Estimated     any          `json:"estimated,omitempty"`
	}{usage["tokens"], usage["contextWindow"], percent, usage["estimated"]})
}

// ContextUsage estimates the active branch context load; unknown windows omit it.
func ContextUsage(branch []SessionStoreEntry, contextWindow *uint64) map[string]any {
	if contextWindow == nil || *contextWindow == 0 {
		return nil
	}
	return branchContextEstimate(branch).contextUsage(contextWindow)
}

// StoreContextUsage computes context usage for a whole store.
func StoreContextUsage(store *SessionFile, contextWindow *uint64) map[string]any {
	return ContextUsage(store.Branch(), contextWindow)
}
