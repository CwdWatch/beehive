package daemon

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

// SessionStats computes transcript counts, usage totals, and estimated context load.
// A missing or zero context window omits contextUsage.
func SessionStats(store *SessionFile, contextWindow *uint64) map[string]any {
	branch := store.BranchBridged()
	messages := make([]json.RawMessage, 0)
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
		messages = append(messages, raw)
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
	if contextWindow != nil && *contextWindow > 0 {
		// After compaction, an estimate is unavailable until a valid assistant usage anchors it.
		lastCompact := -1
		for i, e := range branch {
			if e.Type == "compaction" {
				lastCompact = i
			}
		}
		anchor := -1
		for i := range messages {
			if len(types.ValidAssistantUsage(messages[i])) > 0 {
				anchor = i
			}
		}
		var tokenValue any
		if lastCompact >= 0 {
			var latestPostUsage json.RawMessage
			for i := len(branch) - 1; i > lastCompact; i-- {
				if branch[i].Type == "message" {
					latestPostUsage = types.ValidAssistantUsage(branch[i].Fields["message"])
					if len(latestPostUsage) > 0 {
						break
					}
				}
			}
			hasPost := types.CalculateContextTokens(latestPostUsage) > 0
			if !hasPost {
				tokenValue = nil
			} else {
				tokenValue = estimateContext(messages, anchor)
			}
		} else {
			tokenValue = estimateContext(messages, anchor)
		}
		var percent any
		if n, ok := tokenValue.(uint64); ok {
			percent = float64(n) / float64(*contextWindow) * 100
		}
		result["contextUsage"] = map[string]any{"tokens": tokenValue, "contextWindow": *contextWindow, "percent": percent}
	}
	return result
}
func estimateContext(messages []json.RawMessage, anchor int) uint64 {
	var tokens uint64
	start := 0
	if anchor >= 0 {
		var message map[string]json.RawMessage
		_ = json.Unmarshal(messages[anchor], &message)
		tokens = types.CalculateContextTokens(message["usage"])
		start = anchor + 1
	}
	for _, message := range messages[start:] {
		tokens += types.EstimateTokens(message)
	}
	return tokens
}

// ContextUsage estimates the active branch context load; unknown windows omit it.
func ContextUsage(branch []SessionStoreEntry, contextWindow *uint64) map[string]any {
	if contextWindow == nil || *contextWindow == 0 {
		return nil
	}
	messages := make([]json.RawMessage, 0)
	compact := -1
	for i, e := range branch {
		if e.Type == "compaction" {
			compact = i
		}
		if e.Type == "message" {
			messages = append(messages, e.Fields["message"])
		}
	}
	anchor := -1
	for i, m := range messages {
		if len(types.ValidAssistantUsage(m)) > 0 {
			anchor = i
		}
	}
	var tokens any = estimateContext(messages, anchor)
	if compact >= 0 {
		var latestPostUsage json.RawMessage
		for i := len(branch) - 1; i > compact; i-- {
			if branch[i].Type == "message" {
				latestPostUsage = types.ValidAssistantUsage(branch[i].Fields["message"])
				if len(latestPostUsage) > 0 {
					break
				}
			}
		}
		hasPost := types.CalculateContextTokens(latestPostUsage) > 0
		if !hasPost {
			tokens = nil
		}
	}
	var percent any
	if n, ok := tokens.(uint64); ok {
		percent = float64(n) / float64(*contextWindow) * 100
	}
	return map[string]any{"tokens": tokens, "contextWindow": *contextWindow, "percent": percent}
}

// KeptRegionMessages returns active-branch message payloads from the latest compaction boundary.
func KeptRegionMessages(store *SessionFile) ([]json.RawMessage, int) {
	chain := store.BranchBridged()
	boundary := -1
	for i := len(chain) - 1; i >= 0; i-- {
		if chain[i].Type == "compaction" {
			boundary = i
			id := usageRawString(chain[i].Fields["firstKeptEntryId"])
			if id != "" {
				for j, e := range chain {
					if e.ID == id {
						boundary = j
						break
					}
				}
			}
			break
		}
	}
	out := make([]json.RawMessage, 0)
	for i, e := range chain {
		if i >= boundary && e.Type == "message" {
			out = append(out, e.Fields["message"])
		}
	}
	return out, boundary
}

// StoreContextUsage computes context usage for a whole store.
func StoreContextUsage(store *SessionFile, contextWindow *uint64) map[string]any {
	return ContextUsage(store.Branch(), contextWindow)
}
