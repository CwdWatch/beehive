package ai

import (
	"encoding/json"
	"strings"

	"github.com/csmoke66/beehive/internal/types"
)

func BuildOpenAICompletionHeaders(provider, apiKey string, modelHeaders, optionHeaders map[string]string, cacheSessionID, conversationID *string, sendAffinity bool) []Header {
	headers := []Header{{"Authorization", "Bearer " + apiKey}}
	for k, v := range modelHeaders {
		setCodexHeader(&headers, k, v)
	}
	if cacheSessionID != nil && sendAffinity {
		for _, key := range []string{"session_id", "x-client-request-id", "x-session-affinity"} {
			headers = append(headers, Header{key, *cacheSessionID})
		}
	}
	for k, v := range optionHeaders {
		setCodexHeader(&headers, k, v)
	}
	var session *string
	if conversationID != nil {
		session = conversationID
	}
	ApplyOpenCodeHeaders(&headers, provider, session)
	return headers
}
func OpenAICompletionReasoningParams(format, effort string, enabled *bool, supportsEffort bool) map[string]any {
	p := map[string]any{}
	if format == "zai" || format == "qwen" {
		p["enable_thinking"] = effort != ""
	} else if format == "qwen-chat-template" {
		p["chat_template_kwargs"] = map[string]any{"enable_thinking": effort != "", "preserve_thinking": true}
	} else if format == "deepseek" {
		kind := "disabled"
		if effort != "" {
			kind = "enabled"
		}
		p["thinking"] = map[string]any{"type": kind}
		if effort != "" {
			p["reasoning_effort"] = effort
		}
	} else if format == "openrouter" {
		if supportsEffort && effort != "" {
			p["reasoning"] = map[string]any{"effort": effort}
		}
	} else if supportsEffort && effort != "" {
		p["reasoning_effort"] = effort
	}
	if enabled != nil && format == "openrouter" && *enabled && effort == "" {
		p["reasoning"] = map[string]any{"enabled": true}
	}
	return p
}
func ApplyCompletionServiceTier(params map[string]any, provider, tier string) {
	if tier == "" {
		return
	}
	if provider == "openai" || provider == "openrouter" {
		params["service_tier"] = tier
	}
}
func EnsureUniqueHeaderNames(headers []Header) []Header {
	out := make([]Header, 0, len(headers))
	for _, h := range headers {
		found := -1
		for i, v := range out {
			if strings.EqualFold(v[0], h[0]) {
				found = i
				break
			}
		}
		if found >= 0 {
			out = append(out[:found], out[found+1:]...)
		}
		out = append(out, h)
	}
	return out
}

type OpenAICompletionOptions struct {
	Base             StreamOptions
	ToolChoice       any
	ReasoningEffort  *ModelThinkingLevel
	ReasoningEnabled *bool
}
type OpenAICompletionCacheControl struct{ TTL string }

func (c OpenAICompletionCacheControl) value() map[string]any {
	v := map[string]any{"type": "ephemeral"}
	if c.TTL != "" {
		v["ttl"] = c.TTL
	}
	return v
}

