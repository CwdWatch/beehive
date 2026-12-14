package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

type ThinkingLevel string

const (
	ThinkingOff     ThinkingLevel = "off"
	ThinkingMinimal ThinkingLevel = "minimal"
	ThinkingLow     ThinkingLevel = "low"
	ThinkingMedium  ThinkingLevel = "medium"
	ThinkingHigh    ThinkingLevel = "high"
	ThinkingXhigh   ThinkingLevel = "xhigh"
	ThinkingMax     ThinkingLevel = "max"
)

type ServiceTier string

const (
	ServiceTierAuto     ServiceTier = "auto"
	ServiceTierDefault  ServiceTier = "default"
	ServiceTierFlex     ServiceTier = "flex"
	ServiceTierScale    ServiceTier = "scale"
	ServiceTierPriority ServiceTier = "priority"
)

type Transport string

const (
	TransportSSE             Transport = "sse"
	TransportWebsocket       Transport = "websocket"
	TransportWebsocketCached Transport = "websocket-cached"
	TransportAuto            Transport = "auto"
)

type ToolExecutionMode string

const (
	ToolExecutionSequential ToolExecutionMode = "sequential"
	ToolExecutionParallel   ToolExecutionMode = "parallel"
)

type StopReason string

const (
	StopReasonStop    StopReason = "stop"
	StopReasonLength  StopReason = "length"
	StopReasonToolUse StopReason = "toolUse"
	StopReasonError   StopReason = "error"
	StopReasonAborted StopReason = "aborted"
)

type TextContent struct {
	Text          string  `json:"text"`
	TextSignature *string `json:"textSignature,omitempty"`
}
type ThinkingContent struct {
	Thinking          string  `json:"thinking"`
	ThinkingSignature *string `json:"thinkingSignature,omitempty"`
	Redacted          *bool   `json:"redacted,omitempty"`
}

