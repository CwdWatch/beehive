package ai

import (
	"encoding/json"
	"fmt"
	"strings"
)

type AnthropicCompactionReply struct {
	Summary                              *string
	Payload                              json.RawMessage
	Input, Output, CacheRead, CacheWrite uint64
	RequestID                            *string
}

// parseAnthropicCompactionReply accepts only the compaction terminal response shape.
func parseAnthropicCompactionReply(raw json.RawMessage, requestID *string) (AnthropicCompactionReply, error) {
	var reply struct {
		StopReason *string           `json:"stop_reason"`
		Content    []json.RawMessage `json:"content"`
		Usage      struct {
			Iterations []struct {
				Input      uint64 `json:"input_tokens"`
				Output     uint64 `json:"output_tokens"`
				CacheRead  uint64 `json:"cache_read_input_tokens"`
				CacheWrite uint64 `json:"cache_creation_input_tokens"`
			} `json:"iterations"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return AnthropicCompactionReply{}, fmt.Errorf("decode Anthropic compaction reply: %w", err)
	}
	var block json.RawMessage
	var content *string
	for _, candidate := range reply.Content {
		var item struct {
			Type    string  `json:"type"`
			Content *string `json:"content"`
		}
		if json.Unmarshal(candidate, &item) == nil && item.Type == "compaction" {
			block = candidate
			content = item.Content
			break
		}
	}
	if block == nil || reply.StopReason == nil || *reply.StopReason != "compaction" {
		reason := "none"
		if reply.StopReason != nil {
			reason = *reply.StopReason
		}
		return AnthropicCompactionReply{}, fmt.Errorf("Anthropic returned no compaction block (stop_reason: %s)", reason)
	}
	out := AnthropicCompactionReply{Payload: append(json.RawMessage(nil), block...), RequestID: requestID}
	if content != nil && strings.TrimSpace(*content) != "" {
		out.Summary = content
	}
	for _, it := range reply.Usage.Iterations {
		out.Input += it.Input
		out.Output += it.Output
		out.CacheRead += it.CacheRead
		out.CacheWrite += it.CacheWrite
	}
	return out, nil
}
