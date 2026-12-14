package ai

import (
	"encoding/json"
	"fmt"
	shared "github.com/csmoke66/beehive/internal/types"
	"strings"
)

func normalizeToolCallID(id string) string {
	var b strings.Builder
	count := 0
	for _, r := range id {
		if count == 64 {
			break
		}
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			r = '_'
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

func convertAnthropicBlocksArray(content []UserContentBlock) []any {
	blocks := make([]any, 0, len(content))
	for _, b := range content {
		payload := UserBlockPayloadFor(b)
		switch payload.Kind {
		case "text":
			blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(payload.Text)})
		case "image":
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": payload.MimeType, "data": payload.Data}})
		case "video":
			blocks = append(blocks, map[string]any{"type": "text", "text": "(video omitted: this provider does not support video input)"})
		case "audio":
			blocks = append(blocks, map[string]any{"type": "text", "text": nonAudioUserPlaceholder})
		case "file":
			blocks = append(blocks, anthropicDocumentBlock(payload))
		default:
			blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(payload.Opaque)})
		}
	}
	return blocks
}

func convertContentBlocks(content []UserContentBlock) any {
	hasImage := false
	for _, b := range content {
		if b.Type == "image" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		parts := make([]string, 0, len(content))
		for _, b := range content {
			switch b.Type {
			case "text":
				parts = append(parts, SanitizeSurrogates(b.Text))
			case "image":
				parts = append(parts, b.Data)
			case "video":
				parts = append(parts, "(video omitted: this provider does not support video input)")
			default:
				parts = append(parts, opaqueUserContentText(b.Raw))
			}
		}
		return SanitizeSurrogates(strings.Join(parts, "\n"))
	}
	blocks := make([]any, 0, len(content))
	hasText := false
	for _, b := range content {
		switch b.Type {
		case "text":
			blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(b.Text)})
			hasText = true
		case "image":
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": b.MimeType, "data": b.Data}})
		case "video":
			blocks = append(blocks, map[string]any{"type": "text", "text": "(video omitted: this provider does not support video input)"})
			hasText = true
		default:
			blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(opaqueUserContentText(b.Raw))})
			hasText = true
		}
	}
	if !hasText {
		blocks = append([]any{map[string]any{"type": "text", "text": "(see attached image)"}}, blocks...)
	}
	return blocks
}
func remoteCompactionReplay(user *UserMessage, model *Model) (json.RawMessage, *string, bool) {
	if user == nil {
		return nil, nil, false
	}
	raw, ok := user.Rest.Values["remoteCompaction"]
	if !ok {
		return nil, nil, false
	}
	var r struct {
		Remote struct {
			Provider string          `json:"provider"`
			Model    string          `json:"model"`
			Payload  json.RawMessage `json:"payload"`
		} `json:"remote"`
		ExtraText *string `json:"extraText"`
	}
	if json.Unmarshal(raw, &r) != nil || r.Remote.Provider != model.Provider || r.Remote.Model != model.ID || len(r.Remote.Payload) == 0 {
		return nil, nil, false
	}
	return r.Remote.Payload, r.ExtraText, true
}
func anthropicRequiresThinkingSignature(model *Model) bool {
	if model.Compat != nil {
		var v struct {
			Requires *bool `json:"requiresThinkingSignature"`
		}
		raw, _ := json.Marshal(model.Compat.Raw)
		if json.Unmarshal(raw, &v) == nil && v.Requires != nil {
			return *v.Requires
		}
	}
	return model.Provider == "anthropic" || strings.Contains(strings.ToLower(model.ID), "claude")
}
func convertAnthropicAssistantBlock(b AssistantContentBlock, isOAuth, requiresSignature bool) (map[string]any, bool) {
	switch b.Type {
	case "text":
		if b.Text == nil || strings.TrimSpace(b.Text.Text) == "" {
			return nil, false
		}
		return map[string]any{"type": "text", "text": SanitizeSurrogates(b.Text.Text)}, true
	case "thinking":
		if b.Thinking == nil {
			return nil, false
		}
		v := b.Thinking
		if v.Redacted != nil && *v.Redacted {
			return map[string]any{"type": "redacted_thinking", "data": valueOrEmpty(v.ThinkingSignature)}, true
		}
		sig := valueOrEmpty(v.ThinkingSignature)
		if strings.TrimSpace(v.Thinking) == "" && strings.TrimSpace(sig) == "" {
			return nil, false
		}
		if strings.TrimSpace(sig) == "" {
			if requiresSignature {
				return nil, false
			}
			return map[string]any{"type": "thinking", "thinking": SanitizeSurrogates(v.Thinking)}, true
		}
		return map[string]any{"type": "thinking", "thinking": SanitizeSurrogates(v.Thinking), "signature": sig}, true
	case "toolCall":
		if b.ToolCall == nil {
			return nil, false
		}
		name := b.ToolCall.Name
		if isOAuth {
			name = toClaudeCodeName(name)
		}
		return map[string]any{"type": "tool_use", "id": b.ToolCall.ID, "name": name, "input": b.ToolCall.Arguments}, true
	default:
		return nil, false
	}
}
func valueOrEmpty(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// ConvertMessages maps internal turns into the Messages API role/content shape.
func ConvertMessages(context *Context, model *Model, isOAuth bool, cache *CacheControl) []any {
	if context == nil || model == nil {
		return nil
	}
	out := make([]any, 0, len(context.Messages))
	requiresSignature := anthropicRequiresThinkingSignature(model)
	transformed := transformMessagesWithNormalizer(context.Messages, model, func(id string, _ *shared.Model, _ *shared.AssistantMessage) *string {
		normalized := normalizeToolCallID(id)
		return &normalized
	})
	for i := 0; i < len(transformed); {
		msg := transformed[i]
		if msg.User != nil {
			if payload, extra, ok := remoteCompactionReplay(msg.User, model); ok {
				out = append(out, map[string]any{"role": "assistant", "content": []any{payload}})
				if extra != nil {
					out = append(out, map[string]any{"role": "user", "content": SanitizeSurrogates(*extra)})
				}
				i++
				continue
			}
		}
		switch {
		case msg.User != nil:
			u := msg.User
			if len(u.Content.Blocks) == 0 {
				if strings.TrimSpace(u.Content.Text) != "" {
					out = append(out, map[string]any{"role": "user", "content": SanitizeSurrogates(u.Content.Text)})
				}
				i++
				continue
			}
			content := convertAnthropicBlocksArray(u.Content.Blocks)
			if blocks, ok := any(content).([]any); ok {
				filtered := blocks[:0]
				for _, it := range blocks {
					m, ok := it.(map[string]any)
					if !ok || m["type"] != "text" || strings.TrimSpace(fmt.Sprint(m["text"])) != "" {
						filtered = append(filtered, it)
					}
				}
				if len(filtered) > 0 {
					out = append(out, map[string]any{"role": "user", "content": filtered})
				}
			} else if strings.TrimSpace(fmt.Sprint(content)) != "" {
				out = append(out, map[string]any{"role": "user", "content": content})
			}
			i++
		case msg.Assistant != nil:
			blocks := make([]any, 0, len(msg.Assistant.Content))
			for _, b := range msg.Assistant.Content {
				if v, ok := convertAnthropicAssistantBlock(b, isOAuth, requiresSignature); ok {
					blocks = append(blocks, v)
				}
			}
			if len(blocks) > 0 {
				out = append(out, map[string]any{"role": "assistant", "content": blocks})
			}
			i++
		case msg.ToolResult != nil:
			results := make([]any, 0)
			for i < len(transformed) && transformed[i].ToolResult != nil {
				r := transformed[i].ToolResult
				results = append(results, map[string]any{"type": "tool_result", "tool_use_id": r.ToolCallID, "content": convertContentBlocks(r.Content), "is_error": r.IsError})
				i++
			}
			out = append(out, map[string]any{"role": "user", "content": results})
		default:
			i++
		}
	}
	if cache != nil && len(out) > 0 {
		last := out[len(out)-1].(map[string]any)
		if last["role"] == "user" {
			switch content := last["content"].(type) {
			case string:
				last["content"] = []any{map[string]any{"type": "text", "text": content, "cache_control": cache}}
			case []any:
				if len(content) > 0 {
					if block, ok := content[len(content)-1].(map[string]any); ok {
						switch block["type"] {
						case "text", "image", "document", "tool_result":
							block["cache_control"] = cache
						}
					}
				}
			}
		}
	}
	return out
}
func ConvertTools(tools []Tool, isOAuth, eager bool, cache *CacheControl) []any {
	out := make([]any, 0, len(tools))
	for i, t := range tools {
		name := t.Name
		if isOAuth {
			name = toClaudeCodeName(name)
		}
		var params map[string]json.RawMessage
		_ = json.Unmarshal(t.Parameters, &params)
		properties := json.RawMessage(`{}`)
		required := json.RawMessage(`[]`)
		if v, ok := params["properties"]; ok {
			properties = v
		}
		if v, ok := params["required"]; ok {
			required = v
		}
		var schema any
		_ = json.Unmarshal(properties, &schema)
		var req any
		_ = json.Unmarshal(required, &req)
		entry := map[string]any{"name": name, "description": t.Description, "input_schema": map[string]any{"type": "object", "properties": schema, "required": req}}
		if eager {
			entry["eager_input_streaming"] = true
		}
		if cache != nil && i == len(tools)-1 {
			entry["cache_control"] = cache
		}
		out = append(out, entry)
	}
	return out
}
func mapStopReason(reason string) (StopReason, error) {
	switch reason {
	case "end_turn", "pause_turn", "stop_sequence":
		return shared.StopReasonStop, nil
	case "max_tokens":
		return shared.StopReasonLength, nil
	case "tool_use":
		return shared.StopReasonToolUse, nil
	case "refusal", "sensitive":
		return shared.StopReasonError, nil
	default:
		return "", fmt.Errorf("Unhandled stop reason: %s", reason)
	}
}
