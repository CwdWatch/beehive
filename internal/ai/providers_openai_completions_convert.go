package ai

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

type CompletionsStopReason string

const (
	CompletionsStop    CompletionsStopReason = "stop"
	CompletionsLength  CompletionsStopReason = "length"
	CompletionsToolUse CompletionsStopReason = "toolUse"
	CompletionsError   CompletionsStopReason = "error"
)

func NormalizeToolCallID(id, provider string) string {
	if strings.Contains(id, "|") {
		part := strings.SplitN(id, "|", 2)[0]
		var b strings.Builder
		for _, r := range part {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
			if b.Len() >= 40 {
				break
			}
		}
		return b.String()
	}
	if provider == "openai" && len([]rune(id)) > 40 {
		return string([]rune(id)[:40])
	}
	return id
}
func MapCompletionsStopReason(reason string) (CompletionsStopReason, string) {
	switch reason {
	case "stop", "end":
		return CompletionsStop, ""
	case "length":
		return CompletionsLength, ""
	case "function_call", "tool_calls":
		return CompletionsToolUse, ""
	default:
		return CompletionsError, "Provider finish_reason: " + reason
	}
}
func ConvertOpenAICompletionTools(tools []Tool, compat OpenAICompatSettings) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		fn := map[string]any{"name": t.Name, "description": t.Description, "parameters": json.RawMessage(t.Parameters)}
		if compat.SupportsStrictMode {
			fn["strict"] = false
		}
		out = append(out, map[string]any{"type": "function", "function": fn})
	}
	return out
}

