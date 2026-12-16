package core

import (
	"encoding/json"

	"github.com/csmoke66/beehive/internal/agent"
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

// A summary precedes its retained tail, whose usage measured the discarded
// history. Older summaries may only have a timestamp to identify that tail.
func firstFreshUsage(messages []AgentMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		summary := messages[i]
		if summary.RoleName() != "compactionSummary" {
			continue
		}
		start := i + 1
		if n, ok := summary.Payload["retainedMessageCount"].(float64); ok && n >= 0 && n <= float64(len(messages)-start) {
			return start + int(n)
		}
		for ; start < len(messages); start++ {
			if a := messages[start].Assistant; a != nil && a.Timestamp > summary.Timestamp {
				break
			}
		}
		return start
	}
	return 0
}

// EstimateContextTokens estimates the visible conversation at four characters per token.
func EstimateContextTokens(messages []AgentMessage) ContextTokensEstimate {
	lastUsage := -1
	for i := firstFreshUsage(messages); i < len(messages); i++ {
		assistant := messages[i].Assistant
		if assistant == nil || assistant.StopReason == agent.StopReasonError || assistant.StopReason == agent.StopReasonAborted {
			continue
		}
		usage := types.Usage{Input: assistant.Usage.Input, Output: assistant.Usage.Output, CacheRead: assistant.Usage.CacheRead, CacheWrite: assistant.Usage.CacheWrite, TotalTokens: assistant.Usage.TotalTokens}
		if CalculateContextTokens(usage) > 0 {
			lastUsage = i
		}
	}
	mask := LoopReleaseMask(messages)
	if lastUsage >= 0 {
		measured := messages[lastUsage].Assistant.Usage
		usage := types.Usage{Input: measured.Input, Output: measured.Output, CacheRead: measured.CacheRead, CacheWrite: measured.CacheWrite, TotalTokens: measured.TotalTokens}
		total := CalculateContextTokens(usage)
		prior := LoopReleaseMask(messages[:lastUsage])
		for i := 0; i < lastUsage; i++ {
			if releaseEffect(prior, i) == releaseEffect(mask, i) {
				continue
			}
			before := estimateReleaseProjectedTokens(messages[i], releaseEffect(prior, i))
			after := estimateReleaseProjectedTokens(messages[i], releaseEffect(mask, i))
			if before > after {
				delta := before - after
				if delta > total {
					total = 0
				} else {
					total -= delta
				}
			}
		}
		for i := lastUsage + 1; i < len(messages); i++ {
			total = saturatingAdd(total, estimateReleaseProjectedTokens(messages[i], releaseEffect(mask, i)))
		}
		return ContextTokensEstimate{Tokens: total, LastUsageIndex: &lastUsage}
	}
	var total uint64
	for i, message := range messages {
		total = saturatingAdd(total, estimateReleaseProjectedTokens(message, releaseEffect(mask, i)))
	}
	return ContextTokensEstimate{Tokens: total}
}

func estimateReleaseProjectedTokens(message AgentMessage, effect ReleaseEffect) uint64 {
	switch effect {
	case ReleaseEffectOmit:
		return 0
	case ReleaseEffectBody:
		return uint64((len(RELEASED_TOOL_OUTPUT_PLACEHOLDER) + 3) / 4)
	default:
		return estimateProjectedTokens(message)
	}
}

