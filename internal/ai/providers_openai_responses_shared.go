package ai

import (
	"encoding/json"
	"fmt"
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
	version := strings.TrimPrefix(id, "gpt-")
	parts := strings.Split(version, "-")
	v := parts[0]
	major, minor := 0, 0
	pair := strings.SplitN(v, ".", 2)
	if _, err := fmt.Sscan(pair[0], &major); err != nil {
		return false
	}
	if len(pair) == 2 {
		if _, err := fmt.Sscan(pair[1], &minor); err != nil {
			return false
		}
	}
	if major < 5 || major == 5 && minor < 6 {
		return false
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
	return true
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
	out := make([]any, 0, len(input.Messages)+1)
	if includeSystemPrompt && input.SystemPrompt != nil && *input.SystemPrompt != "" {
		out = append(out, map[string]any{"role": "system", "content": *input.SystemPrompt})
	}
	for i, message := range input.Messages {
		switch message.Role {
		case "user":
			if message.User == nil {
				continue
			}
			content := []any{}
			if message.User.Content.Text != "" {
				content = append(content, map[string]any{"type": "input_text", "text": message.User.Content.Text})
			} else {
				for _, b := range message.User.Content.Blocks {
					switch b.Type {
					case "text":
						content = append(content, map[string]any{"type": "input_text", "text": b.Text})
					case "image":
						content = append(content, map[string]any{"type": "input_image", "detail": "auto", "image_url": fmt.Sprintf("data:%s;base64,%s", b.MimeType, b.Data)})
					case "video":
						content = append(content, map[string]any{"type": "input_text", "text": UnsupportedVideoPlaceholder})
					default:
						if len(b.Raw) > 0 {
							content = append(content, map[string]any{"type": "input_text", "text": string(b.Raw)})
						}
					}
				}
			}
			if len(content) > 0 {
				out = append(out, map[string]any{"role": "user", "content": content})
			}
		case "assistant":
			if message.Assistant == nil {
				continue
			}
			for _, b := range message.Assistant.Content {
				if b.Text != nil {
					id := fmt.Sprintf("msg_%d", i)
					phase := (*TextSignaturePhase)(nil)
					if parsed := ParseTextSignature(b.Text.TextSignature); parsed != nil {
						if parsed.ID != "" {
							id = parsed.ID
						}
						phase = parsed.Phase
					}
					item := map[string]any{"type": "message", "role": "assistant", "id": id, "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": b.Text.Text, "annotations": []any{}}}}
					if phase != nil {
						item["phase"] = string(*phase)
					}
					out = append(out, item)
				}
				if b.ToolCall != nil {
					args, _ := json.Marshal(b.ToolCall.Arguments)
					call, itemID := b.ToolCall.ID, ""
					if strings.Contains(call, "|") {
						parts := strings.SplitN(call, "|", 2)
						call, itemID = parts[0], parts[1]
					}
					item := map[string]any{"type": "function_call", "call_id": call, "name": b.ToolCall.Name, "arguments": string(args)}
					if itemID != "" {
						item["id"] = itemID
					}
					out = append(out, item)
				}
			}
		case "toolResult":
			if message.ToolResult != nil {
				var text strings.Builder
				for _, p := range message.ToolResult.Content {
					if p.Type == "text" {
						text.WriteString(p.Text)
					}
				}
				id := strings.SplitN(message.ToolResult.ToolCallID, "|", 2)[0]
				out = append(out, map[string]any{"type": "function_call_output", "call_id": id, "output": text.String()})
			}
		}
	}
	return out
}
func ConvertResponsesTools(tools []Tool) []any {
	out := make([]any, 0, len(tools))
	for _, tool := range tools {
		var params any
		if json.Unmarshal(tool.Parameters, &params) != nil {
			params = map[string]any{}
		}
		out = append(out, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description, "parameters": params})
	}
	return out
}
