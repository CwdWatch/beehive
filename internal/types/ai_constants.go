package types

const (
	KnownApiOpenaiCompletions    KnownApi = "openai-completions"
	KnownApiOpenaiResponses      KnownApi = "openai-responses"
	KnownApiOpenaiCodexResponses KnownApi = "openai-codex-responses"
	KnownApiAnthropicMessages    KnownApi = "anthropic-messages"

	KnownProviderAnthropic   KnownProvider = "anthropic"
	KnownProviderOpenai      KnownProvider = "openai"
	KnownProviderOpenaiCodex KnownProvider = "openai-codex"
	KnownProviderDeepseek    KnownProvider = "deepseek"
	KnownProviderOpenrouter  KnownProvider = "openrouter"
	KnownProviderOrcarouter  KnownProvider = "orcarouter"

	ThinkingMinimal ThinkingLevel = "minimal"
	ThinkingLow     ThinkingLevel = "low"
	ThinkingMedium  ThinkingLevel = "medium"
	ThinkingHigh    ThinkingLevel = "high"
	ThinkingXhigh   ThinkingLevel = "xhigh"
	ThinkingMax     ThinkingLevel = "max"

	CacheRetentionNone            CacheRetention     = "none"
	CacheRetentionShort           CacheRetention     = "short"
	CacheRetentionLong            CacheRetention     = "long"
	TransportSse                  Transport          = "sse"
	TransportWebsocket            Transport          = "websocket"
	TransportWebsocketCached      Transport          = "websocket-cached"
	TransportAuto                 Transport          = "auto"
	TextSignaturePhaseCommentary  TextSignaturePhase = "commentary"
	TextSignaturePhaseFinalAnswer TextSignaturePhase = "final_answer"
	DoneStopReasonStop            DoneStopReason     = "stop"
	DoneStopReasonLength          DoneStopReason     = "length"
	DoneStopReasonToolUse         DoneStopReason     = "toolUse"
	ErrorStopReasonAborted        ErrorStopReason    = "aborted"
	ErrorStopReasonError          ErrorStopReason    = "error"
)
