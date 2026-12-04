package types

import (
	"encoding/json"
	"fmt"
)

func (b UserContentBlock) MarshalJSON() ([]byte, error) {
	if len(b.Raw) > 0 {
		return b.Raw, nil
	}
	m := map[string]any{"type": b.Type}
	if b.Type == "text" {
		m["text"] = b.Text
	}
	if b.Type == "image" || b.Type == "video" {
		m["data"] = b.Data
		m["mimeType"] = b.MimeType
	}
	return json.Marshal(m)
}
func (b *UserContentBlock) UnmarshalJSON(raw []byte) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(raw, &m); e != nil {
		return e
	}
	if m == nil {
		return fmt.Errorf("content block must be object")
	}
	_ = json.Unmarshal(m["type"], &b.Type)
	_ = json.Unmarshal(m["text"], &b.Text)
	_ = json.Unmarshal(m["data"], &b.Data)
	_ = json.Unmarshal(m["mimeType"], &b.MimeType)
	b.Raw = append(b.Raw[:0], raw...)
	return nil
}
func (b AssistantContentBlock) MarshalJSON() ([]byte, error) {
	if len(b.Raw) > 0 {
		return b.Raw, nil
	}
	var raw []byte
	var e error
	switch b.Type {
	case "text":
		if b.Text == nil {
			return nil, fmt.Errorf("text block missing content")
		}
		raw, e = json.Marshal(b.Text)
	case "thinking":
		if b.Thinking == nil {
			return nil, fmt.Errorf("thinking block missing content")
		}
		raw, e = json.Marshal(b.Thinking)
	case "toolCall":
		if b.ToolCall == nil {
			return nil, fmt.Errorf("toolCall block missing content")
		}
		raw, e = json.Marshal(b.ToolCall)
	default:
		return nil, fmt.Errorf("unknown assistant block type %q", b.Type)
	}
	if e != nil {
		return nil, e
	}
	var m map[string]json.RawMessage
	if e = json.Unmarshal(raw, &m); e != nil {
		return nil, e
	}
	m["type"], _ = json.Marshal(b.Type)
	return json.Marshal(m)
}
func (b *AssistantContentBlock) UnmarshalJSON(raw []byte) error {
	var m map[string]json.RawMessage
	if e := json.Unmarshal(raw, &m); e != nil {
		return e
	}
	if e := json.Unmarshal(m["type"], &b.Type); e != nil {
		return e
	}
	b.Raw = append(b.Raw[:0], raw...)
	switch b.Type {
	case "text":
		b.Text = new(TextContent)
		return json.Unmarshal(raw, b.Text)
	case "thinking":
		b.Thinking = new(ThinkingContent)
		return json.Unmarshal(raw, b.Thinking)
	case "toolCall":
		b.ToolCall = new(ToolCall)
		return json.Unmarshal(raw, b.ToolCall)
	default:
		return fmt.Errorf("unknown assistant block type %q", b.Type)
	}
}
func (c UserContent) MarshalJSON() ([]byte, error) {
	if c.Blocks == nil {
		return json.Marshal(c.Text)
	}
	return json.Marshal(c.Blocks)
}
func (c *UserContent) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, &c.Text)
	}
	return json.Unmarshal(raw, &c.Blocks)
}
func (m Message) MarshalJSON() ([]byte, error) {
	if len(m.Raw) > 0 {
		return m.Raw, nil
	}
	switch {
	case m.User != nil:
		return taggedRole("user", m.User)
	case m.Assistant != nil:
		return taggedRole("assistant", m.Assistant)
	case m.ToolResult != nil:
		return taggedRole("toolResult", m.ToolResult)
	default:
		return nil, fmt.Errorf("message has no variant")
	}
}
func (m *Message) UnmarshalJSON(raw []byte) error {
	var h struct {
		Role string `json:"role"`
	}
	if e := json.Unmarshal(raw, &h); e != nil {
		return e
	}
	m.Raw = append(m.Raw[:0], raw...)
	switch h.Role {
	case "user":
		m.User = new(UserMessage)
		return json.Unmarshal(raw, m.User)
	case "assistant":
		m.Assistant = new(AssistantMessage)
		return json.Unmarshal(raw, m.Assistant)
	case "toolResult":
		m.ToolResult = new(ToolResultMessage)
		return json.Unmarshal(raw, m.ToolResult)
	default:
		return fmt.Errorf("unknown message role %q", h.Role)
	}
}
func taggedRole(role string, v any) ([]byte, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	var m map[string]json.RawMessage
	if e = json.Unmarshal(b, &m); e != nil {
		return nil, e
	}
	m["role"], _ = json.Marshal(role)
	return json.Marshal(m)
}
