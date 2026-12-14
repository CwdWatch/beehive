package types

import (
	"encoding/json"
	"fmt"
	"strings"
)

type Api = string
type Provider = string
type KnownApi string
type KnownProvider string
type ThinkingLevel string
type ModelThinkingLevel string

const (
	ThinkingLevelOff     ModelThinkingLevel = "off"
	ThinkingLevelMinimal ModelThinkingLevel = "minimal"
	ThinkingLevelLow     ModelThinkingLevel = "low"
	ThinkingLevelMedium  ModelThinkingLevel = "medium"
	ThinkingLevelHigh    ModelThinkingLevel = "high"
	ThinkingLevelXhigh   ModelThinkingLevel = "xhigh"
	ThinkingLevelMax     ModelThinkingLevel = "max"
)

func (l ModelThinkingLevel) WireName() string { return string(l) }

type ThinkingLevelMap map[ModelThinkingLevel]*string
type ThinkingBudgets struct {
	Minimal *uint64 `json:"minimal,omitempty"`
	Low     *uint64 `json:"low,omitempty"`
	Medium  *uint64 `json:"medium,omitempty"`
	High    *uint64 `json:"high,omitempty"`
}
type CacheRetention string
type Transport string
type ServiceTier string

const (
	ServiceTierAuto     ServiceTier = "auto"
	ServiceTierDefault  ServiceTier = "default"
	ServiceTierFlex     ServiceTier = "flex"
	ServiceTierScale    ServiceTier = "scale"
	ServiceTierPriority ServiceTier = "priority"
)

type ProviderResponse struct {
	Status  uint16            `json:"status"`
	Headers map[string]string `json:"headers"`
}
type TextContent struct {
	Text          string        `json:"text"`
	TextSignature *string       `json:"textSignature,omitempty"`
	Rest          OrderedObject `json:"-"`
}
type TextSignatureV1 struct {
	V     uint32              `json:"v"`
	ID    string              `json:"id"`
	Phase *TextSignaturePhase `json:"phase,omitempty"`
}
type TextSignaturePhase string
type ThinkingContent struct {
	Thinking          string        `json:"thinking"`
	ThinkingSignature *string       `json:"thinkingSignature,omitempty"`
	Redacted          *bool         `json:"redacted,omitempty"`
	Rest              OrderedObject `json:"-"`
}
type ImageContent struct {
	Data     string        `json:"data"`
	MimeType string        `json:"mimeType"`
	Rest     OrderedObject `json:"-"`
}
type VideoContent = ImageContent

const VideoEstimatedTokens uint64 = 32768

// DocumentEstimatedTokens is the flat token estimate for one audio or file attachment.
const DocumentEstimatedTokens uint64 = 4096
const PythonToolName = "python_repl"

func IsPythonToolName(n string) bool { return n == "python_repl" || n == "python" || n == "ipython" }

type ToolCall struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Arguments        OrderedObject `json:"arguments"`
	ThoughtSignature *string       `json:"thoughtSignature,omitempty"`
	Rest             OrderedObject `json:"-"`
}
type UserContentBlock struct {
	Type     string          `json:"type,omitempty"`
	Text     string          `json:"text,omitempty"`
	Data     string          `json:"data,omitempty"`
	MimeType string          `json:"mimeType,omitempty"`
	Name     string          `json:"name,omitempty"`
	Raw      json.RawMessage `json:"-"`
}
type AssistantContentBlock struct {
	Type     string           `json:"type"`
	Text     *TextContent     `json:"-"`
	Thinking *ThinkingContent `json:"-"`
	ToolCall *ToolCall        `json:"-"`
	Raw      json.RawMessage  `json:"-"`
}
type UserContent struct {
	Text   string
	Blocks []UserContentBlock
}

func UserContentText(c UserContent) string {
	if c.Text != "" {
		return c.Text
	}
	parts := make([]string, 0, len(c.Blocks))
	for _, block := range c.Blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, " ")
}

// TextValue returns provider-conversion text from modeled blocks or raw blocks carrying text.
func (b UserContentBlock) TextValue() (string, bool) {
	switch b.Type {
	case "text":
		return b.Text, true
	case "image", "video", "audio", "file":
		return "", false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b.Raw, &raw) != nil {
		return "", false
	}
	var text string
	if json.Unmarshal(raw["text"], &text) != nil {
		return "", false
	}
	return text, true
}

