package ai

import (
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"strings"
)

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
	CacheControlFormat                                                                          string
	OpenRouterRouting                                                                           *OpenRouterRouting
	VercelGatewayRouting                                                                        *VercelGatewayRouting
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
	}(), RequiresReasoningContentOnAssistantMessages: format == "deepseek", SupportsStrictMode: !isMoon && !isCFAIGateway, SupportsLongCacheRetention: !isCFWorkers && !isCFAIGateway, ThinkingFormat: format, CacheControlFormat: func() string {
		if provider == "openrouter" && strings.HasPrefix(modelID, "anthropic/") {
			return "anthropic"
		}
		return ""
	}()}
}

// GetOpenAICompat applies the model's explicit completions settings over detected defaults.
func GetOpenAICompat(model *Model) OpenAICompatSettings {
	detected := DetectOpenAICompat(model.Provider, model.BaseURL, model.ID)
	if model.Compat == nil {
		return detected
	}
	raw, _ := json.Marshal(model.Compat.Raw)
	var c types.OpenAiCompletionsCompat
	if json.Unmarshal(raw, &c) != nil {
		return detected
	}
	if c.SupportsStore != nil {
		detected.SupportsStore = *c.SupportsStore
	}
	if c.SupportsDeveloperRole != nil {
		detected.SupportsDeveloperRole = *c.SupportsDeveloperRole
	}
	if c.SupportsReasoningEffort != nil {
		detected.SupportsReasoningEffort = *c.SupportsReasoningEffort
	}
	if c.SupportsUsageInStreaming != nil {
		detected.SupportsUsageInStreaming = *c.SupportsUsageInStreaming
	}
	if c.MaxTokensField != nil {
		detected.MaxTokensField = string(*c.MaxTokensField)
	}
	if c.RequiresToolResultName != nil {
		detected.RequiresToolResultName = *c.RequiresToolResultName
	}
	if c.RequiresAssistantAfterToolResult != nil {
		detected.RequiresAssistantAfterToolResult = *c.RequiresAssistantAfterToolResult
	}
	if c.RequiresThinkingAsText != nil {
		detected.RequiresThinkingAsText = *c.RequiresThinkingAsText
	}
	if c.RequiresReasoningContentOnAssistantMessages != nil {
		detected.RequiresReasoningContentOnAssistantMessages = *c.RequiresReasoningContentOnAssistantMessages
	}
	if c.ThinkingFormat != nil {
		detected.ThinkingFormat = string(*c.ThinkingFormat)
	}
	if c.SupportsStrictMode != nil {
		detected.SupportsStrictMode = *c.SupportsStrictMode
	}
	if c.SendSessionAffinityHeaders != nil {
		detected.SendSessionAffinityHeaders = *c.SendSessionAffinityHeaders
	}
	if c.SupportsLongCacheRetention != nil {
		detected.SupportsLongCacheRetention = *c.SupportsLongCacheRetention
	}
	if c.ZaiToolStream != nil {
		detected.ZAIToolStream = *c.ZaiToolStream
	}
	detected.OpenRouterRouting = c.OpenRouterRouting
	detected.VercelGatewayRouting = c.VercelGatewayRouting
	if c.CacheControlFormat != nil {
		detected.CacheControlFormat = string(*c.CacheControlFormat)
	}
	return detected
}
func EncodeOpenAIReasoningDetails(details []any) string {
	b, _ := json.Marshal(map[string]any{"type": OpenAIReasoningDetailsSignatureType, "details": details})
	return string(b)
}
func DecodeOpenAIReasoningDetails(signature *string) []any {
	if signature == nil || !strings.HasPrefix(*signature, "{") {
		return nil
	}
	var v struct {
		Type    string `json:"type"`
		Details []any  `json:"details"`
	}
	if json.Unmarshal([]byte(*signature), &v) != nil || v.Type != OpenAIReasoningDetailsSignatureType || v.Details == nil {
		return nil
	}
	for _, d := range v.Details {
		if _, ok := d.(map[string]any); !ok {
			return nil
		}
	}
	return v.Details
}
