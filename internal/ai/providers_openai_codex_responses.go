package ai

import (
	"context"
	"strings"
)

const APIOpenAICodexResponses = "openai-codex-responses"

type CodexTextVerbosity uint8

const (
	CodexTextVerbosityLow CodexTextVerbosity = iota
	CodexTextVerbosityMedium
	CodexTextVerbosityHigh
)

func (v CodexTextVerbosity) String() string {
	switch v {
	case CodexTextVerbosityLow:
		return "low"
	case CodexTextVerbosityMedium:
		return "medium"
	case CodexTextVerbosityHigh:
		return "high"
	default:
		return "low"
	}
}

type CodexTransport uint8

const (
	CodexTransportSSE CodexTransport = iota
	CodexTransportWebsocket
	CodexTransportWebsocketCached
	CodexTransportAuto
)

func CodexTransportDebugName(t CodexTransport) string {
	switch t {
	case CodexTransportSSE:
		return "sse"
	case CodexTransportWebsocket:
		return "websocket"
	case CodexTransportWebsocketCached:
		return "websocket-cached"
	case CodexTransportAuto:
		return "auto"
	default:
		return "auto"
	}
}
func BuildCodexRequestBody(modelID, systemPrompt string, input []any, options map[string]any) map[string]any {
	if systemPrompt == "" {
		systemPrompt = "You are a helpful assistant."
	}
	instructions := systemPrompt
	if options["cacheable_guidance"] == true {
		instructions = ""
	}
	verbosity := "low"
	if value, ok := options["text_verbosity"].(string); ok && (value == "low" || value == "medium" || value == "high") {
		verbosity = value
	}
	body := map[string]any{"model": modelID, "store": false, "stream": true, "instructions": instructions, "input": input, "text": map[string]any{"verbosity": verbosity}, "include": []string{"reasoning.encrypted_content"}, "tool_choice": "auto", "parallel_tool_calls": true}
	if tail, ok := options["tail_context"].(string); ok && tail != "" {
		body["input"] = append(input, map[string]any{"type": "message", "role": "developer", "content": []any{map[string]any{"type": "input_text", "text": tail}}})
	}
	for _, key := range []string{"prompt_cache_key", "temperature", "service_tier", "tools", "reasoning"} {
		if v, ok := options[key]; ok {
			body[key] = v
		}
	}
	if _, exists := body["reasoning"]; !exists {
		if effort, ok := options["reasoning_effort"].(string); ok && effort != "" {
			summary, _ := options["reasoning_summary"].(string)
			if summary == "" {
				summary = "auto"
			}
			body["reasoning"] = map[string]any{"effort": effort, "summary": summary}
		}
	}
	return body
}
func IsCodexVisibleResponseEvent(eventType string) bool {
	return strings.HasPrefix(eventType, "response.") || eventType == "error"
}

func IsCodexDaybreakTarget(model Model) bool {
	base := strings.TrimRight(strings.TrimSpace(model.BaseURL), "/")
	return model.Api == APIOpenAICodexResponses && (base == "" || base == DefaultCodexBaseURL || base == "https://chatgpt.com/backend-api/codex" || base == "https://chatgpt.com/backend-api/codex/responses")
}
func CodexDaybreakBlue(ctx context.Context, model Model, token string) bool {
	if !IsCodexDaybreakTarget(model) {
		return false
	}
	account, err := ExtractAccountID(token)
	if err != nil {
		return false
	}
	models, err := CodexModels(ctx, account, token)
	if err != nil {
		return false
	}
	for _, entry := range models {
		if entry.Slug == model.ID && entry.DaybreakBlue {
			return true
		}
	}
	return false
}
func CodexDaybreakModelIDs(ctx context.Context, token string) []string {
	account, err := ExtractAccountID(token)
	if err != nil {
		return []string{}
	}
	models, err := CodexModels(ctx, account, token)
	if err != nil {
		return []string{}
	}
	out := make([]string, 0)
	for _, entry := range models {
		if entry.DaybreakBlue {
			out = append(out, entry.Slug)
		}
	}
	return out
}
