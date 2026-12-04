package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	shared "github.com/csmoke66/beehive/internal/types"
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
	return eventType == "response.completed" || eventType == "response.done" || eventType == "response.incomplete" || strings.HasPrefix(eventType, "response.output_") || strings.HasPrefix(eventType, "response.reasoning_") || strings.HasPrefix(eventType, "response.content_") || strings.HasPrefix(eventType, "response.refusal.") || strings.HasPrefix(eventType, "response.function_")
}
func IsCodexVisibleResponseEventMap(event map[string]any) bool {
	typ, ok := event["type"].(string)
	return ok && IsCodexVisibleResponseEvent(typ)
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

// OpenAICodexResponsesOptions describes the ChatGPT Codex endpoint request.
type OpenAICodexResponsesOptions struct {
	Base             StreamOptions
	ReasoningEffort  *ModelThinkingLevel
	ReasoningSummary *ReasoningSummary
	ServiceTier      *ServiceTier
	TextVerbosity    *CodexTextVerbosity
}

func OpenAICodexResponsesOptionsFromBase(base StreamOptions) OpenAICodexResponsesOptions {
	return OpenAICodexResponsesOptions{Base: base}
}

type OpenAICodexResponsesProvider struct{}

func (OpenAICodexResponsesProvider) API() string { return APIOpenAICodexResponses }
func (p OpenAICodexResponsesProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	return p.stream(model, input, options, nil)
}
func (p OpenAICodexResponsesProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	if options == nil {
		return p.stream(model, input, nil, nil)
	}
	reasoning := options.Reasoning
	if reasoning != nil {
		if mapped, exists := model.ThinkingLevelMap[*reasoning]; exists && mapped != nil {
			value := ModelThinkingLevel(*mapped)
			reasoning = &value
		}
	}
	return p.stream(model, input, &options.Base, reasoning)
}
func (p OpenAICodexResponsesProvider) stream(model Model, input Context, base *StreamOptions, reasoning *ModelThinkingLevel) *AssistantMessageEventStream {
	writer, reader := CreateAssistantMessageEventStream()
	opts := StreamOptions{}
	if base != nil {
		opts = *base
	}
	go runCodexSSE(model, input, opts, reasoning, writer)
	return reader
}
func runCodexSSE(model Model, input Context, options StreamOptions, reasoning *ModelThinkingLevel, writer *AssistantMessageEventWriter) {
	ctx := options.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	if options.TimeoutMS != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*options.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	token := GetEnvAPIKey(model.Provider)
	if options.APIKey != nil && *options.APIKey != "" {
		token = *options.APIKey
	}
	if token == "" {
		emitCodexFailure(writer, model, "No API key for provider: "+model.Provider)
		return
	}
	account, err := ExtractAccountID(token)
	if err != nil {
		emitCodexFailure(writer, model, "Failed to extract accountId from token: "+err.Error())
		return
	}
	metadata := options.Metadata
	reasoningName := ""
	if reasoning != nil {
		reasoningName = string(*reasoning)
	} else if raw := metadata["reasoningEffort"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &reasoningName)
	}
	verbosity := "low"
	if raw := metadata["textVerbosity"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &verbosity)
	}
	paramsOpts := map[string]any{"text_verbosity": verbosity, "tail_context": stringValue(options.TailContext)}
	if reasoningName != "" {
		paramsOpts["reasoning_effort"] = reasoningName
	}
	if raw := metadata["reasoningSummary"]; len(raw) > 0 {
		var summary string
		if json.Unmarshal(raw, &summary) == nil {
			paramsOpts["reasoning_summary"] = summary
		}
	}
	if options.SessionID != nil {
		paramsOpts["prompt_cache_key"] = *options.SessionID
	}
	if options.Temperature != nil {
		paramsOpts["temperature"] = *options.Temperature
	}
	if options.ServiceTier != nil {
		paramsOpts["service_tier"] = string(*options.ServiceTier)
	}
	bodyValue := BuildCodexRequestBody(model.ID, func() string {
		if input.SystemPrompt != nil {
			return *input.SystemPrompt
		}
		return ""
	}(), ConvertResponsesMessages(input, true), paramsOpts)
	if len(input.Tools) > 0 {
		bodyValue["tools"] = ConvertResponsesTools(input.Tools)
	}
	body, err := json.Marshal(bodyValue)
	if err != nil {
		emitCodexFailure(writer, model, err.Error())
		return
	}
	url := ResolveCodexURL(model.BaseURL)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		emitCodexFailure(writer, model, err.Error())
		return
	}
	for _, header := range BuildSSEHeaders(model.Headers, options.Headers, account, token, options.SessionID) {
		request.Header.Set(header[0], header[1])
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		emitCodexFailure(writer, model, err.Error())
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		apiErr := ParseCodexHTTPError(uint16(response.StatusCode), string(raw), response.Header.Get("Retry-After"), time.Now().UnixMilli())
		emitCodexFailure(writer, model, apiErr.Message)
		return
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 2*1024*1024)
	message := InitialAssistantMessage(APIOpenAICodexResponses, model.Provider, model.ID)
	var data strings.Builder
	var accumulated strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		if line != "" || data.Len() == 0 {
			continue
		}
		raw := data.String()
		data.Reset()
		if raw == "[DONE]" {
			break
		}
		var event map[string]any
		if json.Unmarshal([]byte(raw), &event) != nil {
			continue
		}
		kind, _ := event["type"].(string)
		if kind == "response.output_text.delta" {
			delta, _ := event["delta"].(string)
			if delta != "" {
				accumulated.WriteString(delta)
				message.Content = []shared.AssistantContentBlock{{Type: "text", Text: &shared.TextContent{Text: accumulated.String()}}}
				emitCodexTextDelta(writer, message, delta)
			}
		}
		if kind == "response.created" {
			if resp, ok := event["response"].(map[string]any); ok {
				if id, ok := resp["id"].(string); ok {
					message.ResponseID = &id
				}
			}
		}
		if kind == "response.failed" || kind == "error" {
			_, streamErr := MapCodexEvent(event)
			if streamErr != nil {
				emitCodexFailure(writer, model, streamErr.Error())
			} else {
				emitCodexFailure(writer, model, "Codex request failed")
			}
			return
		}
		if kind == "response.completed" || kind == "response.done" || kind == "response.incomplete" {
			mapped, _ := MapCodexEvent(event)
			if mapped.Event != nil {
				event = mapped.Event
			}
			if resp, ok := event["response"].(map[string]any); ok {
				if id, ok := resp["id"].(string); ok {
					message.ResponseID = &id
				}
				if usage, ok := resp["usage"].(map[string]any); ok {
					message.Usage = codexUsageFromMap(usage)
				}
				if accumulated.Len() == 0 {
					if text := codexResponseText(resp); text != "" {
						accumulated.WriteString(text)
						message.Content = []shared.AssistantContentBlock{{Type: "text", Text: &shared.TextContent{Text: text}}}
					}
				}
				if status, _ := resp["status"].(string); status == "incomplete" {
					message.StopReason = shared.StopReasonLength
				}
				if status == "failed" {
					emitCodexFailure(writer, model, responsesFailureMessage(map[string]any{"response": resp}))
					return
				}
			}
			if kind == "response.incomplete" {
				message.StopReason = shared.StopReasonLength
			}
			break
		}
	}
	if err := scanner.Err(); err != nil {
		emitCodexFailure(writer, model, err.Error())
		return
	}
	emitCodexDone(writer, message)
}
func codexUsageFromMap(usage map[string]any) shared.Usage {
	get := func(key string) uint64 {
		if n, ok := usage[key].(float64); ok && n > 0 {
			return uint64(n)
		}
		return 0
	}
	u := shared.Usage{Input: get("input_tokens"), Output: get("output_tokens")}
	if details, ok := usage["input_tokens_details"].(map[string]any); ok {
		if n, ok := details["cached_tokens"].(float64); ok && n > 0 {
			u.CacheRead = uint64(n)
		}
	}
	if details, ok := usage["output_tokens_details"].(map[string]any); ok {
		if n, ok := details["reasoning_tokens"].(float64); ok && n > 0 {
			u.Output += uint64(n)
		}
	}
	u.TotalTokens = u.Input + u.Output + u.CacheRead + u.CacheWrite
	return u
}
func emitCodexFailure(writer *AssistantMessageEventWriter, model Model, message string) {
	out := InitialAssistantMessage(APIOpenAICodexResponses, model.Provider, model.ID)
	out.StopReason = shared.StopReasonError
	out.ErrorMessage = &message
	raw, _ := json.Marshal(map[string]any{"type": "error", "reason": "error", "error": out})
	writer.Push(shared.AssistantMessageEvent{Type: "error", Raw: raw})
	writer.End(&out)
}
func emitCodexTextDelta(writer *AssistantMessageEventWriter, message shared.AssistantMessage, delta string) {
	raw, _ := json.Marshal(map[string]any{"type": "text_delta", "delta": delta, "contentIndex": 0, "partial": message})
	writer.Push(shared.AssistantMessageEvent{Type: "text_delta", Raw: raw})
}
func emitCodexDone(writer *AssistantMessageEventWriter, message shared.AssistantMessage) {
	reason := "stop"
	if message.StopReason == shared.StopReasonLength {
		reason = "length"
	} else if message.StopReason == shared.StopReasonToolUse {
		reason = "toolUse"
	}
	raw, _ := json.Marshal(map[string]any{"type": "done", "reason": reason, "message": message})
	writer.Push(shared.AssistantMessageEvent{Type: "done", Raw: raw})
	writer.End(&message)
}

func codexResponseText(response map[string]any) string {
	var out strings.Builder
	items, _ := response["output"].([]any)
	for _, item := range items {
		message, ok := item.(map[string]any)
		if !ok || message["type"] != "message" || message["role"] != "assistant" {
			continue
		}
		parts, _ := message["content"].([]any)
		for _, part := range parts {
			block, ok := part.(map[string]any)
			if !ok || block["type"] != "output_text" {
				continue
			}
			if value, ok := block["text"].(string); ok {
				out.WriteString(value)
			}
		}
	}
	return out.String()
}
