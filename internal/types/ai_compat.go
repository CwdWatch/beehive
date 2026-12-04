package types

import "encoding/json"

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
type CompatKind interface{ isCompat() }

func (AnthropicMessagesCompat) isCompat() {}
func (OpenAiResponsesCompat) isCompat()   {}
func (OpenAiCompletionsCompat) isCompat() {}
func (c ModelCompat) Kind() (any, error) {
	for _, k := range []string{"supportsEagerToolInputStreaming", "requiresThinkingSignature"} {
		if _, ok := c.Raw.Values[k]; ok {
			var v AnthropicMessagesCompat
			err := json.Unmarshal(marshalRawObject(c.Raw), &v)
			return v, err
		}
	}
	if _, ok := c.Raw.Values["sendSessionIdHeader"]; ok {
		var v OpenAiResponsesCompat
		err := json.Unmarshal(marshalRawObject(c.Raw), &v)
		return v, err
	}
	var v OpenAiCompletionsCompat
	err := json.Unmarshal(marshalRawObject(c.Raw), &v)
	return v, err
}
func marshalRawObject(o OrderedObject) []byte { b, _ := json.Marshal(o); return b }
func ModelCompatFromKind(v any) (ModelCompat, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return ModelCompat{}, e
	}
	var o OrderedObject
	e = json.Unmarshal(b, &o)
	return ModelCompat{Raw: o}, e
}
