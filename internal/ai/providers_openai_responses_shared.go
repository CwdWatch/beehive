package ai

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type TextSignaturePhase string

const (
	TextSignatureCommentary  TextSignaturePhase = "commentary"
	TextSignatureFinalAnswer TextSignaturePhase = "final_answer"
)

type ParsedTextSignature struct {
	ID    string              `json:"id"`
	Phase *TextSignaturePhase `json:"phase,omitempty"`
}

func EncodeTextSignatureV1(id string, phase *TextSignaturePhase) string {
	m := map[string]any{"v": 1, "id": id}
	if phase != nil {
		m["phase"] = *phase
	}
	b, _ := json.Marshal(m)
	return string(b)
}
func ParseTextSignature(signature *string) *ParsedTextSignature {
	if signature == nil {
		return nil
	}
	s := *signature
	if strings.HasPrefix(s, "{") {
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil && m["v"] == float64(1) {
			if id, ok := m["id"].(string); ok {
				p := ParsedTextSignature{ID: id}
				if phase, ok := m["phase"].(string); ok && (phase == "commentary" || phase == "final_answer") {
					v := TextSignaturePhase(phase)
					p.Phase = &v
				}
				return &p
			}
		}
	}
	return &ParsedTextSignature{ID: s}
}
func SupportsMessageCacheBreakpoints(id string) bool {
	if !strings.HasPrefix(id, "gpt-") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(id, "gpt-"), "-")
	version := strings.Split(parts[0], ".")
	if len(version) > 2 {
		return false
	}
	parse := func(part string) (uint64, bool) {
		if part == "" || len(part) > 1 && part[0] == '0' {
			return 0, false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return 0, false
			}
		}
		v, err := strconv.ParseUint(part, 10, 32)
		return v, err == nil
	}
	major, ok := parse(version[0])
	if !ok {
		return false
	}
	minor := uint64(0)
	if len(version) == 2 {
		minor, ok = parse(version[1])
		if !ok {
			return false
		}
	}
	for _, p := range parts[1:] {
		if p == "" {
			return false
		}
		for _, r := range p {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
				return false
			}
		}
	}
	return major > 5 || major == 5 && minor >= 6
}

func buildForeignResponsesItemID(itemID string) string {
	id := "fc_" + ShortHash(itemID)
	if len(id) > 64 {
		return id[:64]
	}
	return id
}

