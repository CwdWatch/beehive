package ai

import (
	"encoding/json"
	"fmt"
	shared "github.com/csmoke66/beehive/internal/types"
	"strings"
)

// buildMistralChatPayload assembles the Conversations request body.
func buildMistralChatPayload(model *Model, context *Context, transformed []shared.Message, options MistralOptions) map[string]any {
	supportsImages := false
	for _, input := range model.Input {
		if input == shared.ModelInputImage {
			supportsImages = true
		}
	}
	messages := mistralChatMessages(transformed, supportsImages)
	if context.SystemPrompt != nil {
		messages = append([]any{map[string]any{"role": "system", "content": SanitizeSurrogates(*context.SystemPrompt)}}, messages...)
	}
	payload := map[string]any{"model": model.ID, "stream": true, "messages": messages}
	if len(context.Tools) > 0 {
		tools := make([]any, 0, len(context.Tools))
		for _, tool := range context.Tools {
			var params any
			_ = json.Unmarshal(tool.Parameters, &params)
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": tool.Name, "description": tool.Description, "parameters": params, "strict": false}})
		}
		payload["tools"] = tools
	}
	if options.Base.Temperature != nil {
		payload["temperature"] = *options.Base.Temperature
	}
	if options.Base.MaxTokens != nil {
		payload["max_tokens"] = *options.Base.MaxTokens
	}
	if options.ToolChoice != nil {
		b, _ := json.Marshal(options.ToolChoice)
		var v any
		_ = json.Unmarshal(b, &v)
		payload["tool_choice"] = v
	}
	if options.PromptMode != nil {
		payload["prompt_mode"] = options.PromptMode.String()
	}
	if options.ReasoningEffort != nil {
		payload["reasoning_effort"] = options.ReasoningEffort.String()
	}
	return payload
}

func mistralChatMessages(messages []shared.Message, supportsImages bool) []any {
	result := []any{}
	for _, msg := range messages {
		if msg.User != nil {
			u := msg.User.Content
			if len(u.Blocks) == 0 {
				result = append(result, map[string]any{"role": "user", "content": SanitizeSurrogates(u.Text)})
				continue
			}
			hadImage := false
			content := []any{}
			for _, b := range u.Blocks {
				switch b.Type {
				case "text":
					content = append(content, map[string]any{"type": "text", "text": SanitizeSurrogates(b.Text)})
				case "image":
					hadImage = true
					if supportsImages {
						content = append(content, map[string]any{"type": "image_url", "image_url": fmt.Sprintf("data:%s;base64,%s", b.MimeType, b.Data)})
					}
				case "video":
					content = append(content, map[string]any{"type": "text", "text": UnsupportedVideoPlaceholder})
				case "opaque":
					content = append(content, map[string]any{"type": "text", "text": SanitizeSurrogates(string(b.Raw))})
				}
			}
			if len(content) > 0 {
				result = append(result, map[string]any{"role": "user", "content": content})
			} else if hadImage && !supportsImages {
				result = append(result, map[string]any{"role": "user", "content": "(image omitted: model does not support images)"})
			}
			continue
		}
		if msg.Assistant != nil {
			parts, calls := []any{}, []any{}
			for _, b := range msg.Assistant.Content {
				switch b.Type {
				case "text":
					if b.Text != nil && strings.TrimSpace(b.Text.Text) != "" {
						parts = append(parts, map[string]any{"type": "text", "text": SanitizeSurrogates(b.Text.Text)})
					}
				case "thinking":
					if b.Thinking != nil && strings.TrimSpace(b.Thinking.Thinking) != "" {
						parts = append(parts, map[string]any{"type": "thinking", "thinking": []any{map[string]any{"type": "text", "text": SanitizeSurrogates(b.Thinking.Thinking)}}})
					}
				case "toolCall":
					if b.ToolCall != nil {
						args, _ := json.Marshal(b.ToolCall.Arguments)
						calls = append(calls, map[string]any{"id": b.ToolCall.ID, "type": "function", "function": map[string]any{"name": b.ToolCall.Name, "arguments": string(args)}, "index": 0})
					}
				}
			}
			if len(parts)+len(calls) > 0 {
				out := map[string]any{"role": "assistant"}
				if len(parts) > 0 {
					out["content"] = parts
				}
				if len(calls) > 0 {
					out["tool_calls"] = calls
				}
				result = append(result, out)
			}
			continue
		}
		if msg.ToolResult != nil {
			tr := msg.ToolResult
			texts := []string{}
			hasImage := false
			imageParts := []any{}
			for _, b := range tr.Content {
				switch b.Type {
				case "text":
					texts = append(texts, SanitizeSurrogates(b.Text))
				case "video":
					texts = append(texts, UnsupportedVideoPlaceholder)
				case "image":
					hasImage = true
					if supportsImages {
						imageParts = append(imageParts, map[string]any{"type": "image_url", "image_url": fmt.Sprintf("data:%s;base64,%s", b.MimeType, b.Data)})
					}
				}
			}
			content := []any{map[string]any{"type": "text", "text": buildMistralToolResultText(strings.Join(texts, "\n"), hasImage, supportsImages, tr.IsError)}}
			content = append(content, imageParts...)
			result = append(result, map[string]any{"role": "tool", "tool_call_id": tr.ToolCallID, "name": tr.ToolName, "content": content})
		}
	}
	return result
}

func buildMistralToolResultText(text string, hasImages, supportsImages, isError bool) string {
	trimmed := strings.TrimSpace(text)
	prefix := ""
	if isError {
		prefix = "[tool error] "
	}
	if trimmed != "" {
		suffix := ""
		if hasImages && !supportsImages {
			suffix = "\n[tool image omitted: model does not support images]"
		}
		return prefix + trimmed + suffix
	}
	if hasImages {
		if supportsImages {
			if isError {
				return "[tool error] (see attached image)"
			}
			return "(see attached image)"
		}
		if isError {
			return "[tool error] (image omitted: model does not support images)"
		}
		return "(image omitted: model does not support images)"
	}
	if isError {
		return "[tool error] (no tool output)"
	}
	return "(no tool output)"
}
