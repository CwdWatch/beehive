package ai

import (
	"encoding/json"
	"fmt"
	shared "github.com/csmoke66/beehive/internal/types"
	"strings"
)

type mistralJSONField struct {
	name  string
	value any
}

func mistralJSONObject(fields ...mistralJSONField) shared.OrderedObject {
	object := shared.NewOrderedObject()
	for _, field := range fields {
		raw, err := json.Marshal(field.value)
		if err != nil {
			raw = []byte("null")
		}
		object.Set(field.name, raw)
	}
	return object
}

// buildMistralChatPayload assembles the Conversations request body.
func buildMistralChatPayload(model *Model, context *Context, transformed []shared.Message, options MistralOptions) shared.OrderedObject {
	supportsImages := false
	for _, input := range model.Input {
		if input == shared.ModelInputImage {
			supportsImages = true
			break
		}
	}
	messages := mistralChatMessages(transformed, supportsImages)
	if context.SystemPrompt != nil {
		messages = append([]any{mistralJSONObject(
			mistralJSONField{"role", "system"},
			mistralJSONField{"content", SanitizeSurrogates(*context.SystemPrompt)},
		)}, messages...)
	}
	fields := []mistralJSONField{
		{"model", model.ID},
		{"stream", true},
		{"messages", messages},
	}
	if len(context.Tools) > 0 {
		tools := make([]any, 0, len(context.Tools))
		for _, tool := range context.Tools {
			tools = append(tools, mistralJSONObject(
				mistralJSONField{"type", "function"},
				mistralJSONField{"function", mistralJSONObject(
					mistralJSONField{"name", tool.Name},
					mistralJSONField{"description", tool.Description},
					mistralJSONField{"parameters", json.RawMessage(tool.Parameters)},
					mistralJSONField{"strict", false},
				)},
			))
		}
		fields = append(fields, mistralJSONField{"tools", tools})
	}
	if options.Base.Temperature != nil {
		fields = append(fields, mistralJSONField{"temperature", *options.Base.Temperature})
	}
	if options.Base.MaxTokens != nil {
		fields = append(fields, mistralJSONField{"max_tokens", *options.Base.MaxTokens})
	}
	if options.ToolChoice != nil {
		fields = append(fields, mistralJSONField{"tool_choice", options.ToolChoice})
	}
	if options.PromptMode != nil {
		fields = append(fields, mistralJSONField{"prompt_mode", options.PromptMode.String()})
	}
	if options.ReasoningEffort != nil {
		fields = append(fields, mistralJSONField{"reasoning_effort", options.ReasoningEffort.String()})
	}
	return mistralJSONObject(fields...)
}

func mistralChatMessages(messages []shared.Message, supportsImages bool) []any {
	result := []any{}
	for _, msg := range messages {
		if msg.User != nil {
			u := msg.User.Content
			if len(u.Blocks) == 0 {
				result = append(result, mistralJSONObject(
					mistralJSONField{"role", "user"},
					mistralJSONField{"content", SanitizeSurrogates(u.Text)},
				))
				continue
			}
			hadImage := false
			content := []any{}
			for _, block := range u.Blocks {
				payload := UserBlockPayloadFor(block)
				switch payload.Kind {
				case "text":
					content = append(content, mistralJSONObject(
						mistralJSONField{"type", "text"},
						mistralJSONField{"text", SanitizeSurrogates(payload.Text)},
					))
				case "image":
					hadImage = true
					if supportsImages {
						content = append(content, mistralJSONObject(
							mistralJSONField{"type", "image_url"},
							mistralJSONField{"image_url", fmt.Sprintf("data:%s;base64,%s", payload.MimeType, payload.Data)},
						))
					}
				case "video":
					content = append(content, mistralJSONObject(
						mistralJSONField{"type", "text"},
						mistralJSONField{"text", UnsupportedVideoPlaceholder},
					))
				case "opaque":
					content = append(content, mistralJSONObject(
						mistralJSONField{"type", "text"},
						mistralJSONField{"text", SanitizeSurrogates(payload.Opaque)},
					))
				}
			}
			if len(content) > 0 {
				result = append(result, mistralJSONObject(
					mistralJSONField{"role", "user"},
					mistralJSONField{"content", content},
				))
			} else if hadImage && !supportsImages {
				result = append(result, mistralJSONObject(
					mistralJSONField{"role", "user"},
					mistralJSONField{"content", "(image omitted: model does not support images)"},
				))
			}
			continue
		}
		if msg.Assistant != nil {
			parts, calls := []any{}, []any{}
			for _, block := range msg.Assistant.Content {
				switch block.Type {
				case "text":
					if block.Text != nil && strings.TrimSpace(block.Text.Text) != "" {
						parts = append(parts, mistralJSONObject(
							mistralJSONField{"type", "text"},
							mistralJSONField{"text", SanitizeSurrogates(block.Text.Text)},
						))
					}
				case "thinking":
					if block.Thinking != nil && strings.TrimSpace(block.Thinking.Thinking) != "" {
						parts = append(parts, mistralJSONObject(
							mistralJSONField{"type", "thinking"},
							mistralJSONField{"thinking", []any{mistralJSONObject(
								mistralJSONField{"type", "text"},
								mistralJSONField{"text", SanitizeSurrogates(block.Thinking.Thinking)},
							)}},
						))
					}
				case "toolCall":
					if block.ToolCall != nil {
						arguments, err := json.Marshal(block.ToolCall.Arguments)
						if err != nil {
							arguments = []byte("{}")
						}
						calls = append(calls, mistralJSONObject(
							mistralJSONField{"id", block.ToolCall.ID},
							mistralJSONField{"type", "function"},
							mistralJSONField{"function", mistralJSONObject(
								mistralJSONField{"name", block.ToolCall.Name},
								mistralJSONField{"arguments", string(arguments)},
							)},
							mistralJSONField{"index", 0},
						))
					}
				}
			}
			if len(parts)+len(calls) > 0 {
				fields := []mistralJSONField{{"role", "assistant"}}
				if len(parts) > 0 {
					fields = append(fields, mistralJSONField{"content", parts})
				}
				if len(calls) > 0 {
					fields = append(fields, mistralJSONField{"tool_calls", calls})
				}
				result = append(result, mistralJSONObject(fields...))
			}
			continue
		}
		if msg.ToolResult != nil {
			tr := msg.ToolResult
			texts := []string{}
			hasImage := false
			imageParts := []any{}
			for _, block := range tr.Content {
				switch block.Type {
				case "text":
					texts = append(texts, SanitizeSurrogates(block.Text))
				case "video":
					texts = append(texts, UnsupportedVideoPlaceholder)
				case "image":
					hasImage = true
					if supportsImages {
						imageParts = append(imageParts, mistralJSONObject(
							mistralJSONField{"type", "image_url"},
							mistralJSONField{"image_url", fmt.Sprintf("data:%s;base64,%s", block.MimeType, block.Data)},
						))
					}
				}
			}
			content := []any{mistralJSONObject(
				mistralJSONField{"type", "text"},
				mistralJSONField{"text", buildMistralToolResultText(strings.Join(texts, "\n"), hasImage, supportsImages, tr.IsError)},
			)}
			content = append(content, imageParts...)
			result = append(result, mistralJSONObject(
				mistralJSONField{"role", "tool"},
				mistralJSONField{"tool_call_id", tr.ToolCallID},
				mistralJSONField{"name", tr.ToolName},
				mistralJSONField{"content", content},
			))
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
