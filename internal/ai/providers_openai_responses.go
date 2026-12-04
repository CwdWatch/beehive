package ai

import (
	"os"
	"strings"
)

const APIOpenAIResponses = "openai-responses"

type CacheRetentionMode = CacheRetention

const (
	openaiResponsesRetentionNone  CacheRetentionMode = "none"
	openaiResponsesRetentionShort CacheRetentionMode = "short"
	openaiResponsesRetentionLong  CacheRetentionMode = "long"
)

func ResolveResponsesCacheRetention(retention *CacheRetentionMode) CacheRetentionMode {
	if retention != nil {
		return *retention
	}
	if os.Getenv("BEEHIVE_CACHE_RETENTION") == "long" {
		return openaiResponsesRetentionLong
	}
	return openaiResponsesRetentionShort
}

type OpenAIResponsesCompatibility struct{ SendSessionIDHeader, SupportsLongCacheRetention bool }

func GetOpenAIResponsesCompatibility(sendSessionIDHeader, supportsLongCacheRetention *bool) OpenAIResponsesCompatibility {
	result := OpenAIResponsesCompatibility{true, true}
	if sendSessionIDHeader != nil {
		result.SendSessionIDHeader = *sendSessionIDHeader
	}
	if supportsLongCacheRetention != nil {
		result.SupportsLongCacheRetention = *supportsLongCacheRetention
	}
	return result
}
func GetPromptCacheRetention(compat OpenAIResponsesCompatibility, retention CacheRetentionMode) *string {
	if retention == openaiResponsesRetentionLong && compat.SupportsLongCacheRetention {
		s := "24h"
		return &s
	}
	return nil
}
func BuildOpenAIResponsesHeaders(provider, apiKey string, modelHeaders, optionHeaders map[string]string, sessionID *string, sendSessionID bool) []Header {
	h := []Header{{"Authorization", "Bearer " + apiKey}}
	for k, v := range modelHeaders {
		setCodexHeader(&h, k, v)
	}
	if sessionID != nil {
		if sendSessionID {
			h = append(h, Header{"session_id", *sessionID})
		}
		h = append(h, Header{"x-client-request-id", *sessionID})
	}
	for k, v := range optionHeaders {
		setCodexHeader(&h, k, v)
	}
	ApplyOpenCodeHeaders(&h, provider, sessionID)
	return h
}
func AddOpenAIResponsesCacheParams(params map[string]any, provider, modelID string, retention CacheRetentionMode, compat OpenAIResponsesCompatibility, sessionID *string) {
	if retention != openaiResponsesRetentionNone && sessionID != nil {
		params["prompt_cache_key"] = *sessionID
	}
	if provider == "openai" && SupportsMessageCacheBreakpoints(modelID) {
		if duration := GetPromptCacheRetention(compat, retention); duration != nil {
			params["prompt_cache_retention"] = *duration
		}
	}
}
func ResponsesAPIBaseURL(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/responses"
}

func BuildOpenAIResponsesParams(modelID, provider string, input []any, options map[string]any, retention CacheRetentionMode, compat OpenAIResponsesCompatibility) map[string]any {
	params := map[string]any{"model": modelID, "input": input, "stream": true}
	AddOpenAIResponsesCacheParams(params, provider, modelID, retention, compat, stringPointerOption(options, "session_id"))
	if tools, ok := options["tools"]; ok {
		params["tools"] = tools
	}
	if temperature, ok := options["temperature"]; ok {
		params["temperature"] = temperature
	}
	if tier, ok := options["service_tier"]; ok {
		params["service_tier"] = tier
	}
	if reasoning, ok := options["reasoning"].(map[string]any); ok {
		params["reasoning"] = reasoning
		params["include"] = []string{"reasoning.encrypted_content"}
	}
	return params
}
func stringPointerOption(options map[string]any, key string) *string {
	if s, ok := options[key].(string); ok {
		return &s
	}
	return nil
}