// ImageContent is a prompt attachment. Type is "image" (or empty), "audio" or "file".
type ImageContent struct {
	Type     string `json:"type,omitempty"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
	Name     string `json:"name,omitempty"`
}

// IsImage reports whether the attachment is an image (the default kind).
func (c ImageContent) IsImage() bool { return c.Type == "" || c.Type == "image" }

// Block returns the user-message content part for the attachment.
func (c ImageContent) Block() map[string]any {
	kind := c.Type
	if kind == "" {
		kind = "image"
	}
	part := map[string]any{"type": kind, "data": c.Data, "mimeType": c.MimeType}
	if kind == "file" && c.Name != "" {
		part["name"] = c.Name
	}
	return part
}

type VideoContent struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}
type ToolCall struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Arguments        json.RawMessage `json:"arguments"`
	ThoughtSignature *string         `json:"thoughtSignature,omitempty"`
}
type AssistantContent struct {
	Type     string           `json:"type"`
	Text     *TextContent     `json:"text,omitempty"`
	Thinking *ThinkingContent `json:"thinking,omitempty"`
	ToolCall *ToolCall        `json:"toolCall,omitempty"`
}

func (c AssistantContent) MarshalJSON() ([]byte, error) {
	typeName := c.Type
	if typeName == "" {
		switch {
		case c.Text != nil:
			typeName = "text"
		case c.Thinking != nil:
			typeName = "thinking"
		case c.ToolCall != nil:
			typeName = "toolCall"
		}
	}
	switch typeName {
	case "text":
		return json.Marshal(struct {
			Type string `json:"type"`
			*TextContent
		}{typeName, c.Text})
	case "thinking":
		return json.Marshal(struct {
			Type string `json:"type"`
			*ThinkingContent
		}{typeName, c.Thinking})
	case "toolCall":
		call := c.ToolCall
		if call != nil && len(call.Arguments) == 0 {
			copy := *call
			copy.Arguments = json.RawMessage("{}")
			call = &copy
		}
		return json.Marshal(struct {
			Type string `json:"type"`
			*ToolCall
		}{typeName, call})
	default:
		return json.Marshal(struct {
			Type string `json:"type"`
		}{Type: typeName})
	}
}

func (c *AssistantContent) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var typeName string
	if err := json.Unmarshal(fields["type"], &typeName); err != nil {
		return err
	}
	*c = AssistantContent{Type: typeName}
	switch typeName {
	case "text":
		raw := fields["text"]
		if len(raw) == 0 {
			return nil
		}
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			var signature *string
			if sig := fields["textSignature"]; len(sig) > 0 {
				if err := json.Unmarshal(sig, &signature); err != nil {
					return err
				}
			}
			c.Text = &TextContent{Text: text, TextSignature: signature}
			return nil
		}
		var nested TextContent
		if err := json.Unmarshal(raw, &nested); err != nil {
			return err
		}
		c.Text = &nested
	case "thinking":
		raw := fields["thinking"]
		if len(raw) == 0 {
			return nil
		}
		var thinking string
		if err := json.Unmarshal(raw, &thinking); err == nil {
			var signature *string
			if sig := fields["thinkingSignature"]; len(sig) > 0 {
				if err := json.Unmarshal(sig, &signature); err != nil {
					return err
				}
			}
			var redacted *bool
			if value := fields["redacted"]; len(value) > 0 {
				if err := json.Unmarshal(value, &redacted); err != nil {
					return err
				}
			}
			c.Thinking = &ThinkingContent{Thinking: thinking, ThinkingSignature: signature, Redacted: redacted}
			return nil
		}
		var nested ThinkingContent
		if err := json.Unmarshal(raw, &nested); err != nil {
			return err
		}
		c.Thinking = &nested
	case "toolCall":
		var call ToolCall
		if raw := fields["toolCall"]; len(raw) > 0 {
			if err := json.Unmarshal(raw, &call); err != nil {
				return err
			}
		} else if err := json.Unmarshal(data, &call); err != nil {
			return err
		}
		c.ToolCall = &call
	}
	return nil
}

type UsageCost struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Total      float64 `json:"total"`
}

type costFloat float64

func (f costFloat) MarshalJSON() ([]byte, error) {
	encoded, err := json.Marshal(float64(f))
	if err != nil {
		return nil, err
	}
	value := float64(f)
	abs := math.Abs(value)
	if math.Trunc(value) == value && abs < 9_007_199_254_740_992 {
		return strconv.AppendInt(nil, int64(value), 10), nil
	}
	if abs != 0 && (abs < 1e-5 || abs >= 1e16) {
		formatted := strconv.FormatFloat(value, 'e', -1, 64)
		formatted = strings.Replace(formatted, "e-0", "e-", 1)
		formatted = strings.Replace(formatted, "e+0", "e+", 1)
		return []byte(formatted), nil
	}
	if !strings.ContainsAny(string(encoded), ".eE") {
		encoded = append(encoded, '.', '0')
	}
	return encoded, nil
}

// MarshalJSON preserves cost values in Rust JsNumber wire shape.
func (c UsageCost) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Input      costFloat `json:"input"`
		Output     costFloat `json:"output"`
		CacheRead  costFloat `json:"cacheRead"`
		CacheWrite costFloat `json:"cacheWrite"`
		Total      costFloat `json:"total"`
	}{costFloat(c.Input), costFloat(c.Output), costFloat(c.CacheRead), costFloat(c.CacheWrite), costFloat(c.Total)})
}

type Usage struct {
	Input       uint64    `json:"input"`
	Output      uint64    `json:"output"`
	CacheRead   uint64    `json:"cacheRead"`
	CacheWrite  uint64    `json:"cacheWrite"`
	TotalTokens uint64    `json:"totalTokens"`
	Cost        UsageCost `json:"cost"`
}

type AssistantMessageDiagnostic struct {
	Kind      string `json:"type"`
	Timestamp int64  `json:"timestamp"`
	Error     any    `json:"error,omitempty"`
	Details   any    `json:"details,omitempty"`
}
type UserMessage struct {
	Content   any   `json:"content"`
	Timestamp int64 `json:"timestamp"`
}
type UserPart struct {
	Type  string        `json:"type"`
	Text  *TextContent  `json:"text,omitempty"`
	Image *ImageContent `json:"image,omitempty"`
}
type AssistantMessage struct {
	Content       []AssistantContent           `json:"content"`
	API           string                       `json:"api"`
	Provider      string                       `json:"provider"`
	Model         string                       `json:"model"`
	ResponseModel *string                      `json:"responseModel,omitempty"`
	ResponseID    *string                      `json:"responseId,omitempty"`
	Diagnostics   []AssistantMessageDiagnostic `json:"diagnostics,omitzero"`
	Usage         Usage                        `json:"usage"`
	StopReason    StopReason                   `json:"stopReason"`
	StopReasonRaw *string                      `json:"stopReasonRaw,omitempty"`
	ErrorMessage  *string                      `json:"errorMessage,omitempty"`
	Timestamp     int64                        `json:"timestamp"`
}

func (m AssistantMessage) ToolCalls() []ToolCall {
	out := []ToolCall{}
	for _, c := range m.Content {
		if c.ToolCall != nil {
			out = append(out, *c.ToolCall)
		}
	}
	return out
}

type ToolResultMessage struct {
	ToolCallID string              `json:"toolCallId"`
	ToolName   string              `json:"toolName"`
	Content    []ToolResultContent `json:"content"`
	Details    any                 `json:"details,omitempty"`
	IsError    bool                `json:"isError"`
	Timestamp  int64               `json:"timestamp"`
}
type ToolResultContent struct {
	Type  string        `json:"type"`
	Text  *TextContent  `json:"text,omitempty"`
	Image *ImageContent `json:"image,omitempty"`
	Video *VideoContent `json:"video,omitempty"`
}

// MarshalJSON writes the internally tagged wire shape: {"type":"text","text":...},
// {"type":"image","data":...,"mimeType":...}, {"type":"video",...}.
func (c ToolResultContent) MarshalJSON() ([]byte, error) {
	switch {
	case c.Text != nil:
		return json.Marshal(struct {
			Type string `json:"type"`
			TextContent
		}{"text", *c.Text})
	case c.Image != nil:
		return json.Marshal(struct {
			Type string `json:"type"`
			ImageContent
		}{"image", *c.Image})
	case c.Video != nil:
		return json.Marshal(struct {
			Type string `json:"type"`
			VideoContent
		}{"video", *c.Video})
	default:
		return nil, fmt.Errorf("tool result content %q has no payload", c.Type)
	}
}

// UnmarshalJSON reads the internally tagged wire shape written by MarshalJSON.
func (c *ToolResultContent) UnmarshalJSON(data []byte) error {
	var tag struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return err
	}
	*c = ToolResultContent{Type: tag.Type}
	switch tag.Type {
	case "text":
		c.Text = &TextContent{}
		return json.Unmarshal(data, c.Text)
	case "image":
		c.Image = &ImageContent{}
		return json.Unmarshal(data, c.Image)
	case "video":
		c.Video = &VideoContent{}
		return json.Unmarshal(data, c.Video)
	default:
		return fmt.Errorf("unknown tool result content type %q", tag.Type)
	}
}

func ToolResultText(s string) ToolResultContent {
	return ToolResultContent{Type: "text", Text: &TextContent{Text: s}}
}

type AgentMessage struct {
	Role       string             `json:"role"`
	Content    json.RawMessage    `json:"content,omitempty"`
	Timestamp  int64              `json:"timestamp,omitempty"`
	Assistant  *AssistantMessage  `json:"-"`
	User       *UserMessage       `json:"-"`
	ToolResult *ToolResultMessage `json:"-"`
	Payload    map[string]any     `json:"-"`
}

type agentAssistantWire struct {
	Role string `json:"role"`
	AssistantMessage
}
type agentUserWire struct {
	Role string `json:"role"`
	UserMessage
}
type agentToolResultWire struct {
	Role string `json:"role"`
	ToolResultMessage
}

func (m AgentMessage) MarshalJSON() ([]byte, error) {
	switch {
	case m.Assistant != nil:
		return json.Marshal(agentAssistantWire{Role: "assistant", AssistantMessage: *m.Assistant})
	case m.User != nil:
		return json.Marshal(agentUserWire{Role: "user", UserMessage: *m.User})
	case m.ToolResult != nil:
		return json.Marshal(agentToolResultWire{Role: "toolResult", ToolResultMessage: *m.ToolResult})
	}
	fields := make(map[string]json.RawMessage, len(m.Payload)+3)
	// A custom row keeps its whole persisted message in Content; the wire shape is flat.
	if m.Role == "custom" && len(m.Content) > 0 && m.Content[0] == '{' {
		var body map[string]json.RawMessage
		if err := json.Unmarshal(m.Content, &body); err != nil {
			return nil, err
		}
		body["role"] = json.RawMessage(`"custom"`)
		return json.Marshal(body)
	}
	for key, value := range m.Payload {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		fields[key] = raw
	}
	role, err := json.Marshal(m.Role)
	if err != nil {
		return nil, err
	}
	fields["role"] = role
	if len(m.Content) > 0 {
		fields["content"] = m.Content
	}
	if m.Timestamp != 0 {
		timestamp, err := json.Marshal(m.Timestamp)
		if err != nil {
			return nil, err
		}
		fields["timestamp"] = timestamp
	}
	return json.Marshal(fields)
}

func (m *AgentMessage) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var role string
	if err := json.Unmarshal(fields["role"], &role); err != nil {
		return err
	}
	m.Role, m.Assistant, m.User, m.ToolResult, m.Payload = role, nil, nil, nil, nil
	m.Content = append(m.Content[:0], fields["content"]...)
	switch role {
	case "assistant":
		if raw, ok := fields["content"]; !ok || string(raw) == "null" {
			return fmt.Errorf("assistant message requires content")
		}
		// encoding/json matches struct fields case-insensitively; serde does not.
		for key := range fields {
			if key != "content" && strings.EqualFold(key, "content") || key != "timestamp" && strings.EqualFold(key, "timestamp") {
				delete(fields, key)
			}
		}
		filtered, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		var wire agentAssistantWire
		if err := json.Unmarshal(filtered, &wire); err != nil {
			return err
		}
		m.Assistant = &wire.AssistantMessage
		m.Timestamp = wire.Timestamp
	case "user":
		user := UserMessage{Content: ""}
		if raw, ok := fields["content"]; ok {
			if err := json.Unmarshal(raw, &user.Content); err != nil {
				return err
			}
		}
		if raw, ok := fields["timestamp"]; ok {
			if err := json.Unmarshal(raw, &user.Timestamp); err != nil {
				return err
			}
		}
		m.User = &user
		m.Timestamp = user.Timestamp
	case "toolResult":
		var wire agentToolResultWire
		if err := json.Unmarshal(data, &wire); err != nil {
			return err
		}
		m.ToolResult = &wire.ToolResultMessage
		m.Timestamp = wire.Timestamp
	default:
		if role == "custom" {
			body := make(map[string]json.RawMessage, len(fields)-1)
			for key, raw := range fields {
				if key != "role" {
					body[key] = raw
				}
			}
			content, err := json.Marshal(body)
			if err != nil {
				return err
			}
			m.Content = content
		}
		m.Payload = make(map[string]any, len(fields)-1)
		for key, raw := range fields {
			if key == "role" {
				continue
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			m.Payload[key] = value
		}
		if raw := fields["timestamp"]; len(raw) != 0 {
			_ = json.Unmarshal(raw, &m.Timestamp)
		}
	}
	return nil
}

func (m AgentMessage) RoleName() string {
	if m.Role != "" {
		return m.Role
	}
	if m.Assistant != nil {
		return "assistant"
	}
	if m.User != nil {
		return "user"
	}
	if m.ToolResult != nil {
		return "toolResult"
	}
	return ""
}
func User(content string) AgentMessage {
	timestamp := time.Now().UnixMilli()
	return AgentMessage{Role: "user", Content: json.RawMessage(strQuote(content)), Timestamp: timestamp, User: &UserMessage{Content: content, Timestamp: timestamp}}
}
func strQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

type Model struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	API               string    `json:"api"`
	Provider          string    `json:"provider"`
	BaseURL           string    `json:"baseUrl"`
	Reasoning         bool      `json:"reasoning"`
	Cost              UsageCost `json:"cost"`
	ContextWindow     uint64    `json:"contextWindow"`
	MaxTokens         uint64    `json:"maxTokens"`
	MaxTokensExplicit bool      `json:"maxTokensExplicit,omitempty"`
}

func UnknownModel() Model {
	return Model{ID: "unknown", Name: "unknown", API: "unknown", Provider: "unknown"}
}

type AgentToolResult struct {
	Content   []ToolResultContent `json:"content"`
	Details   any                 `json:"details"`
	Terminate *bool               `json:"terminate,omitempty"`
}

func ToolResult(s string) AgentToolResult {
	return AgentToolResult{Content: []ToolResultContent{ToolResultText(s)}}
}

type ToolProgressCadence struct{ AfterMS, EveryMS uint64 }

func DefaultToolProgressCadence() ToolProgressCadence { return ToolProgressCadence{60000, 60000} }

type AgentContext struct {
	SystemPrompt string
	Messages     []AgentMessage
	Tools        []AgentTool
}
type AgentToolUpdateCallback func(AgentToolResult)
type AgentTool interface {
	Name() string
	Description() string
	Parameters() any
	PrepareArguments(any) (any, bool)
	AcceptsAlias(string) bool
	ExecutionMode() (ToolExecutionMode, bool)
	Execute(context.Context, string, any, AbortSignal, AgentToolUpdateCallback) (AgentToolResult, error)
}
