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
	view, _ := store.windowView()
	return sessionStats(store, contextWindow, view.OlderPathStats)
}

func sessionStats(store *SessionFile, contextWindow *uint64, olderPathStats json.RawMessage) map[string]any {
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
	if len(olderPathStats) > 0 {
		var older core.WindowStats
		if json.Unmarshal(olderPathStats, &older) == nil {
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
	}{usage["tokens"], usage["contextWindow"], percent})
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