func estimateProjectedTokens(message AgentMessage) uint64 {
	chars := uint64(0)
	switch message.RoleName() {
	case "assistant":
		if message.Assistant != nil {
			for _, block := range message.Assistant.Content {
				switch {
				case block.Text != nil:
					chars += uint64(len([]rune(block.Text.Text)))
				case block.Thinking != nil:
					chars += uint64(len([]rune(block.Thinking.Thinking)))
				case block.ToolCall != nil:
					chars += uint64(len([]rune(block.ToolCall.Name)))
					var args any
					if json.Unmarshal(block.ToolCall.Arguments, &args) == nil {
						encoded, _ := json.Marshal(args)
						chars += uint64(len([]rune(string(encoded))))
					}
				}
			}
		} else {
			var blocks []map[string]json.RawMessage
			if json.Unmarshal(message.Content, &blocks) == nil {
				for _, block := range blocks {
					var kind string
					_ = json.Unmarshal(block["type"], &kind)
					switch kind {
					case "text":
						var text struct {
							Text string `json:"text"`
						}
						if json.Unmarshal(block["text"], &text) == nil {
							chars += uint64(len([]rune(text.Text)))
						}
					case "thinking":
						var thinking struct {
							Thinking string `json:"thinking"`
						}
						if json.Unmarshal(block["thinking"], &thinking) == nil {
							chars += uint64(len([]rune(thinking.Thinking)))
						}
					case "toolCall":
						var call struct {
							Name      string          `json:"name"`
							Arguments json.RawMessage `json:"arguments"`
						}
						if json.Unmarshal(block["toolCall"], &call) == nil {
							chars += uint64(len([]rune(call.Name))) + uint64(len(call.Arguments))
						}
					}
				}
			}
		}
	case "user":
		if message.User != nil {
			raw, _ := json.Marshal(message.User.Content)
			chars += estimateUserContentChars(raw)
		} else {
			chars += estimateUserContentChars(message.Content)
		}
	case "toolResult":
		if message.ToolResult != nil {
			for _, block := range message.ToolResult.Content {
				if block.Text != nil {
					chars += uint64(len([]rune(block.Text.Text)))
				} else if block.Image != nil {
					chars += 4800
				} else if block.Video != nil {
					chars += 32768 * 4
				}
			}
		} else {
			chars += uint64(len([]rune(UserText(message.Content))))
		}
	case "bashExecution":
		if command, ok := message.Payload["command"].(string); ok {
			chars += uint64(len([]rune(command)))
		}
		if output, ok := message.Payload["output"].(string); ok {
			chars += uint64(len([]rune(output)))
		}
	case "branchSummary", "compactionSummary":
		if digest, ok := message.Payload["harnessDigest"].(string); ok {
			chars += uint64(len([]rune(digest)))
		}
		if summary, ok := message.Payload["summary"].(string); ok {
			chars += uint64(len([]rune(summary)))
		}
	case "custom":
		if content, ok := message.Payload["content"]; ok {
			raw, _ := json.Marshal(content)
			chars += estimateUserContentChars(raw)
		}
	default:
		chars += estimateUserContentChars(message.Content)
	}
	return (chars + 3) / 4
}

func estimateUserContentChars(raw json.RawMessage) uint64 {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return uint64(len([]rune(text)))
	}
	var blocks []map[string]json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return 0
	}
	var chars uint64
	for _, block := range blocks {
		var kind string
		_ = json.Unmarshal(block["type"], &kind)
		switch kind {
		case "text":
			var value string
			if json.Unmarshal(block["text"], &value) == nil {
				chars += uint64(len([]rune(value)))
				continue
			}
			var nested struct {
				Text string `json:"text"`
			}
			if json.Unmarshal(block["text"], &nested) == nil {
				chars += uint64(len([]rune(nested.Text)))
			}
		case "image":
			chars += 4800
		case "video":
			chars += 32768 * 4
		case "audio", "file":
			chars += types.DocumentEstimatedTokens * 4
		}
	}
	return chars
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
			if messageFromEntry(entry) != nil {
				points = append(points, i)
			}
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
	rows := make([]AgentMessage, len(entries))
	for i, entry := range entries {
		if entry.Type == "message" {
			_ = json.Unmarshal(entry.Fields.Values["message"], &rows[i])
		}
	}
	mask := LoopReleaseMask(rows)
	accumulated := uint64(0)
	cut := points[0]
	for i := endIndex - 1; i >= startIndex; i-- {
		message := messageFromEntry(entries[i])
		if message == nil {
			continue
		}
		size := estimateReleaseProjectedTokens(message.Loop, releaseEffect(mask, i))
		accumulated = saturatingAdd(accumulated, size)
		if accumulated >= keepRecentTokens {
			// A single oversized notice belongs in the summary, not in every
			// subsequent request. Keep the newest message if no later cut exists.
			boundary := i
			if entries[i].Type == "custom_message" && size > keepRecentTokens {
				boundary++
			}
			cut = points[len(points)-1]
			for _, point := range points {
				if point >= boundary {
					cut = point
					break
				}
			}
			break
		}
	}
	for cut > startIndex {
		previous := entries[cut-1]
		if previous.Type == "compaction" || messageFromEntry(previous) != nil {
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