// ImageValue returns image bytes and MIME type from modeled or raw image-shaped blocks.
func (b UserContentBlock) ImageValue() (string, string, bool) {
	switch b.Type {
	case "image":
		return b.Data, b.MimeType, true
	case "text", "video", "audio", "file":
		return "", "", false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(b.Raw, &raw) != nil {
		return "", "", false
	}
	var data, mime string
	if !jsonStringValue(raw["data"], &data) || !jsonStringValue(raw["mimeType"], &mime) {
		return "", "", false
	}
	return data, mime, true
}

type UsageCost struct {
	Input      JsNumber `json:"input"`
	Output     JsNumber `json:"output"`
	CacheRead  JsNumber `json:"cacheRead"`
	CacheWrite JsNumber `json:"cacheWrite"`
	Total      JsNumber `json:"total"`
}
type Usage struct {
	Input       uint64    `json:"input"`
	Output      uint64    `json:"output"`
	CacheRead   uint64    `json:"cacheRead"`
	CacheWrite  uint64    `json:"cacheWrite"`
	TotalTokens uint64    `json:"totalTokens"`
	Cost        UsageCost `json:"cost"`
}
type StopReason string
type DoneStopReason string
type ErrorStopReason string

const (
	StopReasonStop    StopReason = "stop"
	StopReasonLength  StopReason = "length"
	StopReasonToolUse StopReason = "toolUse"
	StopReasonError   StopReason = "error"
	StopReasonAborted StopReason = "aborted"
)

type Message struct {
	Role       string             `json:"role"`
	User       *UserMessage       `json:"-"`
	Assistant  *AssistantMessage  `json:"-"`
	ToolResult *ToolResultMessage `json:"-"`
	Raw        json.RawMessage    `json:"-"`
}
type UserMessage struct {
	Content   UserContent   `json:"content"`
	Timestamp uint64        `json:"timestamp"`
	Rest      OrderedObject `json:"-"`
}
type RemoteCompactionReplay struct {
	Remote    RemoteCompaction `json:"remote"`
	ExtraText *string          `json:"extraText,omitempty"`
}

const RemoteCompactionKey = "remoteCompaction"

// RemoteCompactionFor returns the replay payload only when the message was
// produced by the same provider and model.
func (m UserMessage) RemoteCompactionFor(provider, model string) *RemoteCompactionReplay {
	raw, ok := m.Rest.Values[RemoteCompactionKey]
	if !ok {
		return nil
	}
	var replay RemoteCompactionReplay
	if json.Unmarshal(raw, &replay) != nil || len(replay.Remote.Payload) == 0 || replay.Remote.Provider != provider || replay.Remote.Model != model {
		return nil
	}
	return &replay
}

type AssistantMessageDiagnostic struct {
	Type           string               `json:"type"`
	Timestamp      uint64               `json:"timestamp"`
	Error          *DiagnosticErrorInfo `json:"error,omitempty"`
	Details        OrderedObject        `json:"-"`
	DetailsPresent bool                 `json:"-"`
}
type DiagnosticErrorInfo struct {
	Name    *string         `json:"name,omitempty"`
	Message string          `json:"message"`
	Stack   *string         `json:"stack,omitempty"`
	Code    *DiagnosticCode `json:"code,omitempty"`
	Rest    OrderedObject   `json:"-"`
}
type DiagnosticCode struct {
	String *string
	Number *JsNumber
}

func (v DiagnosticCode) MarshalJSON() ([]byte, error) {
	if v.String != nil && v.Number == nil {
		return json.Marshal(*v.String)
	}
	if v.Number != nil && v.String == nil {
		return json.Marshal(*v.Number)
	}
	return nil, fmt.Errorf("diagnostic code must contain exactly one value")
}
func (v *DiagnosticCode) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		v.String = &text
		v.Number = nil
		return nil
	}
	var number JsNumber
	if err := json.Unmarshal(raw, &number); err != nil {
		return fmt.Errorf("diagnostic code must be a string or number: %w", err)
	}
	v.Number = &number
	v.String = nil
	return nil
}

