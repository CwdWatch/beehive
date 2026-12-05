package models

import (
	"encoding/json"
	"strings"
)

var openAICompletionsKeys = stringSet("zaiToolStream sendSessionAffinityHeaders supportsStore supportsDeveloperRole supportsReasoningEffort supportsUsageInStreaming maxTokensField requiresToolResultName requiresAssistantAfterToolResult requiresThinkingAsText requiresReasoningContentOnAssistantMessages thinkingFormat cacheControlFormat openRouterRouting vercelGatewayRouting supportsStrictMode supportsLongCacheRetention")
var openAIResponsesKeys = stringSet("sendSessionIdHeader supportsLongCacheRetention")
var anthropicMessagesKeys = stringSet("supportsEagerToolInputStreaming supportsLongCacheRetention requiresThinkingSignature")
var thinkingFormats = stringSet("openai openrouter deepseek zai qwen qwen-chat-template")

func stringSet(s string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, v := range strings.Fields(s) {
		out[v] = struct{}{}
	}
	return out
}
func IsModelCompat(api string, compat map[string]any) bool {
	if compat == nil {
		return true
	}
	var keys map[string]struct{}
	switch api {
	case "openai-completions":
		keys = openAICompletionsKeys
	case "openai-responses", "openai-codex-responses", "azure-openai-responses":
		keys = openAIResponsesKeys
	case "anthropic-messages":
		keys = anthropicMessagesKeys
	default:
		return false
	}
	for key, value := range compat {
		if _, ok := keys[key]; !ok || !fieldValid(api, key, value) {
			return false
		}
	}
	return true
}
func fieldValid(api, key string, value any) bool {
	if api != "openai-completions" {
		_, ok := value.(bool)
		return ok
	}
	switch key {
	case "maxTokensField":
		v, ok := value.(string)
		return ok && (v == "max_completion_tokens" || v == "max_tokens")
	case "thinkingFormat":
		v, ok := value.(string)
		if !ok {
			return false
		}
		_, ok = thinkingFormats[v]
		return ok
	case "cacheControlFormat":
		v, ok := value.(string)
		return ok && v == "anthropic"
	case "openRouterRouting":
		return openRouterRoutingValid(value)
	case "vercelGatewayRouting":
		return vercelGatewayRoutingValid(value)
	default:
		_, ok := value.(bool)
		return ok
	}
}
func stringListValid(value any) bool {
	items, ok := value.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if _, ok := item.(string); !ok {
			return false
		}
	}
	return true
}
func openRouterRoutingValid(value any) bool {
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key, v := range obj {
		switch key {
		case "allow_fallbacks", "require_parameters", "zdr", "enforce_distillable_text":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "data_collection":
			s, ok := v.(string)
			if !ok || s != "deny" && s != "allow" {
				return false
			}
		case "order", "only", "ignore", "quantizations":
			if !stringListValid(v) {
				return false
			}
		case "sort":
			if !sortValid(v) {
				return false
			}
		case "max_price":
			if !maxPriceValid(v) {
				return false
			}
		case "preferred_min_throughput", "preferred_max_latency":
			if !thresholdValid(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func sortValid(value any) bool {
	if _, ok := value.(string); ok {
		return true
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key, v := range obj {
		switch key {
		case "by":
			if _, ok := v.(string); !ok {
				return false
			}
		case "partition":
			if _, ok := v.(string); !ok && v != nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func maxPriceValid(value any) bool {
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	allowed := stringSet("prompt completion image audio request")
	for key, v := range obj {
		if _, ok := allowed[key]; !ok {
			return false
		}
		switch v.(type) {
		case string, json.Number, float64, float32, int, int64, uint64, uint32:
		default:
			return false
		}
	}
	return true
}
func thresholdValid(value any) bool {
	if isNumber(value) {
		return true
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key, v := range obj {
		switch key {
		case "p50", "p75", "p90", "p99":
			if !isNumber(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
func isNumber(value any) bool {
	switch value.(type) {
	case json.Number, float64, float32, int, int64, uint64, uint32:
		return true
	default:
		return false
	}
}
func vercelGatewayRoutingValid(value any) bool {
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for key, v := range obj {
		if key != "only" && key != "order" || !stringListValid(v) {
			return false
		}
	}
	return true
}
