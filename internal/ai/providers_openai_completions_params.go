package ai

import "strings"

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
