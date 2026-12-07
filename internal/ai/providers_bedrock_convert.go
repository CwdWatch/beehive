package ai

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/csmoke66/beehive/internal/types"
)

func bedrockModelMatchCandidates(modelID string, modelName *string) []string {
	values := []string{modelID}
	if modelName != nil {
		values = append(values, *modelName)
	}
	out := make([]string, 0, len(values)*2)
	for _, value := range values {
		lower := strings.ToLower(value)
		dashed := strings.Map(func(r rune) rune {
			if r == '_' || r == '.' || r == ':' || unicode.IsSpace(r) {
				return '-'
			}
			return r
		}, lower)
		out = append(out, lower, dashed)
	}
	return out
}
func supportsBedrockAdaptiveThinking(modelID string, modelName *string) bool {
	for _, s := range bedrockModelMatchCandidates(modelID, modelName) {
		for _, pattern := range []string{"opus-4-6", "opus-4-7", "opus-4-8", "opus-5", "sonnet-4-6", "sonnet-5", "haiku-5", "fable-5", "mythos-5", "mythos-preview"} {
			if strings.Contains(s, pattern) {
				return true
			}
		}
	}
	return false
}
func supportsBedrockAlwaysOnAdaptiveThinking(modelID string, modelName *string) bool {
	for _, s := range bedrockModelMatchCandidates(modelID, modelName) {
		for _, pattern := range []string{"fable-5", "mythos-5", "mythos-preview", "opus-5-5", "opus-5.5"} {
			if strings.Contains(s, pattern) {
				return true
			}
		}
	}
	return false
}
func isAnthropicClaudeBedrockModel(model *Model) bool {
	id, name := strings.ToLower(model.ID), strings.ToLower(model.Name)
	return strings.Contains(id, "anthropic.claude") || strings.Contains(id, "anthropic/claude") || strings.Contains(name, "anthropic.claude") || strings.Contains(name, "anthropic/claude") || strings.Contains(name, "claude")
}
func supportsBedrockPromptCaching(model *Model) bool {
	candidates := bedrockModelMatchCandidates(model.ID, &model.Name)
	hasClaude := false
	for _, s := range candidates {
		if strings.Contains(s, "claude") {
			hasClaude = true
			break
		}
	}
	if !hasClaude {
		return os.Getenv("AWS_BEDROCK_FORCE_CACHE") == "1"
	}
	for _, s := range candidates {
		if strings.Contains(s, "-4-") || strings.Contains(s, "claude-3-7-sonnet") || strings.Contains(s, "claude-3-5-haiku") {
			return true
		}
		if generation, ok := bedrockClaudeGeneration(s); ok && generation >= 5 {
			return true
		}
	}
	return false
}
func bedrockClaudeGeneration(candidate string) (uint64, bool) {
	for _, family := range []string{"fable", "mythos", "opus", "sonnet", "haiku"} {
		marker := "claude-" + family + "-"
		i := strings.Index(candidate, marker)
		if i < 0 {
			continue
		}
		digits := ""
		for _, r := range candidate[i+len(marker):] {
			if r < '0' || r > '9' {
				break
			}
			digits += string(r)
		}
		if digits != "" {
			n, e := strconv.ParseUint(digits, 10, 64)
			return n, e == nil
		}
	}
	return 0, false
}
func supportsBedrockThinkingSignature(model *Model) bool { return isAnthropicClaudeBedrockModel(model) }
func normalizeBedrockToolCallID(id string) string {
	var out strings.Builder
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			out.WriteRune(r)
		} else {
			out.WriteByte('_')
		}
	}
	value := out.String()
	if len(value) > 64 {
		value = value[:64]
	}
	return value
}
func createBedrockImageBlock(mimeType, data string) map[string]any {
	format := map[string]string{"image/jpeg": "jpeg", "image/jpg": "jpeg", "image/png": "png", "image/gif": "gif", "image/webp": "webp"}[mimeType]
	if format == "" {
		panic("Unknown image type: " + mimeType)
	}
	if _, err := base64.StdEncoding.DecodeString(data); err != nil {
		panic("Invalid base64 image data for Bedrock image block")
	}
	return map[string]any{"format": format, "source": map[string]any{"bytes": data}}
}
func buildBedrockSystemPrompt(systemPrompt *string, model *Model, cacheRetention CacheRetention) []any {
	if systemPrompt == nil {
		return nil
	}
	blocks := []any{map[string]any{"text": SanitizeSurrogates(*systemPrompt)}}
	if cacheRetention != CacheRetentionNone && supportsBedrockPromptCaching(model) {
		blocks = append(blocks, map[string]any{"cachePoint": bedrockCachePoint(cacheRetention)})
	}
	return blocks
}
func bedrockCachePoint(retention CacheRetention) map[string]any {
	point := map[string]any{"type": "default"}
	if retention == CacheRetentionLong {
		point["ttl"] = "1h"
	}
	return point
}
func bedrockUserContentBlock(block types.UserContentBlock) map[string]any {
	payload := UserBlockPayloadFor(block)
	switch payload.Kind {
	case "text":
		return map[string]any{"text": SanitizeSurrogates(payload.Text)}
	case "image":
		return map[string]any{"image": createBedrockImageBlock(payload.MimeType, payload.Data)}
	case "video":
		return map[string]any{"text": UnsupportedVideoPlaceholder}
	default:
		return map[string]any{"text": SanitizeSurrogates(payload.Opaque)}
	}
}
func pushBedrockUserTurn(result *[]any, content []any) {
	if len(*result) > 0 {
		if last, ok := (*result)[len(*result)-1].(map[string]any); ok && last["role"] == "user" {
			if blocks, ok := last["content"].([]any); ok {
				last["content"] = append(blocks, content...)
				return
			}
		}
	}
	*result = append(*result, map[string]any{"role": "user", "content": content})
}
func convertBedrockMessages(ctx *Context, model *Model, cacheRetention CacheRetention) []any {
	transformed := transformMessagesWithNormalizer(ctx.Messages, model, func(id string, _ *Model, _ *types.AssistantMessage) *string {
		normalized := normalizeBedrockToolCallID(id)
		return &normalized
	})
	result := make([]any, 0, len(transformed))
	for i := 0; i < len(transformed); {
		message := transformed[i]
		switch {
		case message.User != nil:
			user := message.User
			content := make([]any, 0)
			if user.Content.Blocks == nil {
				content = append(content, map[string]any{"text": SanitizeSurrogates(user.Content.Text)})
			} else {
				for _, block := range user.Content.Blocks {
					content = append(content, bedrockUserContentBlock(block))
				}
			}
			pushBedrockUserTurn(&result, content)
			i++
		case message.Assistant != nil:
			assistant := message.Assistant
			if len(assistant.Content) == 0 {
				i++
				continue
			}
			content := make([]any, 0, len(assistant.Content))
			for _, block := range assistant.Content {
				switch block.Type {
				case "text":
					if block.Text != nil && strings.TrimSpace(block.Text.Text) != "" {
						content = append(content, map[string]any{"text": SanitizeSurrogates(block.Text.Text)})
					}
				case "toolCall":
					if block.ToolCall != nil {
						content = append(content, map[string]any{"toolUse": map[string]any{"toolUseId": block.ToolCall.ID, "name": block.ToolCall.Name, "input": block.ToolCall.Arguments}})
					}
				case "thinking":
					if block.Thinking == nil {
						continue
					}
					thinking := block.Thinking
					var signature *string
					if thinking.ThinkingSignature != nil && strings.TrimSpace(*thinking.ThinkingSignature) != "" {
						signature = thinking.ThinkingSignature
					}
					if thinking.Redacted != nil && *thinking.Redacted {
						if signature != nil {
							content = append(content, map[string]any{"reasoningContent": map[string]any{"redactedContent": *signature}})
						}
						continue
					}
					if strings.TrimSpace(thinking.Thinking) == "" && signature == nil {
						continue
					}
					if supportsBedrockThinkingSignature(model) {
						if signature == nil {
							content = append(content, map[string]any{"text": SanitizeSurrogates(thinking.Thinking)})
						} else {
							content = append(content, map[string]any{"reasoningContent": map[string]any{"reasoningText": map[string]any{"text": SanitizeSurrogates(thinking.Thinking), "signature": *signature}}})
						}
					} else {
						content = append(content, map[string]any{"reasoningContent": map[string]any{"reasoningText": map[string]any{"text": SanitizeSurrogates(thinking.Thinking)}}})
					}
				}
			}
			if len(content) > 0 {
				result = append(result, map[string]any{"role": "assistant", "content": content})
			}
			i++
		case message.ToolResult != nil:
			toolResults := make([]any, 0)
			j := i
			for j < len(transformed) && transformed[j].ToolResult != nil {
				current := transformed[j].ToolResult
				content := make([]any, 0, len(current.Content))
				for _, block := range current.Content {
					content = append(content, bedrockUserContentBlock(block))
				}
				status := "success"
				if current.IsError {
					status = "error"
				}
				toolResults = append(toolResults, map[string]any{"toolResult": map[string]any{"toolUseId": current.ToolCallID, "content": content, "status": status}})
				j++
			}
			pushBedrockUserTurn(&result, toolResults)
			i = j
		default:
			i++
		}
	}
	if cacheRetention != CacheRetentionNone && supportsBedrockPromptCaching(model) && len(result) > 0 {
		if last, ok := result[len(result)-1].(map[string]any); ok && last["role"] == "user" {
			if content, ok := last["content"].([]any); ok {
				last["content"] = append(content, map[string]any{"cachePoint": bedrockCachePoint(cacheRetention)})
			}
		}
	}
	return result
}
func convertBedrockToolConfig(tools []Tool, toolChoice *BedrockToolChoice) map[string]any {
	if len(tools) == 0 || (toolChoice != nil && toolChoice.Kind == "none") {
		return nil
	}
	converted := make([]any, 0, len(tools))
	for _, tool := range tools {
		var parameters any
		if len(tool.Parameters) > 0 {
			if json.Valid(tool.Parameters) {
				parameters = json.RawMessage(tool.Parameters)
			} else {
				parameters = map[string]any{}
			}
		}
		converted = append(converted, map[string]any{"toolSpec": map[string]any{"name": tool.Name, "description": tool.Description, "inputSchema": map[string]any{"json": parameters}}})
	}
	config := map[string]any{"tools": converted}
	if toolChoice != nil {
		switch toolChoice.Kind {
		case "auto":
			config["toolChoice"] = map[string]any{"auto": map[string]any{}}
		case "any":
			config["toolChoice"] = map[string]any{"any": map[string]any{}}
		case "tool":
			config["toolChoice"] = map[string]any{"tool": map[string]any{"name": toolChoice.Name}}
		}
	}
	return config
}
func mapBedrockThinkingLevelToEffort(model *Model, level ModelThinkingLevel) string {
	effective := ClampThinkingLevel(model, level)
	if mapped := model.ThinkingLevelMap[effective]; mapped != nil {
		switch *mapped {
		case "low", "medium", "high", "xhigh", "max":
			return *mapped
		}
	}
	switch effective {
	case ThinkingLevelMinimal, ThinkingLevelLow:
		return "low"
	case ThinkingLevelMedium:
		return "medium"
	case ThinkingLevelHigh, ThinkingLevelOff:
		return "high"
	case ThinkingLevelXhigh:
		return "xhigh"
	default:
		return "max"
	}
}
func mapBedrockStopReason(reason *string) StopReason {
	if reason == nil {
		return StopReasonError
	}
	switch *reason {
	case "end_turn", "stop_sequence":
		return StopReasonStop
	case "max_tokens", "model_context_window_exceeded":
		return StopReasonLength
	case "tool_use":
		return StopReasonToolUse
	default:
		return StopReasonError
	}
}
