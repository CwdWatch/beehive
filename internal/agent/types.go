package agent

import (
	"context"
	"encoding/json"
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
type ImageContent struct {
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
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
type UsageCost struct {
	Input, Output float64
	CacheRead     float64 `json:"cacheRead"`
	CacheWrite    float64 `json:"cacheWrite"`
	Total         float64
}
type Usage struct {
	Input, Output uint64
	CacheRead     uint64    `json:"cacheRead"`
	CacheWrite    uint64    `json:"cacheWrite"`
	TotalTokens   uint64    `json:"totalTokens"`
	Cost          UsageCost `json:"cost"`
}

func ZeroUsage() Usage { return Usage{} }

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
type AssistantMessage struct {
	Content       []AssistantContent           `json:"content"`
	API           string                       `json:"api"`
	Provider      string                       `json:"provider"`
	Model         string                       `json:"model"`
	ResponseModel *string                      `json:"responseModel,omitempty"`
	ResponseID    *string                      `json:"responseId,omitempty"`
	Diagnostics   []AssistantMessageDiagnostic `json:"diagnostics,omitempty"`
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
	return AgentMessage{Role: "user", Content: json.RawMessage(strQuote(content)), Timestamp: time.Now().UnixMilli(), User: &UserMessage{Content: content, Timestamp: time.Now().UnixMilli()}}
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
