package core

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/csmoke66/beehive/internal/types"
)

type MermaidRenderingMode string

const (
	MermaidRenderingModeOff       MermaidRenderingMode = "off"
	MermaidRenderingModeFinal     MermaidRenderingMode = "final"
	MermaidRenderingModeStreaming MermaidRenderingMode = "streaming"
)

type ThinkingLevelSetting string

const (
	ThinkingLevelOff     ThinkingLevelSetting = "off"
	ThinkingLevelMinimal ThinkingLevelSetting = "minimal"
	ThinkingLevelLow     ThinkingLevelSetting = "low"
	ThinkingLevelMedium  ThinkingLevelSetting = "medium"
	ThinkingLevelHigh    ThinkingLevelSetting = "high"
	ThinkingLevelXhigh   ThinkingLevelSetting = "xhigh"
	ThinkingLevelMax     ThinkingLevelSetting = "max"
)

type QueueModeSetting string

const (
	QueueModeAll        QueueModeSetting = "all"
	QueueModeOneAtATime QueueModeSetting = "one-at-a-time"
)

type TransportSetting string

const (
	TransportAuto            TransportSetting = "auto"
	TransportSSE             TransportSetting = "sse"
	TransportWebSocket       TransportSetting = "web-socket"
	TransportWebSocketCached TransportSetting = "websocket-cached"
)

const (
	DefaultPythonCellTimeoutMS          uint64 = 60_000
	DefaultAgentInboxReminderIntervalMS uint64 = 600_000
)

type AutonomousLimitSetting struct {
	Number    *float64
	Unlimited *string
}

func (limit *AutonomousLimitSetting) UnmarshalJSON(data []byte) error {
	value := bytes.TrimSpace(data)
	if len(value) == 0 {
		return fmt.Errorf("autonomous limit must be a number or string")
	}
	switch value[0] {
	case '"':
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return err
		}
		limit.Number, limit.Unlimited = nil, &text
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var number float64
		if err := json.Unmarshal(value, &number); err != nil {
			return err
		}
		limit.Number, limit.Unlimited = &number, nil
	default:
		return fmt.Errorf("autonomous limit must be a number or string")
	}
	return nil
}

func (limit AutonomousLimitSetting) MarshalJSON() ([]byte, error) {
	if limit.Number != nil && limit.Unlimited == nil {
		return json.Marshal(*limit.Number)
	}
	if limit.Unlimited != nil && limit.Number == nil {
		return json.Marshal(*limit.Unlimited)
	}
	return nil, fmt.Errorf("autonomous limit must contain exactly one value")
}

