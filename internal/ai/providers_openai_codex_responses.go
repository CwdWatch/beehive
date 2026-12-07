package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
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
		items := append([]any(nil), input...)
		items = append(items, map[string]any{"role": "developer", "content": tail})
		body["input"] = items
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
		value := ClampThinkingLevel(&model, *reasoning)
		if value == ThinkingLevelOff {
			reasoning = nil
		} else {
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
	cacheableGuidance := input.SystemPrompt != nil && SupportsMessageCacheBreakpoints(model.ID)
	paramsOpts := map[string]any{"text_verbosity": verbosity, "tail_context": stringValue(options.TailContext), "cacheable_guidance": cacheableGuidance}
	if reasoningName != "" {
		effort := reasoningName
		level := ModelThinkingLevel(reasoningName)
		if mapped, exists := model.ThinkingLevelMap[level]; exists {
			if mapped == nil {
				effort = ""
			} else {
				effort = *mapped
			}
		} else if level == ThinkingLevelOff {
			effort = "none"
		}
		if effort != "" {
			paramsOpts["reasoning_effort"] = effort
		}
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
	requestInput := ConvertResponsesMessagesForModel(model, input, openAIResponsesToolCallProviders(), cacheableGuidance)
	if cacheableGuidance && len(requestInput) > 0 {
		if first, ok := requestInput[0].(map[string]any); ok && first["role"] == "system" {
			first["role"] = "developer"
		}
	}
	bodyValue := BuildCodexRequestBody(model.ID, func() string {
		if input.SystemPrompt != nil {
			return *input.SystemPrompt
		}
		return ""
	}(), requestInput, paramsOpts)
	if len(input.Tools) > 0 {
		bodyValue["tools"] = ConvertResponsesTools(input.Tools)
	}
	if IsCodexDaybreakTarget(model) {
		ApplyDaybreak(bodyValue, CodexDaybreakBlue(ctx, model, token))
	}
	body, err := json.Marshal(bodyValue)
	if err != nil {
		emitCodexFailure(writer, model, err.Error())
		return
	}
	if options.OnPayload != nil {
		if replacement := options.OnPayload(body, &model); replacement != nil {
			body = *replacement
		}
	}
	if runCodexWebsocket(ctx, model, options, account, token, body, writer) {
		return
	}
	if options.Transport == nil || *options.Transport != Transport("sse") {
		RecordWebsocketSSEFallback(options.SessionID)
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
		if options.SessionID != nil && (options.Transport == nil || *options.Transport != Transport("sse")) {
			ClearFailedFallback(*options.SessionID)
		}
		if ctx.Err() != nil {
			err = errors.New("Request was aborted")
		}
		emitCodexFailure(writer, model, err.Error())
		return
	}
	defer response.Body.Close()
	if options.OnResponse != nil {
		headers := make(map[string]string, len(response.Header))
		for name, values := range response.Header {
			headers[name] = strings.Join(values, ", ")
		}
		options.OnResponse(shared.ProviderResponse{Status: uint16(response.StatusCode), Headers: headers}, &model)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		apiErr := ParseCodexHTTPError(uint16(response.StatusCode), string(raw), response.Header.Get("Retry-After"), time.Now().UnixMilli())
		emitCodexFailure(writer, model, apiErr.Message)
		return
	}
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 2*1024*1024)
	message := InitialAssistantMessage(APIOpenAICodexResponses, model.Provider, model.ID)
	startRaw, _ := json.Marshal(map[string]any{"type": "start", "partial": message})
	writer.Push(shared.AssistantMessageEvent{Type: "start", Raw: startRaw})
	var data strings.Builder
	var accumulated strings.Builder
	streamState := NewResponsesStreamState()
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
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			emitCodexFailure(writer, model, "Invalid Codex SSE JSON: "+err.Error())
			return
		}
		mapped, streamErr := MapCodexEvent(event)
		if streamErr != nil {
			emitCodexFailure(writer, model, streamErr.API.Message)
			return
		}
		if mapped.Event != nil {
			event = mapped.Event
		}
		if err := streamState.HandleResponsesEvent(event); err != nil {
			emitCodexFailure(writer, model, err.Error())
			return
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
					message.Usage = codexProjectedUsage(usage, resp, model, options.ServiceTier)
				}
				if content := codexResponseContent(resp); len(content) > 0 {
					message.Content = content
				}
				status, _ := resp["status"].(string)
				if status == "incomplete" {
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
func runCodexWebsocket(ctx context.Context, model Model, options StreamOptions, account, token string, body []byte, writer *AssistantMessageEventWriter) bool {
	return runCodexWebsocketAttempt(ctx, model, options, account, token, body, writer, false)
}

func runCodexWebsocketAttempt(ctx context.Context, model Model, options StreamOptions, account, token string, body []byte, writer *AssistantMessageEventWriter, retriedStale bool) bool {
	transport := Transport("auto")
	if options.Transport != nil {
		transport = *options.Transport
	}
	if transport == Transport("sse") {
		return false
	}
	if IsWebsocketSSEFallbackActive(options.SessionID) {
		RecordWebsocketSSEFallback(options.SessionID)
		return false
	}
	headers := make(http.Header)
	requestID := CreateCodexRequestID()
	if options.SessionID != nil {
		requestID = *options.SessionID
	}
	for _, header := range BuildWebsocketHeaders(model.Headers, options.Headers, account, token, requestID) {
		headers.Set(header[0], header[1])
	}
	session := ""
	if options.SessionID != nil {
		session = *options.SessionID
	}
	connection, err := AcquireWebsocket(ctx, ResolveCodexWebsocketURL(model.BaseURL), headers, session)
	if err != nil {
		var transportErr WebSocketTransportError
		if errors.As(err, &transportErr) {
			RecordWebsocketFailure(options.SessionID, err)
			return false
		}
		emitCodexFailure(writer, model, err.Error())
		return true
	}
	fullBody := append(json.RawMessage(nil), body...)
	requestBody := connection.BuildRequestBody(body)
	if options.SessionID != nil {
		var requestMap map[string]any
		if json.Unmarshal(requestBody, &requestMap) == nil {
			useCache := transport == Transport("websocket-cached") || transport == Transport("auto") || options.Transport == nil
			RecordRequestStats(*options.SessionID, connection.Reused, useCache, requestMap)
		}
	}
	events, err := connection.SendRequest(ctx, requestBody)
	if err != nil {
		ReleaseWebsocket(connection, false, nil)
		if ctx.Err() != nil {
			emitCodexFailure(writer, model, "Request was aborted")
			return true
		}
		RecordWebsocketFailure(options.SessionID, err)
		return false
	}
	message := InitialAssistantMessage(APIOpenAICodexResponses, model.Provider, model.ID)
	state := NewResponsesStreamState()
	visible := false
	var text strings.Builder
	var terminalEvent map[string]any
	for item := range events {
		if item.Terminal != nil {
			failure := item.Terminal
			if failure.API == nil && failure.Protocol == nil && failure.Transport == nil && !failure.Aborted {
				break
			}
			if failure.Aborted || ctx.Err() != nil {
				ReleaseWebsocket(connection, false, nil)
				emitCodexFailure(writer, model, "Request was aborted")
				return true
			}
			if failure.API != nil {
				ReleaseWebsocket(connection, false, nil)
				emitCodexFailure(writer, model, failure.API.Message)
				return true
			}
			if failure.Protocol != nil {
				ReleaseWebsocket(connection, false, nil)
				emitCodexFailure(writer, model, failure.Protocol.Message)
				return true
			}
			ReleaseWebsocket(connection, false, nil)
			transportFailure := errors.New(codexTransportFailureMessage(failure))
			RecordWebsocketFailure(options.SessionID, transportFailure)
			if visible {
				emitCodexFailure(writer, model, transportFailure.Error())
				return true
			}
			return false
		}
		event := item.Event
		if !visible && IsCodexVisibleResponseEventMap(event) {
			visible = true
			startRaw, _ := json.Marshal(map[string]any{"type": "start", "partial": message})
			writer.Push(shared.AssistantMessageEvent{Type: "start", Raw: startRaw})
		}
		mapped, streamErr := MapCodexEvent(event)
		if streamErr != nil {
			ReleaseWebsocket(connection, false, nil)
			if !visible && !retriedStale && IsStaleCodexContinuationError(*streamErr) {
				return runCodexWebsocketAttempt(ctx, model, options, account, token, body, writer, true)
			}
			emitCodexFailure(writer, model, streamErr.API.Message)
			return true
		}
		if mapped.Event != nil {
			event = mapped.Event
		}
		if err := state.HandleResponsesEvent(event); err != nil {
			ReleaseWebsocket(connection, false, nil)
			emitCodexFailure(writer, model, err.Error())
			return true
		}
		kind, _ := event["type"].(string)
		if kind == "response.output_text.delta" {
			delta, _ := event["delta"].(string)
			if delta != "" {
				text.WriteString(delta)
				message.Content = []shared.AssistantContentBlock{{Type: "text", Text: &shared.TextContent{Text: text.String()}}}
				emitCodexTextDelta(writer, message, delta)
			}
		}
		if mapped.Done {
			terminalEvent = event
			break
		}
	}
	if !visible {
		ReleaseWebsocket(connection, false, nil)
		emitCodexFailure(writer, model, "Codex WebSocket stream ended without a response")
		return true
	}
	response, _ := terminalEvent["response"].(map[string]any)
	if id, ok := response["id"].(string); ok {
		message.ResponseID = &id
	}
	if usage, ok := response["usage"].(map[string]any); ok {
		message.Usage = codexProjectedUsage(usage, response, model, options.ServiceTier)
	}
	if status, _ := response["status"].(string); status == "incomplete" {
		message.StopReason = shared.StopReasonLength
	}
	if content := codexResponseContent(response); len(content) > 0 {
		message.Content = content
	}
	var continuation *ContinuationState
	if transport == Transport("websocket-cached") || transport == Transport("auto") || options.Transport == nil {
		if message.ResponseID != nil {
			items, _ := response["output"].([]any)
			raws := make([]json.RawMessage, 0, len(items))
			for _, value := range items {
				raw, marshalErr := json.Marshal(value)
				if marshalErr == nil {
					raws = append(raws, raw)
				}
			}
			continuation = &ContinuationState{LastRequestBody: fullBody, LastResponseID: *message.ResponseID, LastResponseItems: raws, ConnectionID: connection.ConnectionID}
		}
	}
	ReleaseWebsocket(connection, true, continuation)
	emitCodexDone(writer, message)
	return true
}

func codexTransportFailureMessage(failure *CodexStreamError) string {
	if failure.Transport != nil {
		return failure.Transport.Message
	}
	return "WebSocket request failed"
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
	u.TotalTokens = u.Input + u.Output + u.CacheRead + u.CacheWrite
	return u
}

func codexProjectedUsage(usage, response map[string]any, model Model, requestTier *ServiceTier) shared.Usage {
	input := responseUint(usage["input_tokens"])
	details, _ := usage["input_tokens_details"].(map[string]any)
	cached := responseUint(details["cached_tokens"])
	u := shared.Usage{Input: input - min(input, cached), Output: responseUint(usage["output_tokens"]), CacheRead: cached, TotalTokens: responseUint(usage["total_tokens"])}
	CalculateCost(&model, &u, nil)
	var responseTier, requested *string
	if tier, ok := response["service_tier"].(string); ok {
		responseTier = &tier
	}
	if requestTier != nil {
		tier := string(*requestTier)
		requested = &tier
	}
	ApplyCodexServiceTierPricing(&u, ResolveCodexServiceTier(responseTier, requested), model.ID)
	return u
}
func emitCodexFailure(writer *AssistantMessageEventWriter, model Model, message string) {
	out := InitialAssistantMessage(APIOpenAICodexResponses, model.Provider, model.ID)
	reason := "error"
	if message == "Request was aborted" {
		out.StopReason = shared.StopReasonAborted
		reason = "aborted"
	} else {
		out.StopReason = shared.StopReasonError
	}
	out.ErrorMessage = &message
	raw, _ := json.Marshal(map[string]any{"type": "error", "reason": reason, "error": out})
	writer.Push(shared.AssistantMessageEvent{Type: "error", Raw: raw})
	writer.End(&out)
}
func emitCodexTextDelta(writer *AssistantMessageEventWriter, message shared.AssistantMessage, delta string) {
	raw, _ := json.Marshal(map[string]any{"type": "text_delta", "delta": delta, "contentIndex": 0, "partial": message})
	writer.Push(shared.AssistantMessageEvent{Type: "text_delta", Raw: raw})
}
func emitCodexDone(writer *AssistantMessageEventWriter, message shared.AssistantMessage) {
	if message.StopReason == shared.StopReasonStop {
		for _, block := range message.Content {
			if block.Type == "toolCall" {
				message.StopReason = shared.StopReasonToolUse
				break
			}
		}
	}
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

func codexResponseContent(response map[string]any) []shared.AssistantContentBlock {
	var content []shared.AssistantContentBlock
	items, _ := response["output"].([]any)
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch item["type"] {
		case "message":
			role, _ := item["role"].(string)
			if role != "assistant" {
				continue
			}
			id, _ := item["id"].(string)
			parts, _ := item["content"].([]any)
			for _, rawPart := range parts {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				kind, _ := part["type"].(string)
				text, _ := part["text"].(string)
				if text == "" {
					text, _ = part["refusal"].(string)
				}
				if (kind == "output_text" || kind == "refusal") && text != "" {
					var signature *string
					if id != "" {
						encoded := EncodeTextSignatureV1(id, nil)
						signature = &encoded
					}
					content = append(content, shared.AssistantContentBlock{Type: "text", Text: &shared.TextContent{Text: text, TextSignature: signature}})
				}
			}
		case "reasoning":
			parts, _ := item["summary"].([]any)
			var summary strings.Builder
			for _, rawPart := range parts {
				if part, ok := rawPart.(map[string]any); ok {
					if text, ok := part["text"].(string); ok {
						summary.WriteString(text)
					}
				}
			}
			if summary.Len() > 0 {
				var signature *string
				if encrypted, ok := item["encrypted_content"].(string); ok && encrypted != "" {
					signature = &encrypted
				}
				content = append(content, shared.AssistantContentBlock{Type: "thinking", Thinking: &shared.ThinkingContent{Thinking: summary.String(), ThinkingSignature: signature}})
			}
		case "function_call":
			name, _ := item["name"].(string)
			callID, _ := item["call_id"].(string)
			itemID, _ := item["id"].(string)
			if callID == "" || name == "" {
				continue
			}
			arguments, _ := item["arguments"].(string)
			var parsed shared.OrderedObject
			if json.Unmarshal([]byte(arguments), &parsed) != nil {
				parsed = shared.OrderedObject{}
			}
			encodedID := callID + "|" + itemID
			content = append(content, shared.AssistantContentBlock{Type: "toolCall", ToolCall: &shared.ToolCall{ID: encodedID, Name: name, Arguments: parsed}})
		}
	}
	return content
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
