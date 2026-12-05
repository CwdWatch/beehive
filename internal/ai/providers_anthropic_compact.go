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

func replaysRemoteCompaction(model *Model, context *Context) bool {
	for _, message := range context.Messages {
		if message.User == nil {
			continue
		}
		if _, _, ok := remoteCompactionReplay(message.User, model); ok {
			return true
		}
	}
	return false
}

// parseAnthropicCompactionReply accepts only the compaction terminal response shape.
func parseAnthropicCompactionReply(raw json.RawMessage, requestID *string) (AnthropicCompactionReply, error) {
	var reply map[string]json.RawMessage
	if err := json.Unmarshal(raw, &reply); err != nil {
		if !json.Valid(raw) {
			return AnthropicCompactionReply{}, fmt.Errorf("decode Anthropic compaction reply: %w", err)
		}
		reply = nil
	}
	var stopReason *string
	if rawReason, ok := reply["stop_reason"]; ok {
		var reason string
		if json.Unmarshal(rawReason, &reason) == nil {
			stopReason = &reason
		}
	}
	var block json.RawMessage
	var summary *string
	var content []json.RawMessage
	if rawContent, ok := reply["content"]; ok {
		_ = json.Unmarshal(rawContent, &content)
	}
	for _, candidate := range content {
		var item map[string]json.RawMessage
		if json.Unmarshal(candidate, &item) != nil {
			continue
		}
		var blockType string
		if json.Unmarshal(item["type"], &blockType) != nil || blockType != "compaction" {
			continue
		}
		block = append(json.RawMessage(nil), candidate...)
		var text string
		if json.Unmarshal(item["content"], &text) == nil && strings.TrimSpace(text) != "" {
			summary = &text
		}
		break
	}
	if block == nil || stopReason == nil || *stopReason != "compaction" {
		reason := "none"
		if stopReason != nil {
			reason = *stopReason
		}
		return AnthropicCompactionReply{}, fmt.Errorf("Anthropic returned no compaction block (stop_reason: %s)", reason)
	}
	out := AnthropicCompactionReply{Summary: summary, Payload: block, RequestID: requestID}
	count := func(fields map[string]json.RawMessage, key string) uint64 {
		var value uint64
		_ = json.Unmarshal(fields[key], &value)
		return value
	}
	var usage map[string]json.RawMessage
	if rawUsage, ok := reply["usage"]; ok && json.Unmarshal(rawUsage, &usage) == nil {
		var iterations []json.RawMessage
		if json.Unmarshal(usage["iterations"], &iterations) == nil {
			for _, rawIteration := range iterations {
				var iteration map[string]json.RawMessage
				if json.Unmarshal(rawIteration, &iteration) != nil {
					continue
				}
				out.Input += count(iteration, "input_tokens")
				out.Output += count(iteration, "output_tokens")
				out.CacheRead += count(iteration, "cache_read_input_tokens")
				out.CacheWrite += count(iteration, "cache_creation_input_tokens")
			}
		}
	}
	return out, nil
}