// ConvertOpenAICompletionMessages maps stored conversation messages to Chat Completions payloads.
func ConvertOpenAICompletionMessages(model *Model, context *Context, compat OpenAICompatSettings) []map[string]any {
	if model == nil || context == nil {
		return nil
	}
	msgs := transformMessagesWithNormalizer(context.Messages, model, func(id string, m *types.Model, _ *types.AssistantMessage) *string {
		v := NormalizeToolCallID(id, m.Provider)
		return &v
	})
	out := []map[string]any{}
	if context.SystemPrompt != nil {
		role := "system"
		if model.Reasoning && compat.SupportsDeveloperRole {
			role = "developer"
		}
		out = append(out, map[string]any{"role": role, "content": SanitizeSurrogates(*context.SystemPrompt)})
	}
	lastRole := ""
	for i := 0; i < len(msgs); {
		m := msgs[i]
		if compat.RequiresAssistantAfterToolResult && lastRole == "toolResult" && m.User != nil {
			out = append(out, map[string]any{"role": "assistant", "content": "I have processed the tool results."})
		}
		if u := m.User; u != nil {
			if u.Content.Blocks == nil {
				out = append(out, map[string]any{"role": "user", "content": SanitizeSurrogates(u.Content.Text)})
			} else {
				blocks := []map[string]any{}
				for _, b := range u.Content.Blocks {
					if text, ok := b.TextValue(); ok {
						blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(text)})
						continue
					}
					if d, mime, ok := b.ImageValue(); ok {
						blocks = append(blocks, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + mime + ";base64," + d}})
						continue
					}
					if b.Type == "video" {
						blocks = append(blocks, map[string]any{"type": "video_url", "video_url": map[string]any{"url": "data:" + b.MimeType + ";base64," + b.Data}})
						continue
					}
					if b.Type == "file" || b.Type == "audio" {
						blocks = append(blocks, completionsAttachmentPart(UserBlockPayloadFor(b)))
						continue
					}
					if len(b.Raw) > 0 {
						blocks = append(blocks, map[string]any{"type": "text", "text": SanitizeSurrogates(opaqueUserContentText(b.Raw))})
					}
				}
				if len(blocks) > 0 {
					out = append(out, map[string]any{"role": "user", "content": blocks})
				}
			}
			lastRole = "user"
			i++
			continue
		}
		if a := m.Assistant; a != nil {
			am := map[string]any{"role": "assistant", "content": any(nil)}
			if compat.RequiresAssistantAfterToolResult {
				am["content"] = ""
			}
			texts := []string{}
			thinking := []*types.ThinkingContent{}
			calls := []map[string]any{}
			replayDetails := []any{}
			for _, b := range a.Content {
				switch b.Type {
				case "text":
					if b.Text != nil && strings.TrimSpace(b.Text.Text) != "" {
						texts = append(texts, SanitizeSurrogates(b.Text.Text))
					}
				case "thinking":
					if b.Thinking != nil {
						if details := DecodeOpenAIReasoningDetails(b.Thinking.ThinkingSignature); details != nil {
							replayDetails = append(replayDetails, details...)
						} else if strings.TrimSpace(b.Thinking.Thinking) != "" {
							thinking = append(thinking, b.Thinking)
						}
					}
				case "toolCall":
					if b.ToolCall != nil {
						args, _ := b.ToolCall.Arguments.MarshalJSON()
						calls = append(calls, map[string]any{"id": b.ToolCall.ID, "type": "function", "function": map[string]any{"name": b.ToolCall.Name, "arguments": string(args)}})
						if d := DecodeOpenAIReasoningDetails(b.ToolCall.ThoughtSignature); d != nil {
							replayDetails = append(replayDetails, d...)
						}
					}
				}
			}
			text := strings.Join(texts, "")
			if len(replayDetails) > 0 {
				am["reasoning_details"] = replayDetails
			}
			if len(thinking) > 0 {
				th := []string{}
				for _, b := range thinking {
					th = append(th, SanitizeSurrogates(b.Thinking))
				}
				rt := strings.Join(th, "\n")
				if compat.RequiresReasoningContentOnAssistantMessages {
					am["reasoning_content"] = rt
				} else if compat.RequiresThinkingAsText {
					parts := []map[string]any{{"type": "text", "text": rt}}
					for _, t := range texts {
						parts = append(parts, map[string]any{"type": "text", "text": t})
					}
					am["content"] = parts
				} else if thinking[0].ThinkingSignature != nil {
					am[*thinking[0].ThinkingSignature] = rt
					if text != "" {
						am["content"] = text
					}
				} else if text != "" {
					am["content"] = rt + "\n\n" + text
				} else {
					am["content"] = rt
				}
			} else if text != "" {
				am["content"] = text
			}
			if len(calls) > 0 {
				am["tool_calls"] = calls
			}
			if compat.RequiresReasoningContentOnAssistantMessages && model.Reasoning {
				if _, ok := am["reasoning_content"]; !ok {
					am["reasoning_content"] = ""
				}
			}
			if replayDetails != nil && am["content"] == nil && len(calls) == 0 {
				am["content"] = ""
			}
			if am["content"] != nil || len(calls) > 0 || len(thinking) > 0 || len(replayDetails) > 0 {
				out = append(out, am)
			}
			lastRole = "assistant"
			i++
			continue
		}
		if m.ToolResult != nil {
			j := i
			images := []map[string]any{}
			videos := []map[string]any{}
			for j < len(msgs) && msgs[j].ToolResult != nil {
				tr := msgs[j].ToolResult
				texts := []string{}
				resultImages := []map[string]any{}
				resultVideos := []map[string]any{}
				hasImages, hasVideos := false, false
				for _, b := range tr.Content {
					switch b.Type {
					case "text":
						texts = append(texts, b.Text)
					case "image":
						hasImages = true
						if SupportsImageInput(model) {
							resultImages = append(resultImages, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + b.MimeType + ";base64," + b.Data}})
						}
					case "video":
						hasVideos = true
						if SupportsVideoInput(model) {
							resultVideos = append(resultVideos, map[string]any{"type": "video_url", "video_url": map[string]any{"url": "data:" + b.MimeType + ";base64," + b.Data}})
						}
					}
				}
				content := strings.Join(texts, "\n")
				if content == "" {
					if hasImages {
						content = "(see attached image)"
					} else if hasVideos {
						content = "(see attached video)"
					}
				}
				tm := map[string]any{"role": "tool", "content": SanitizeSurrogates(content), "tool_call_id": tr.ToolCallID}
				if compat.RequiresToolResultName && tr.ToolName != "" {
					tm["name"] = tr.ToolName
				}
				out = append(out, tm)
				images = append(images, resultImages...)
				videos = append(videos, resultVideos...)
				j++
			}
			i = j
			if len(images) > 0 || len(videos) > 0 {
				if compat.RequiresAssistantAfterToolResult {
					out = append(out, map[string]any{"role": "assistant", "content": "I have processed the tool results."})
				}
				caption := "Attached image(s) from tool result:"
				if len(videos) > 0 {
					caption = "Attached media from tool result:"
				}
				parts := []map[string]any{{"type": "text", "text": caption}}
				parts = append(parts, images...)
				parts = append(parts, videos...)
				out = append(out, map[string]any{"role": "user", "content": parts})
				lastRole = "user"
			} else {
				lastRole = "toolResult"
			}
			continue
		}
		i++
	}
	return out
}