type AssistantMessage struct {
	Content       []AssistantContentBlock      `json:"content"`
	Api           string                       `json:"api"`
	Provider      string                       `json:"provider"`
	Model         string                       `json:"model"`
	ResponseModel *string                      `json:"responseModel,omitempty"`
	ResponseID    *string                      `json:"responseId,omitempty"`
	Diagnostics   []AssistantMessageDiagnostic `json:"diagnostics,omitzero"`
	Usage         Usage                        `json:"usage"`
	StopReason    StopReason                   `json:"stopReason"`
	StopReasonRaw *string                      `json:"stopReasonRaw,omitempty"`
	ErrorMessage  *string                      `json:"errorMessage,omitempty"`
	Timestamp     uint64                       `json:"timestamp"`
	Rest          OrderedObject                `json:"-"`
}
type ToolResultMessage struct {
	ToolCallID string             `json:"toolCallId"`
	ToolName   string             `json:"toolName,omitempty"`
	Content    []UserContentBlock `json:"content"`
	Details    json.RawMessage    `json:"details,omitempty"`
	IsError    bool               `json:"isError"`
	Timestamp  uint64             `json:"timestamp"`
	Rest       OrderedObject      `json:"-"`
}
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}
type Context struct {
	SystemPrompt *string   `json:"systemPrompt,omitempty"`
	Messages     []Message `json:"messages"`
	Tools        []Tool    `json:"tools,omitempty"`
}
type AssistantMessageEvent struct {
	Type string          `json:"type"`
	Raw  json.RawMessage `json:"-"`
}
type ModelCost struct {
	Input      JsNumber `json:"input"`
	Output     JsNumber `json:"output"`
	CacheRead  JsNumber `json:"cacheRead"`
	CacheWrite JsNumber `json:"cacheWrite"`
}
type ModelInput string

const (
	ModelInputText  ModelInput = "text"
	ModelInputImage ModelInput = "image"
	ModelInputVideo ModelInput = "video"
	ModelInputAudio ModelInput = "audio"
	ModelInputFile  ModelInput = "file"
)

type Model struct {
	ID                string                         `json:"id"`
	Name              string                         `json:"name"`
	Api               string                         `json:"api"`
	Provider          string                         `json:"provider"`
	BaseURL           string                         `json:"baseUrl"`
	Reasoning         bool                           `json:"reasoning"`
	ThinkingLevelMap  map[ModelThinkingLevel]*string `json:"thinkingLevelMap,omitempty"`
	Input             []ModelInput                   `json:"input"`
	Cost              ModelCost                      `json:"cost"`
	ContextWindow     uint64                         `json:"contextWindow"`
	MaxTokens         uint64                         `json:"maxTokens"`
	MaxTokensExplicit bool                           `json:"maxTokensExplicit,omitempty"`
	Featured          *bool                          `json:"featured,omitempty"`
	Headers           map[string]string              `json:"headers,omitempty"`
	Compat            *ModelCompat                   `json:"compat,omitempty"`
}

func SupportsServiceTierFields(provider, api, model string, t ServiceTier) bool {
	if t == ServiceTierDefault {
		return true
	}
	if provider == "openrouter" && api == "openai-completions" {
		return t == ServiceTierFlex || t == ServiceTierPriority
	}
	eligible := model == "gpt-5.4" || model == "gpt-5.5" || model == "gpt-5.6" || model == "gpt-6-astra" || strings.HasPrefix(model, "gpt-5.6-")
	if provider == "openai" && api == "openai-responses" || provider == "openai-codex" && api == "openai-codex-responses" {
		if t == ServiceTierAuto || t == ServiceTierScale {
			return true
		}
		if t == ServiceTierPriority {
			return eligible
		}
		return t == ServiceTierFlex && eligible && provider == "openai"
	}
	return false
}
func SupportsServiceTier(m *Model, t ServiceTier) bool {
	return SupportsServiceTierFields(m.Provider, m.Api, m.ID, t)
}
func SupportsFastMode(m *Model) bool { return SupportsServiceTier(m, ServiceTierPriority) }
