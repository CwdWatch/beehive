package core

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
)

const DefaultReserveTokens uint64 = 16384
const DefaultKeepRecentTokens uint64 = 20000

// CompactionRuntimeSettings defines the resolved runtime compaction thresholds.
type CompactionRuntimeSettings struct {
	Enabled          bool
	ReserveTokens    uint64
	KeepRecentTokens uint64
}

func DefaultCompactionSettings() CompactionRuntimeSettings {
	return CompactionRuntimeSettings{Enabled: true, ReserveTokens: DefaultReserveTokens, KeepRecentTokens: DefaultKeepRecentTokens}
}

// CalculateContextTokens returns the provider's measured input total, or its component sum.
func CalculateContextTokens(usage types.Usage) uint64 {
	if usage.TotalTokens > 0 {
		return usage.TotalTokens
	}
	return saturatingAdd(saturatingAdd(usage.Input, usage.Output), saturatingAdd(usage.CacheRead, usage.CacheWrite))
}

// ContextTokensEstimate records the context estimate and usage anchor.
type ContextTokensEstimate struct {
	Tokens         uint64
	LastUsageIndex *int
}

// CutPointResult records a retained cut boundary.
type CutPointResult struct {
	FirstKeptEntryIndex int
	TurnStartIndex      *int
	IsSplitTurn         bool
}

// EstimateContextTokens estimates the visible conversation at four characters per token.
func EstimateContextTokens(messages []AgentMessage) ContextTokensEstimate {
	lastUsage := -1
	for i := range messages {
		if messages[i].Assistant != nil {
			lastUsage = i
		}
	}
	if lastUsage >= 0 {
		measured := messages[lastUsage].Assistant.Usage
		usage := types.Usage{Input: measured.Input, Output: measured.Output, CacheRead: measured.CacheRead, CacheWrite: measured.CacheWrite, TotalTokens: measured.TotalTokens}
		total := CalculateContextTokens(usage)
		for _, message := range messages[lastUsage+1:] {
			total += estimateProjectedTokens(message)
		}
		return ContextTokensEstimate{Tokens: total, LastUsageIndex: &lastUsage}
	}
	var total uint64
	for _, message := range messages {
		total += estimateProjectedTokens(message)
	}
	return ContextTokensEstimate{Tokens: total}
}

func estimateProjectedTokens(message AgentMessage) uint64 {
	data, err := json.Marshal(message)
	if err != nil {
		return 0
	}
	return uint64(len(data)) / 4
}

// FindValidCutPoints returns entries that can begin a retained suffix.
func FindValidCutPoints(entries []FileEntry, startIndex, endIndex int) []int {
	points := make([]int, 0)
	if startIndex < 0 {
		startIndex = 0
	}
	if endIndex > len(entries) {
		endIndex = len(entries)
	}
	for i := startIndex; i < endIndex; i++ {
		entry := entries[i]
		switch entry.Type {
		case "message":
			if message := messageFromEntry(entry); message != nil && message.Role != "toolResult" {
				points = append(points, i)
			}
		case "branch_summary", "custom_message":
			points = append(points, i)
		}
	}
	return points
}

// FindCutPoint keeps the newest complete turn suffix meeting the token target.
func FindCutPoint(entries []FileEntry, startIndex, endIndex int, keepRecentTokens uint64) CutPointResult {
	if startIndex < 0 {
		startIndex = 0
	}
	if endIndex > len(entries) {
		endIndex = len(entries)
	}
	points := FindValidCutPoints(entries, startIndex, endIndex)
	if len(points) == 0 {
		return CutPointResult{FirstKeptEntryIndex: startIndex}
	}
	accumulated := uint64(0)
	cut := points[0]
	for i := endIndex - 1; i >= startIndex; i-- {
		if entries[i].Type != "message" {
			continue
		}
		message := messageFromEntry(entries[i])
		if message == nil {
			continue
		}
		accumulated += estimateProjectedTokens(message.Loop)
		if accumulated >= keepRecentTokens {
			cut = points[len(points)-1]
			for _, point := range points {
				if point >= i {
					cut = point
					break
				}
			}
			break
		}
	}
	for cut > startIndex {
		previous := entries[cut-1]
		if previous.Type == "compaction" || previous.Type == "message" {
			break
		}
		cut--
	}
	message := messageFromEntry(entries[cut])
	isUser := message != nil && message.Role == "user"
	var turnStart *int
	if !isUser {
		for i := cut; i >= startIndex; i-- {
			entry := entries[i]
			if entry.Type == "branch_summary" || entry.Type == "custom_message" {
				value := i
				turnStart = &value
				break
			}
			if entry.Type == "message" {
				msg := messageFromEntry(entry)
				if msg != nil && (msg.Role == "user" || msg.Role == "bashExecution") {
					value := i
					turnStart = &value
					break
				}
			}
		}
	}
	return CutPointResult{FirstKeptEntryIndex: cut, TurnStartIndex: turnStart, IsSplitTurn: !isUser && turnStart != nil}
}
