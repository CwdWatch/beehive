package daemon

import (
	"encoding/json"
	"math"
	"strings"
)

// SessionStats computes transcript counts, usage totals, and estimated context load.
// A missing or zero context window omits contextUsage.
func SessionStats(store *SessionFile, contextWindow *uint64) map[string]any {
	branch, _ := store.BranchPath(store.LeafID)
	messages := make([]json.RawMessage, 0)
	counts := map[string]uint64{"userMessages": 0, "assistantMessages": 0, "toolCalls": 0, "toolResults": 0}
	var input, output, cacheRead, cacheWrite uint64
	var cost float64
	for _, entry := range branch {
		if entry.Type != "message" {
			continue
		}
		raw := entry.Fields["message"]
		messages = append(messages, raw)
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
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
			if usage, ok := m["usage"].(map[string]any); ok {
				input += uintField(usage, "input")
				output += uintField(usage, "output")
				cacheRead += uintField(usage, "cacheRead")
				cacheWrite += uintField(usage, "cacheWrite")
				if c, ok := usage["cost"].(float64); ok {
					cost += c
				}
			}
		case "toolResult":
			counts["toolResults"]++
		}
	}
	counts["totalMessages"] = uint64(len(messages))
	result := map[string]any{"sessionFile": store.Path, "sessionId": store.Header.ID, "userMessages": counts["userMessages"], "assistantMessages": counts["assistantMessages"], "toolCalls": counts["toolCalls"], "toolResults": counts["toolResults"], "totalMessages": counts["totalMessages"], "tokens": map[string]uint64{"input": input, "output": output, "cacheRead": cacheRead, "cacheWrite": cacheWrite, "total": input + output + cacheRead + cacheWrite}, "cost": cost}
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
			if validUsage(messages[i]) {
				anchor = i
			}
		}
		var tokenValue any
		if lastCompact >= 0 {
			hasPost := false
			for i := lastCompact + 1; i < len(branch); i++ {
				if branch[i].Type == "message" && validUsage(branch[i].Fields["message"]) {
					hasPost = true
				}
			}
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
func uintField(m map[string]any, k string) uint64 {
	n, _ := m[k].(float64)
	if n > 0 && n < float64(math.MaxUint64) {
		return uint64(n)
	}
	return 0
}
func validUsage(raw json.RawMessage) bool {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m["role"] != "assistant" {
		return false
	}
	u, ok := m["usage"].(map[string]any)
	return ok && (uintField(u, "input")+uintField(u, "output")+uintField(u, "cacheRead")+uintField(u, "cacheWrite") > 0)
}
func estimateContext(msgs []json.RawMessage, anchor int) any {
	var tokens uint64
	start := 0
	if anchor >= 0 {
		var m map[string]any
		_ = json.Unmarshal(msgs[anchor], &m)
		u, _ := m["usage"].(map[string]any)
		tokens = uintField(u, "input") + uintField(u, "cacheRead") + uintField(u, "cacheWrite")
		start = anchor + 1
	}
	for _, raw := range msgs[start:] {
		tokens += uint64((len(strings.TrimSpace(string(raw))) + 3) / 4)
	}
	return tokens
}