type CompactionSettings struct {
	ReserveTokens    *uint64 `json:"reserveTokens,omitempty"`
	KeepRecentTokens *uint64 `json:"keepRecentTokens,omitempty"`
	Remote           *bool   `json:"remote,omitempty"`
	AgentCallable    *bool   `json:"agentCallable,omitempty"`
}
type BranchSummarySettings struct {
	ReserveTokens *uint64 `json:"reserveTokens,omitempty"`
	SkipPrompt    *bool   `json:"skipPrompt,omitempty"`
}
type AutoRefineSettings struct {
	Enabled      *bool   `json:"enabled,omitempty"`
	TurnInterval *uint64 `json:"turnInterval,omitempty"`
	Compact      *bool   `json:"compact,omitempty"`
	CooldownMs   *uint64 `json:"cooldownMs,omitempty"`
}
type ProviderWaitSettings struct {
	Enabled         *bool   `json:"enabled,omitempty"`
	BaseDelayMs     *uint64 `json:"baseDelayMs,omitempty"`
	MaxDelayMs      *uint64 `json:"maxDelayMs,omitempty"`
	MaxAttempts     *uint64 `json:"maxAttempts,omitempty"`
	MaxWaitMs       *uint64 `json:"maxWaitMs,omitempty"`
	PauseUntilReset *bool   `json:"pauseUntilReset,omitempty"`
	MaxPauseMs      *uint64 `json:"maxPauseMs,omitempty"`
	MaxParks        *uint64 `json:"maxParks,omitempty"`
}
type ProviderRetrySettings struct {
	TimeoutMs       *uint64               `json:"timeoutMs,omitempty"`
	MaxRetryDelayMs *uint64               `json:"maxRetryDelayMs,omitempty"`
	WaitForUsage    *ProviderWaitSettings `json:"waitForUsage,omitempty"`
}
type RetryFailoverSettings struct {
	Enabled     *bool   `json:"enabled,omitempty"`
	MaxRetries  *uint64 `json:"maxRetries,omitempty"`
	BaseDelayMs *uint64 `json:"baseDelayMs,omitempty"`
	MaxDelayMs  *uint64 `json:"maxDelayMs,omitempty"`
}
type RetrySettings struct {
	Enabled     *bool                  `json:"enabled,omitempty"`
	MaxRetries  *uint64                `json:"maxRetries,omitempty"`
	BaseDelayMs *uint64                `json:"baseDelayMs,omitempty"`
	Failover    *RetryFailoverSettings `json:"failover,omitempty"`
	Provider    *ProviderRetrySettings `json:"provider,omitempty"`
}
type TerminalSettings struct {
	ShowImages           *bool `json:"showImages,omitempty"`
	ClearOnShrink        *bool `json:"clearOnShrink,omitempty"`
	ShowTerminalProgress *bool `json:"showTerminalProgress,omitempty"`
	FullscreenMouse      *bool `json:"fullscreenMouse,omitempty"`
}
type ImageSettings struct {
	AutoResize  *bool `json:"autoResize,omitempty"`
	BlockImages *bool `json:"blockImages,omitempty"`
}
type ThinkingBudgetsSettings struct {
	Minimal *uint64 `json:"minimal,omitempty"`
	Low     *uint64 `json:"low,omitempty"`
	Medium  *uint64 `json:"medium,omitempty"`
	High    *uint64 `json:"high,omitempty"`
}
type AutonomousSettings struct {
	MaxContinuations *AutonomousLimitSetting `json:"maxContinuations,omitempty"`
	MaxTurns         *AutonomousLimitSetting `json:"maxTurns,omitempty"`
	MaxTokens        *AutonomousLimitSetting `json:"maxTokens,omitempty"`
	TimeoutMs        *AutonomousLimitSetting `json:"timeoutMs,omitempty"`
}
type MarkdownSettings struct {
	CodeBlockIndent *string               `json:"codeBlockIndent,omitempty"`
	Mermaid         *MermaidRenderingMode `json:"mermaid,omitempty"`
}
type BundledSkillsSettings struct {
	Websearch *bool `json:"websearch,omitempty"`
}
type WebSearchProvider string

const (
	WebSearchProviderSerper   WebSearchProvider = "serper"
	WebSearchProviderEco      WebSearchProvider = "eco"
	WebSearchProviderChatGPT  WebSearchProvider = "chatgpt"
	WebSearchProviderClaude   WebSearchProvider = "claude"
	WebSearchProviderDeepSeek WebSearchProvider = "deepseek"
)

func (p WebSearchProvider) APIKeyEnv() *string {
	var s string
	switch p {
	case WebSearchProviderSerper:
		s = "SERPER_API_KEY"
	case WebSearchProviderEco:
		s = "YOU_API_KEY"
	case WebSearchProviderDeepSeek:
		s = "DEEPSEEK_API_KEY"
	default:
		return nil
	}
	return &s
}

type WarningSettings struct {
	AnthropicExtraUsage *bool `json:"anthropicExtraUsage,omitempty"`
}
type FactorySettings struct {
	Enabled *bool `json:"enabled,omitempty"`
}
type WebServerSettings struct {
	Enabled *bool   `json:"enabled,omitempty"`
	Port    *uint16 `json:"port,omitempty"`
}
type AgentInboxSettings struct {
	Enabled            *bool   `json:"enabled,omitempty"`
	ReminderIntervalMs *uint64 `json:"reminderIntervalMs,omitempty"`
}
type TelemetrySettings struct {
	Enabled     *bool `json:"enabled,omitempty"`
	LocalMirror *bool `json:"localMirror,omitempty"`
}

func unmarshalSettingEnum(data []byte, values ...string) (string, error) {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return "", err
	}
	for _, allowed := range values {
		if value == allowed {
			return value, nil
		}
	}
	return "", fmt.Errorf("invalid settings enum value %q", value)
}

func marshalSettingEnum(value string, values ...string) ([]byte, error) {
	for _, allowed := range values {
		if value == allowed {
			return json.Marshal(value)
		}
	}
	return nil, fmt.Errorf("invalid settings enum value %q", value)
}

func (mode *MermaidRenderingMode) UnmarshalJSON(data []byte) error {
	value, err := unmarshalSettingEnum(data, string(MermaidRenderingModeOff), string(MermaidRenderingModeFinal), string(MermaidRenderingModeStreaming))
	if err == nil {
		*mode = MermaidRenderingMode(value)
	}
	return err
}

func (mode MermaidRenderingMode) MarshalJSON() ([]byte, error) {
	return marshalSettingEnum(string(mode), string(MermaidRenderingModeOff), string(MermaidRenderingModeFinal), string(MermaidRenderingModeStreaming))
}