// ParseOpenAICompletionUsage normalizes provider token counts and reported billing.
func ParseOpenAICompletionUsage(raw map[string]any, model *Model, cacheWriteCost *float64) Usage {
	number := func(v any) uint64 {
		switch n := v.(type) {
		case float64:
			if n > 0 && n < math.Exp2(64) && math.Trunc(n) == n {
				return uint64(n)
			}
		case json.Number:
			x, _ := n.Int64()
			if x > 0 {
				return uint64(x)
			}
		case uint64:
			return n
		case int:
			if n > 0 {
				return uint64(n)
			}
		}
		return 0
	}
	nested, _ := raw["prompt_tokens_details"].(map[string]any)
	prompt := number(raw["prompt_tokens"])
	cached, ok := nested["cached_tokens"]
	if !ok {
		cached = raw["prompt_cache_hit_tokens"]
	}
	cacheRead := number(cached)
	writes := number(nested["cache_write_tokens"])
	if writes > 0 {
		if cacheRead > writes {
			cacheRead -= writes
		} else {
			cacheRead = 0
		}
	}
	input := prompt
	if input > cacheRead {
		input -= cacheRead
	} else {
		input = 0
	}
	if input > writes {
		input -= writes
	} else {
		input = 0
	}
	output := number(raw["completion_tokens"])
	usage := Usage{Input: input, Output: output, CacheRead: cacheRead, CacheWrite: writes, TotalTokens: input + output + cacheRead + writes}
	var override *CostOverrides
	if cacheWriteCost != nil {
		override = &CostOverrides{CacheWrite: cacheWriteCost}
	}
	CalculateCost(model, &usage, override)
	credits, _ := raw["cost"].(float64)
	byok, _ := raw["is_byok"].(bool)
	reported := 0.0
	if byok {
		details, _ := raw["cost_details"].(map[string]any)
		upstream, _ := details["upstream_inference_cost"].(float64)
		if upstream > 0 {
			reported = upstream
			if credits > 0 {
				reported += credits
			}
		}
	} else if credits > 0 {
		reported = credits
	}
	if reported > 0 {
		total := float64(usage.Cost.Total)
		if total > 0 {
			scale := reported / total
			usage.Cost.Input = types.JsNumber(float64(usage.Cost.Input) * scale)
			usage.Cost.Output = types.JsNumber(float64(usage.Cost.Output) * scale)
			usage.Cost.CacheRead = types.JsNumber(float64(usage.Cost.CacheRead) * scale)
			usage.Cost.CacheWrite = types.JsNumber(float64(usage.Cost.CacheWrite) * scale)
		} else if usage.TotalTokens > 0 {
			den := float64(usage.TotalTokens)
			usage.Cost.Input = types.JsNumber(reported * float64(input) / den)
			usage.Cost.Output = types.JsNumber(reported * float64(output) / den)
			usage.Cost.CacheRead = types.JsNumber(reported * float64(cacheRead) / den)
			usage.Cost.CacheWrite = types.JsNumber(reported * float64(writes) / den)
		}
		usage.Cost.Total = types.JsNumber(reported)
	}
	return usage
}
