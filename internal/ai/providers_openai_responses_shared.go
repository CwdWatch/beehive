package ai

import (
	"encoding/json"
	"fmt"
	"strings"

	shared "github.com/csmoke66/beehive/internal/types"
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
		out = append(out, map[string]any{"role": "system", "content": []any{map[string]any{"type": "input_text", "text": *input.SystemPrompt}}})
	}
	for _, message := range input.Messages {
		switch message.Role {
		case "user":
			if message.User != nil {
				text := shared.UserContentText(message.User.Content)
				out = append(out, map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}})
			}
		case "assistant":
			if message.Assistant == nil {
				continue
			}
			for _, block := range message.Assistant.Content {
				if block.Text != nil {
					out = append(out, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": block.Text.Text}}})
				}
				if block.ToolCall != nil {
					call := block.ToolCall
					args, _ := json.Marshal(call.Arguments)
					item := map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Name, "arguments": string(args)}
					out = append(out, item)
				}
			}
		case "toolResult":
			if message.ToolResult != nil {
				var text strings.Builder
				for _, part := range message.ToolResult.Content {
					if part.Type == "text" {
						text.WriteString(part.Text)
					}
				}
				out = append(out, map[string]any{"type": "function_call_output", "call_id": message.ToolResult.ToolCallID, "output": text.String()})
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