func (level *ThinkingLevelSetting) UnmarshalJSON(data []byte) error {
	value, err := unmarshalSettingEnum(data, string(ThinkingLevelOff), string(ThinkingLevelMinimal), string(ThinkingLevelLow), string(ThinkingLevelMedium), string(ThinkingLevelHigh), string(ThinkingLevelXhigh), string(ThinkingLevelMax))
	if err == nil {
		*level = ThinkingLevelSetting(value)
	}
	return err
}

func (level ThinkingLevelSetting) MarshalJSON() ([]byte, error) {
	return marshalSettingEnum(string(level), string(ThinkingLevelOff), string(ThinkingLevelMinimal), string(ThinkingLevelLow), string(ThinkingLevelMedium), string(ThinkingLevelHigh), string(ThinkingLevelXhigh), string(ThinkingLevelMax))
}

func ThinkingLevelSettingFromModelLevel(level types.ModelThinkingLevel) ThinkingLevelSetting {
	switch level {
	case types.ThinkingLevelOff:
		return ThinkingLevelOff
	case types.ThinkingLevelMinimal:
		return ThinkingLevelMinimal
	case types.ThinkingLevelLow:
		return ThinkingLevelLow
	case types.ThinkingLevelMedium:
		return ThinkingLevelMedium
	case types.ThinkingLevelHigh:
		return ThinkingLevelHigh
	case types.ThinkingLevelXhigh:
		return ThinkingLevelXhigh
	case types.ThinkingLevelMax:
		return ThinkingLevelMax
	default:
		return ""
	}
}

func (level ThinkingLevelSetting) ModelLevel() types.ModelThinkingLevel {
	switch level {
	case ThinkingLevelOff:
		return types.ThinkingLevelOff
	case ThinkingLevelMinimal:
		return types.ThinkingLevelMinimal
	case ThinkingLevelLow:
		return types.ThinkingLevelLow
	case ThinkingLevelMedium:
		return types.ThinkingLevelMedium
	case ThinkingLevelHigh:
		return types.ThinkingLevelHigh
	case ThinkingLevelXhigh:
		return types.ThinkingLevelXhigh
	case ThinkingLevelMax:
		return types.ThinkingLevelMax
	default:
		return ""
	}
}

func (mode *QueueModeSetting) UnmarshalJSON(data []byte) error {
	value, err := unmarshalSettingEnum(data, string(QueueModeAll), string(QueueModeOneAtATime), "oneAtATime")
	if err == nil {
		if value == "oneAtATime" {
			value = string(QueueModeOneAtATime)
		}
		*mode = QueueModeSetting(value)
	}
	return err
}

func (mode QueueModeSetting) MarshalJSON() ([]byte, error) {
	return marshalSettingEnum(string(mode), string(QueueModeAll), string(QueueModeOneAtATime))
}

func (transport *TransportSetting) UnmarshalJSON(data []byte) error {
	value, err := unmarshalSettingEnum(data, string(TransportAuto), string(TransportSSE), string(TransportWebSocket), string(TransportWebSocketCached))
	if err == nil {
		*transport = TransportSetting(value)
	}
	return err
}

func (transport TransportSetting) MarshalJSON() ([]byte, error) {
	return marshalSettingEnum(string(transport), string(TransportAuto), string(TransportSSE), string(TransportWebSocket), string(TransportWebSocketCached))
}

func (provider *WebSearchProvider) UnmarshalJSON(data []byte) error {
	value, err := unmarshalSettingEnum(data, string(WebSearchProviderSerper), string(WebSearchProviderEco), string(WebSearchProviderChatGPT), string(WebSearchProviderClaude), string(WebSearchProviderDeepSeek))
	if err == nil {
		*provider = WebSearchProvider(value)
	}
	return err
}

func (provider WebSearchProvider) MarshalJSON() ([]byte, error) {
	return marshalSettingEnum(string(provider), string(WebSearchProviderSerper), string(WebSearchProviderEco), string(WebSearchProviderChatGPT), string(WebSearchProviderClaude), string(WebSearchProviderDeepSeek))
}

func (provider WebSearchProvider) ID() string {
	switch provider {
	case WebSearchProviderSerper:
		return SERPER_CREDENTIAL_ID
	case WebSearchProviderEco:
		return ECO_CREDENTIAL_ID
	case WebSearchProviderChatGPT:
		return "chatgpt"
	case WebSearchProviderClaude:
		return "claude"
	case WebSearchProviderDeepSeek:
		return "deepseek"
	default:
		return ""
	}
}