func NormalizeResponsesIDPart(part string) string {
	var b strings.Builder
	for _, r := range part {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if len(s) > 64 {
		s = s[:64]
	}
	return strings.TrimRight(s, "_")
}

func ConvertResponsesMessages(input Context, includeSystemPrompt bool) []any {
	return ConvertResponsesMessagesForModel(Model{}, input, nil, includeSystemPrompt)
}

func openAIResponsesToolCallProviders() []string {
	return []string{"openai", "openai-codex", "opencode"}
}

// ConvertResponsesMessagesForModel reconstructs Responses API input items, including replayable
// reasoning, provider-specific function IDs, remote compaction, and multimodal tool outputs.
func ConvertResponsesMessagesForModel(model Model, input Context, allowedToolCallProviders []string, includeSystemPrompt bool) []any {
	out := make([]any, 0, len(input.Messages)+1)
	if includeSystemPrompt && input.SystemPrompt != nil {
		role := "system"
		if model.Reasoning || ((model.Provider == "openai" || model.Provider == "openai-codex") && SupportsMessageCacheBreakpoints(model.ID)) {
			role = "developer"
		}
		out = append(out, map[string]any{"role": role, "content": SanitizeSurrogates(*input.SystemPrompt)})
	}
	for i, msg := range input.Messages {
		if msg.Role == "user" && msg.User != nil {
			if replay := msg.User.RemoteCompactionFor(model.Provider, model.ID); replay != nil {
				var items []any
				if json.Unmarshal(replay.Remote.Payload, &items) == nil {
					out = append(out, items...)
				}
				if replay.ExtraText != nil {
					out = append(out, map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": SanitizeSurrogates(*replay.ExtraText)}}})
				}
				continue
			}
		}
		switch msg.Role {
		case "user":
			if msg.User == nil {
				continue
			}
			content := []any{}
			if msg.User.Content.Blocks == nil {
				content = append(content, map[string]any{"type": "input_text", "text": SanitizeSurrogates(msg.User.Content.Text)})
			} else {
				for _, b := range msg.User.Content.Blocks {
					if text, ok := b.TextValue(); ok {
						content = append(content, map[string]any{"type": "input_text", "text": SanitizeSurrogates(text)})
					} else if data, mime, ok := b.ImageValue(); ok {
						content = append(content, map[string]any{"type": "input_image", "detail": "auto", "image_url": fmt.Sprintf("data:%s;base64,%s", mime, data)})
					} else if b.Type == "video" {
						content = append(content, map[string]any{"type": "input_text", "text": UnsupportedVideoPlaceholder})
					} else if len(b.Raw) > 0 {
						content = append(content, map[string]any{"type": "input_text", "text": SanitizeSurrogates(opaqueUserContentText(b.Raw))})
					}
				}
			}
			if len(content) > 0 {
				out = append(out, map[string]any{"role": "user", "content": content})
			}
		case "assistant":
			if msg.Assistant == nil {
				continue
			}
			sameModel := msg.Assistant.Model == model.ID && msg.Assistant.Provider == model.Provider && msg.Assistant.Api == model.Api
			different := !sameModel && msg.Assistant.Provider == model.Provider && msg.Assistant.Api == model.Api
			items := make([]any, 0, len(msg.Assistant.Content))
			for _, b := range msg.Assistant.Content {
				if b.Thinking != nil && b.Thinking.ThinkingSignature != nil {
					var item map[string]any
					if json.Unmarshal([]byte(*b.Thinking.ThinkingSignature), &item) == nil {
						if model.Provider == "xai" {
							delete(item, "status")
						}
						items = append(items, item)
					}
				}
				if b.Text != nil {
					parsed := ParseTextSignature(b.Text.TextSignature)
					id := fmt.Sprintf("msg_%d", i)
					if parsed != nil && parsed.ID != "" {
						id = parsed.ID
						if len(id) > 64 {
							id = "msg_" + ShortHash(id)
						}
					}
					item := map[string]any{"type": "message", "role": "assistant", "id": id, "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": SanitizeSurrogates(b.Text.Text), "annotations": []any{}}}}
					if parsed != nil && parsed.Phase != nil {
						item["phase"] = string(*parsed.Phase)
					}
					items = append(items, item)
				}
				if b.ToolCall != nil {
					callID, itemID := b.ToolCall.ID, ""
					if containsString(allowedToolCallProviders, model.Provider) && strings.Contains(callID, "|") {
						parts := strings.SplitN(callID, "|", 2)
						callID, itemID = parts[0], parts[1]
						if !sameModel {
							callID = NormalizeResponsesIDPart(callID)
							if msg.Assistant.Provider != model.Provider || msg.Assistant.Api != model.Api {
								itemID = buildForeignResponsesItemID(itemID)
							} else {
								itemID = NormalizeResponsesIDPart(itemID)
								if !strings.HasPrefix(itemID, "fc_") {
									itemID = NormalizeResponsesIDPart("fc_" + itemID)
								}
							}
						}
					} else if !sameModel {
						callID = NormalizeResponsesIDPart(callID)
					}
					args, _ := json.Marshal(b.ToolCall.Arguments)
					item := map[string]any{"type": "function_call", "call_id": callID, "name": b.ToolCall.Name, "arguments": string(args)}
					if itemID != "" && !(different && strings.HasPrefix(itemID, "fc_")) {
						item["id"] = itemID
					}
					items = append(items, item)
				}
			}
			out = append(out, items...)
		case "toolResult":
			if msg.ToolResult == nil {
				continue
			}
			textParts := []string{}
			hasImage := false
			images := []any{}
			for _, p := range msg.ToolResult.Content {
				if p.Type == "text" {
					textParts = append(textParts, p.Text)
				} else if p.Type == "video" {
					textParts = append(textParts, UnsupportedVideoPlaceholder)
				} else if data, mime, ok := p.ImageValue(); ok {
					hasImage = true
					images = append(images, map[string]any{"type": "input_image", "detail": "auto", "image_url": fmt.Sprintf("data:%s;base64,%s", mime, data)})
				}
			}
			text := strings.Join(textParts, "\n")
			var output any
			if hasImage && SupportsImageInput(&model) {
				parts := []any{}
				if text != "" {
					parts = append(parts, map[string]any{"type": "input_text", "text": SanitizeSurrogates(text)})
				}
				parts = append(parts, images...)
				output = parts
			} else if text != "" {
				output = SanitizeSurrogates(text)
			} else if hasImage {
				output = "(see attached image)"
			} else {
				output = ""
			}
			callID := msg.ToolResult.ToolCallID
			if containsString(allowedToolCallProviders, model.Provider) && strings.Contains(callID, "|") {
				callID = strings.SplitN(callID, "|", 2)[0]
			}
			id := NormalizeResponsesIDPart(callID)
			out = append(out, map[string]any{"type": "function_call_output", "call_id": id, "output": output})
		}
	}
	return out
}
func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func ConvertResponsesTools(tools []Tool) []any { return ConvertResponsesToolsWithStrict(tools, nil) }

func ConvertResponsesToolsWithStrict(tools []Tool, strict *bool) []any {
	strictValue := false
	if strict != nil {
		strictValue = *strict
	}
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		var params any
		if json.Unmarshal(tool.Parameters, &params) != nil {
			params = map[string]any{}
		}
		out = append(out, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": params, "strict": strictValue})
	}
	return out
}

// AppendResponsesTailContext places optional developer guidance after the cached history.
func AppendResponsesTailContext(messages []any, context *string) []any {
	if context != nil {
		messages = append(messages, map[string]any{"role": "developer", "content": SanitizeSurrogates(*context)})
	}
	return messages
}
