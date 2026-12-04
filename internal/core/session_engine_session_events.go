package core

import (
	"encoding/json"
	agent "github.com/csmoke66/beehive/internal/agent"
)

func AssistantMessageEventJSON(e agent.AssistantMessageEvent) map[string]any {
	v := map[string]any{"contentIndex": e.ContentIndex}
	switch e.Kind {
	case "textStart":
		v["type"] = "text_start"
	case "textDelta":
		v["type"] = "text_delta"
		v["delta"] = e.Delta
	case "textEnd":
		v["type"] = "text_end"
		v["content"] = e.Content
	case "thinkingStart":
		v["type"] = "thinking_start"
	case "thinkingDelta":
		v["type"] = "thinking_delta"
		v["delta"] = e.Delta
	case "thinkingEnd":
		v["type"] = "thinking_end"
		v["content"] = thinkingBlockText(e.Partial, e.ContentIndex)
	case "toolCallStart":
		v["type"] = "toolcall_start"
	case "toolCallDelta":
		v["type"] = "toolcall_delta"
		v["delta"] = e.Delta
	case "toolCallEnd":
		v["type"] = "toolcall_end"
		if e.ToolCall != nil {
			raw, _ := json.Marshal(e.ToolCall)
			var c map[string]any
			_ = json.Unmarshal(raw, &c)
			c["type"] = "toolCall"
			v["toolCall"] = c
		}
	default:
		return nil
	}
	return v
}
func thinkingBlockText(m *agent.AssistantMessage, index int) string {
	if m == nil || index < 0 || index >= len(m.Content) {
		return ""
	}
	c := m.Content[index]
	if c.Thinking != nil {
		return c.Thinking.Thinking
	}
	return ""
}
