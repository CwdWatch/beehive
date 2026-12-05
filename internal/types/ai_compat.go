package types

import (
	"encoding/json"
	"fmt"
)

type OpenAiCompletionsCompat struct {
	SupportsStore                               *bool                 `json:"supportsStore,omitempty"`
	SupportsDeveloperRole                       *bool                 `json:"supportsDeveloperRole,omitempty"`
	SupportsReasoningEffort                     *bool                 `json:"supportsReasoningEffort,omitempty"`
	SupportsUsageInStreaming                    *bool                 `json:"supportsUsageInStreaming,omitempty"`
	MaxTokensField                              *MaxTokensField       `json:"maxTokensField,omitempty"`
	RequiresToolResultName                      *bool                 `json:"requiresToolResultName,omitempty"`
	RequiresAssistantAfterToolResult            *bool                 `json:"requiresAssistantAfterToolResult,omitempty"`
	RequiresThinkingAsText                      *bool                 `json:"requiresThinkingAsText,omitempty"`
	RequiresReasoningContentOnAssistantMessages *bool                 `json:"requiresReasoningContentOnAssistantMessages,omitempty"`
	ThinkingFormat                              *ThinkingFormat       `json:"thinkingFormat,omitempty"`
	OpenRouterRouting                           *OpenRouterRouting    `json:"openRouterRouting,omitempty"`
	VercelGatewayRouting                        *VercelGatewayRouting `json:"vercelGatewayRouting,omitempty"`
	ZaiToolStream                               *bool                 `json:"zaiToolStream,omitempty"`
	SupportsStrictMode                          *bool                 `json:"supportsStrictMode,omitempty"`
	CacheControlFormat                          *CacheControlFormat   `json:"cacheControlFormat,omitempty"`
	SendSessionAffinityHeaders                  *bool                 `json:"sendSessionAffinityHeaders,omitempty"`
	SupportsLongCacheRetention                  *bool                 `json:"supportsLongCacheRetention,omitempty"`
}
type MaxTokensField string

const (
	MaxTokensFieldMaxCompletionTokens MaxTokensField = "max_completion_tokens"
	MaxTokensFieldMaxTokens           MaxTokensField = "max_tokens"
)

type ThinkingFormat string

const (
	ThinkingFormatOpenai           ThinkingFormat = "openai"
	ThinkingFormatOpenrouter       ThinkingFormat = "openrouter"
	ThinkingFormatDeepseek         ThinkingFormat = "deepseek"
	ThinkingFormatZai              ThinkingFormat = "zai"
	ThinkingFormatQwen             ThinkingFormat = "qwen"
	ThinkingFormatQwenChatTemplate ThinkingFormat = "qwen-chat-template"
)

type CacheControlFormat string

const CacheControlFormatAnthropic CacheControlFormat = "anthropic"

type OpenAiResponsesCompat struct {
	SendSessionIDHeader        *bool `json:"sendSessionIdHeader,omitempty"`
	SupportsLongCacheRetention *bool `json:"supportsLongCacheRetention,omitempty"`
}
type AnthropicMessagesCompat struct {
	SupportsEagerToolInputStreaming *bool `json:"supportsEagerToolInputStreaming,omitempty"`
	SupportsLongCacheRetention      *bool `json:"supportsLongCacheRetention,omitempty"`
	RequiresThinkingSignature       *bool `json:"requiresThinkingSignature,omitempty"`
}
type ModelCompat struct{ Raw OrderedObject }
type CompatKind struct {
	AnthropicMessages *AnthropicMessagesCompat
	OpenAiResponses   *OpenAiResponsesCompat
	OpenAiCompletions *OpenAiCompletionsCompat
}

func (c ModelCompat) Kind() (CompatKind, error) {
	raw := marshalRawObject(c.Raw)
	for _, k := range []string{"supportsEagerToolInputStreaming", "requiresThinkingSignature"} {
		if _, ok := c.Raw.Values[k]; ok {
			var v AnthropicMessagesCompat
			e := json.Unmarshal(raw, &v)
			return CompatKind{AnthropicMessages: &v}, e
		}
	}
	if _, ok := c.Raw.Values["sendSessionIdHeader"]; ok {
		var v OpenAiResponsesCompat
		e := json.Unmarshal(raw, &v)
		return CompatKind{OpenAiResponses: &v}, e
	}
	var v OpenAiCompletionsCompat
	e := json.Unmarshal(raw, &v)
	return CompatKind{OpenAiCompletions: &v}, e
}
func marshalRawObject(o OrderedObject) []byte { b, _ := json.Marshal(o); return b }
func ModelCompatFromKind(v CompatKind) (ModelCompat, error) {
	var x any
	switch {
	case v.AnthropicMessages != nil && v.OpenAiResponses == nil && v.OpenAiCompletions == nil:
		x = v.AnthropicMessages
	case v.AnthropicMessages == nil && v.OpenAiResponses != nil && v.OpenAiCompletions == nil:
		x = v.OpenAiResponses
	case v.AnthropicMessages == nil && v.OpenAiResponses == nil && v.OpenAiCompletions != nil:
		x = v.OpenAiCompletions
	default:
		return ModelCompat{}, fmt.Errorf("compat kind must have exactly one variant")
	}
	b, e := json.Marshal(x)
	if e != nil {
		return ModelCompat{}, e
	}
	var o OrderedObject
	e = json.Unmarshal(b, &o)
	return ModelCompat{Raw: o}, e
}
