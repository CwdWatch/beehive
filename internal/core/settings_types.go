package core

import "encoding/json"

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

func (q *QueueModeSetting) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	if s == "oneAtATime" {
		s = "one-at-a-time"
	}
	*q = QueueModeSetting(s)
	return nil
}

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

type AutonomousLimitSetting json.RawMessage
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
