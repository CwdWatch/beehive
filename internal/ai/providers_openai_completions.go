package ai

import "strings"

const APIOpenAICompletions = "openai-completions"
const OpenAIReasoningDetailsSignatureType = "openai-completions.reasoning_details.v1"

var OpenAIReasoningFields = []string{"reasoning_content", "reasoning", "reasoning_text"}

type OpenAICompatSettings struct {
	SupportsStore, SupportsDeveloperRole, SupportsReasoningEffort, SupportsUsageInStreaming     bool
	MaxTokensField                                                                              string
	RequiresToolResultName, RequiresAssistantAfterToolResult, RequiresThinkingAsText            bool
	RequiresReasoningContentOnAssistantMessages, SupportsStrictMode, SupportsLongCacheRetention bool
	SendSessionAffinityHeaders, ZAIToolStream                                                   bool
	ThinkingFormat                                                                              string
}

func DetectOpenAICompat(provider, baseURL, modelID string) OpenAICompatSettings {
	isZai := provider == "zai" || strings.Contains(baseURL, "api.z.ai")
	isMoon := provider == "moonshotai" || provider == "moonshotai-cn" || strings.Contains(baseURL, "api.moonshot.")
	isCFWorkers := provider == "cloudflare-workers-ai" || strings.Contains(baseURL, "api.cloudflare.com")
	isCFAIGateway := provider == "cloudflare-ai-gateway" || strings.Contains(baseURL, "gateway.ai.cloudflare.com")
	nonstandard := provider == "cerebras" || strings.Contains(baseURL, "cerebras.ai") || provider == "xai" || strings.Contains(baseURL, "api.x.ai") || strings.Contains(baseURL, "chutes.ai") || strings.Contains(baseURL, "deepseek.com") || isZai || isMoon || provider == "opencode" || strings.Contains(baseURL, "opencode.ai") || isCFWorkers || isCFAIGateway
	format := "openai"
	switch {
	case provider == "deepseek" || strings.Contains(baseURL, "deepseek.com"):
		format = "deepseek"
	case isZai:
		format = "zai"
	case provider == "openrouter" || strings.Contains(baseURL, "openrouter.ai"):
		format = "openrouter"
	}
	return OpenAICompatSettings{SupportsStore: !nonstandard, SupportsDeveloperRole: !nonstandard, SupportsReasoningEffort: provider != "xai" && !strings.Contains(baseURL, "api.x.ai") && !isZai && !isMoon && !isCFAIGateway, SupportsUsageInStreaming: true, MaxTokensField: func() string {
		if strings.Contains(baseURL, "chutes.ai") || isMoon || isCFAIGateway {
			return "max_tokens"
		}
		return "max_completion_tokens"
	}(), RequiresReasoningContentOnAssistantMessages: format == "deepseek", SupportsStrictMode: !isMoon && !isCFAIGateway, SupportsLongCacheRetention: !isCFWorkers && !isCFAIGateway, ThinkingFormat: format}
}
