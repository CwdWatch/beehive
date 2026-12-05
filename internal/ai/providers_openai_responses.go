package ai

import (
	"encoding/json"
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

func GetOpenAIResponsesCompatibilityForModel(model Model) OpenAIResponsesCompatibility {
	var compat OpenAiResponsesCompat
	if model.Compat != nil {
		if raw, err := json.Marshal(model.Compat.Raw); err == nil {
			_ = json.Unmarshal(raw, &compat)
		}
	}
	return GetOpenAIResponsesCompatibility(compat.SendSessionIDHeader, compat.SupportsLongCacheRetention)
}
func GetPromptCacheRetention(compat OpenAIResponsesCompatibility, retention CacheRetentionMode) *string {
	if retention == openaiResponsesRetentionLong && compat.SupportsLongCacheRetention {
		s := "24h"
		return &s
	}
	return nil
}
func BuildOpenAIResponsesHeaders(provider, apiKey string, modelHeaders, optionHeaders map[string]string, cacheSessionID, sessionID *string, sendSessionID bool) []Header {
	h := []Header{{"Authorization", "Bearer " + apiKey}}
	for k, v := range modelHeaders {
		setCodexHeader(&h, k, v)
	}
	if cacheSessionID != nil {
		if sendSessionID {
			h = append(h, Header{"session_id", *cacheSessionID})
		}
		h = append(h, Header{"x-client-request-id", *cacheSessionID})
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
	} else if duration := GetPromptCacheRetention(compat, retention); duration != nil {
		params["prompt_cache_retention"] = *duration
	}
}
func ResponsesAPIBaseURL(baseURL string) string {
	return strings.TrimRight(baseURL, "/") + "/responses"
}

func BuildOpenAIResponsesParams(modelID, provider string, input []any, options map[string]any, retention CacheRetentionMode, compat OpenAIResponsesCompatibility) map[string]any {
	params := map[string]any{"model": modelID, "input": input, "stream": true, "store": false}
	AddOpenAIResponsesCacheParams(params, provider, modelID, retention, compat, stringPointerOption(options, "session_id"))
	if provider == "openai" && SupportsMessageCacheBreakpoints(modelID) {
		delete(params, "prompt_cache_retention")
		switch {
		case retention == openaiResponsesRetentionNone:
			params["prompt_cache_options"] = map[string]any{"mode": "explicit"}
		case retention == openaiResponsesRetentionLong && compat.SupportsLongCacheRetention:
			params["prompt_cache_options"] = map[string]any{"ttl": "12h"}
		}
	}
	if v, ok := options["max_tokens"]; ok {
		params["max_output_tokens"] = v
	}
	for _, key := range []string{"temperature", "tools"} {
		if v, ok := options[key]; ok {
			params[key] = v
		}
	}
	if tier, ok := options["service_tier"]; ok && provider != "github-copilot" {
		params["service_tier"] = tier
	}
	if reasoning, ok := options["reasoning"].(map[string]any); ok {
		params["reasoning"] = reasoning
		params["include"] = []string{"reasoning.encrypted_content"}
	}
	return params
}

// BuildOpenAIResponsesParamsForModel applies model-aware request defaults used by Responses
// streaming and remote compaction, including reasoning and converted context tools.
func BuildOpenAIResponsesParamsForModel(model Model, context Context, options map[string]any, retention CacheRetentionMode, compat OpenAIResponsesCompatibility) map[string]any {
	input := ConvertResponsesMessagesForModel(model, context, []string{"openai", "openai-codex", "opencode"}, true)
	apiOptions := make(map[string]any, len(options)+1)
	for key, value := range options {
		apiOptions[key] = value
	}
	if tail, ok := apiOptions["tail_context"].(string); ok {
		input = AppendResponsesTailContext(input, &tail)
	}
	if len(context.Tools) > 0 {
		apiOptions["tools"] = ConvertResponsesTools(context.Tools)
	}
	supportsThinking := SupportsThinking(&model)
	if !supportsThinking {
		delete(apiOptions, "reasoning")
	}
	params := BuildOpenAIResponsesParams(model.ID, model.Provider, input, apiOptions, retention, compat)
	if supportsThinking {
		if _, exists := params["reasoning"]; !exists {
			effort, hasEffort := apiOptions["reasoning_effort"].(string)
			summary, hasSummary := apiOptions["reasoning_summary"].(string)
			if hasEffort || hasSummary {
				if !hasEffort || effort == "" {
					effort = string(ModelThinkingLevel("medium"))
				}
				if mapped, exists := model.ThinkingLevelMap[ModelThinkingLevel(effort)]; exists && mapped != nil {
					effort = *mapped
				}
				if !hasSummary || summary == "" {
					summary = "auto"
				}
				params["reasoning"] = map[string]any{"effort": effort, "summary": summary}
				params["include"] = []string{"reasoning.encrypted_content"}
			} else if model.Provider != "github-copilot" {
				off := "none"
				if v, exists := model.ThinkingLevelMap[ModelThinkingLevel(ThinkingLevelOff)]; exists && v == nil {
					off = ""
				} else if exists && v != nil {
					off = *v
				}
				if off != "" {
					params["reasoning"] = map[string]any{"effort": off}
				}
			}
		}
		if model.Provider == "xai" {
			params["include"] = []string{"reasoning.encrypted_content"}
		}
	}
	return params
}
func stringPointerOption(options map[string]any, key string) *string {
	if s, ok := options[key].(string); ok {
		return &s
	}
	return nil
}