// BuildOpenAICompletionParams assembles the chat-completions request payload.
func BuildOpenAICompletionParams(model *Model, context *Context, options *OpenAICompletionOptions, compat OpenAICompatSettings, retention CacheRetention, cacheControl *OpenAICompletionCacheControl) map[string]any {
	p := map[string]any{"model": model.ID, "messages": ConvertOpenAICompletionMessages(model, context, compat), "stream": true}
	var opt OpenAICompletionOptions
	if options != nil {
		opt = *options
	}
	if (strings.Contains(model.BaseURL, "api.openai.com") && retention != CacheRetentionNone) || retention == CacheRetentionLong && compat.SupportsLongCacheRetention {
		if opt.Base.SessionID != nil {
			p["prompt_cache_key"] = *opt.Base.SessionID
		}
	}
	if retention == CacheRetentionLong && compat.SupportsLongCacheRetention {
		p["prompt_cache_retention"] = "24h"
	}
	if compat.SupportsUsageInStreaming {
		p["stream_options"] = map[string]any{"include_usage": true}
	}
	if compat.SupportsStore {
		p["store"] = false
	}
	if opt.Base.MaxTokens != nil {
		field := compat.MaxTokensField
		if field == "" {
			field = "max_completion_tokens"
		}
		p[field] = *opt.Base.MaxTokens
	}
	if opt.Base.Temperature != nil {
		p["temperature"] = *opt.Base.Temperature
	}
	if context != nil && len(context.Tools) > 0 {
		p["tools"] = ConvertOpenAICompletionTools(context.Tools, compat)
		if compat.ZAIToolStream {
			p["tool_stream"] = true
		}
	} else if context != nil && hasCompletionsToolHistory(context.Messages) {
		p["tools"] = []any{}
	}
	if cacheControl != nil {
		ApplyOpenAICompletionCacheControl(p, *cacheControl)
	}
	if opt.ToolChoice != nil {
		p["tool_choice"] = opt.ToolChoice
	}
	effort := ""
	if opt.ReasoningEffort != nil {
		effort = mappedCompletionEffort(model, *opt.ReasoningEffort)
	}
	if SupportsThinking(model) {
		for k, v := range OpenAICompletionReasoningParams(compat.ThinkingFormat, effort, opt.ReasoningEnabled, compat.SupportsReasoningEffort) {
			p[k] = v
		}
		if opt.ReasoningEnabled != nil && !*opt.ReasoningEnabled && effort == "" && (compat.ThinkingFormat == "openai" || compat.ThinkingFormat == "" || compat.ThinkingFormat == "openrouter") {
			off, exists := model.ThinkingLevelMap[ThinkingLevelOff]
			if !(exists && off == nil) {
				value := "none"
				if off != nil {
					value = *off
				}
				if compat.ThinkingFormat == "openrouter" {
					if compat.SupportsReasoningEffort {
						p["reasoning"] = map[string]any{"effort": value}
					} else {
						p["reasoning"] = map[string]any{"enabled": false}
					}
				} else if compat.SupportsReasoningEffort {
					p["reasoning_effort"] = value
				}
			}
		}
	}
	if strings.Contains(model.BaseURL, "openrouter.ai") && compat.OpenRouterRouting != nil {
		p["provider"] = compat.OpenRouterRouting
	}
	if strings.Contains(model.BaseURL, "ai-gateway.vercel.sh") && compat.VercelGatewayRouting != nil {
		b, _ := json.Marshal(compat.VercelGatewayRouting)
		var route map[string]any
		_ = json.Unmarshal(b, &route)
		gateway := map[string]any{}
		for _, k := range []string{"only", "order"} {
			if v, ok := route[k]; ok {
				gateway[k] = v
			}
		}
		if len(gateway) > 0 {
			p["providerOptions"] = map[string]any{"gateway": gateway}
		}
	}
	if opt.Base.ServiceTier != nil && (model.Provider == "openai" || model.Provider == "openrouter") {
		p["service_tier"] = *opt.Base.ServiceTier
	}
	return p
}
func hasCompletionsToolHistory(messages []types.Message) bool {
	for _, m := range messages {
		if m.Assistant != nil {
			for _, b := range m.Assistant.Content {
				if b.Type == "toolCall" {
					return true
				}
			}
		}
		if m.ToolResult != nil {
			return true
		}
	}
	return false
}
func ApplyOpenAICompletionCacheControl(params map[string]any, cache OpenAICompletionCacheControl) {
	cc := cache.value()
	if tools, ok := params["tools"].([]map[string]any); ok && len(tools) > 0 {
		tools[len(tools)-1]["cache_control"] = cc
	} else if tools, ok := params["tools"].([]any); ok && len(tools) > 0 {
		if m, ok := tools[len(tools)-1].(map[string]any); ok {
			m["cache_control"] = cc
		}
	}
	msgs, ok := params["messages"].([]map[string]any)
	if !ok {
		return
	}
	for _, m := range msgs {
		r, _ := m["role"].(string)
		if r == "system" || r == "developer" {
			addCompletionCacheControl(m, cc)
			break
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		r, _ := msgs[i]["role"].(string)
		if r == "user" || r == "assistant" || r == "tool" {
			if addCompletionCacheControl(msgs[i], cc) {
				break
			}
		}
	}
}
func addCompletionCacheControl(m map[string]any, cc map[string]any) bool {
	switch c := m["content"].(type) {
	case string:
		if c == "" {
			return false
		}
		m["content"] = []any{map[string]any{"type": "text", "text": c, "cache_control": cc}}
		return true
	case []any:
		for i := len(c) - 1; i >= 0; i-- {
			if b, ok := c[i].(map[string]any); ok && b["type"] == "text" {
				b["cache_control"] = cc
				return true
			}
		}
	case []map[string]any:
		for i := len(c) - 1; i >= 0; i-- {
			if c[i]["type"] == "text" {
				c[i]["cache_control"] = cc
				return true
			}
		}
	}
	return false
}

func mappedCompletionEffort(model *Model, level ModelThinkingLevel) string {
	if v, ok := model.ThinkingLevelMap[level]; ok && v != nil {
		return *v
	}
	return string(level)
}
