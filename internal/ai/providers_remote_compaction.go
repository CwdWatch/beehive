package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

// RemoteCompactionOutput is a provider's compacted context and accounting metadata.
type RemoteCompactionOutput struct {
	Summary   *string
	Payload   json.RawMessage
	Usage     types.Usage
	RequestID *string
}

// SupportsRemoteCompaction reports whether the provider API can compact a conversation remotely.
func SupportsRemoteCompaction(model *Model) bool {
	if model == nil {
		return false
	}
	switch {
	case model.Provider == "anthropic" && model.Api == APIAnthropicMessages,
		model.Provider == "openai" && model.Api == APIOpenAIResponses,
		model.Provider == "openai-codex" && model.Api == APIOpenAICodexResponses:
		return true
	default:
		return false
	}
}

// CompactRemote asks a supported provider to summarize the supplied conversation.
func CompactRemote(model *Model, input *Context, options *StreamOptions, instructions *string) (RemoteCompactionOutput, error) {
	if model == nil || input == nil {
		return RemoteCompactionOutput{}, fmt.Errorf("remote compaction requires a model and context")
	}
	var base StreamOptions
	if options != nil {
		base = *options
	}
	switch {
	case model.Provider == "anthropic" && model.Api == APIAnthropicMessages:
		return compactAnthropicRemote(model, input, base, instructions)
	case model.Provider == "openai" && model.Api == APIOpenAIResponses:
		return compactOpenAIRemote(model, input, base)
	case model.Provider == "openai-codex" && model.Api == APIOpenAICodexResponses:
		return compactCodexRemote(model, input, base)
	default:
		return RemoteCompactionOutput{}, fmt.Errorf("%s has no remote compaction", model.Provider)
	}
}

func compactAnthropicRemote(model *Model, input *Context, options StreamOptions, instructions *string) (RemoteCompactionOutput, error) {
	apiKey := GetEnvAPIKey(model.Provider)
	if options.APIKey != nil {
		apiKey = *options.APIKey
	}
	headers, isOAuth := buildRequestHeaders(model, apiKey, false, false, true, options.Headers, options.SessionID)
	_, cacheControl := getCacheControl(model, options.CacheRetention)
	thinkingOff := false
	anthropicOptions := &AnthropicOptions{Base: options, ThinkingEnabled: &thinkingOff}
	params := buildParams(*model, *input, isOAuth, anthropicOptions, cacheControl)
	delete(params, "stream")
	delete(params, "tool_choice")
	compaction := map[string]any{"type": "summarize"}
	if instructions != nil {
		compaction["instructions"] = *instructions
	}
	params["compaction"] = compaction
	url := strings.TrimRight(model.BaseURL, "/") + "/v1/messages"
	body, requestID, err := postCompactionJSON(model, url, headers, params, options)
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	reply, err := parseAnthropicCompactionReply(body, requestID)
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	usage := types.Usage{Input: reply.Input, Output: reply.Output, CacheRead: reply.CacheRead, CacheWrite: reply.CacheWrite}
	usage.TotalTokens = UsageTotalTokens(&usage)
	CalculateCost(model, &usage, nil)
	return RemoteCompactionOutput{Summary: reply.Summary, Payload: reply.Payload, Usage: usage, RequestID: reply.RequestID}, nil
}

func compactOpenAIRemote(model *Model, input *Context, options StreamOptions) (RemoteCompactionOutput, error) {
	messages := ConvertResponsesMessages(*input, true)
	if options.TailContext != nil {
		messages = append(messages, map[string]any{"role": "developer", "content": SanitizeSurrogates(*options.TailContext)})
	}
	apiOptions := map[string]any{}
	if options.SessionID != nil {
		apiOptions["session_id"] = *options.SessionID
	}
	if options.Temperature != nil {
		apiOptions["temperature"] = *options.Temperature
	}
	if options.ServiceTier != nil {
		apiOptions["service_tier"] = string(*options.ServiceTier)
	}
	retention := ResolveResponsesCacheRetention(options.CacheRetention)
	var modelCompat OpenAiResponsesCompat
	if model.Compat != nil {
		if raw, err := json.Marshal(model.Compat.Raw); err == nil {
			_ = json.Unmarshal(raw, &modelCompat)
		}
	}
	compat := GetOpenAIResponsesCompatibility(modelCompat.SendSessionIDHeader, modelCompat.SupportsLongCacheRetention)
	body := BuildOpenAIResponsesParams(model.ID, model.Provider, messages, apiOptions, retention, compat)
	body["store"] = false
	if model.Provider == "openai" && SupportsMessageCacheBreakpoints(model.ID) {
		delete(body, "prompt_cache_retention")
		switch {
		case retention == openaiResponsesRetentionNone:
			body["prompt_cache_options"] = map[string]any{"mode": "explicit"}
		case retention == openaiResponsesRetentionLong && compat.SupportsLongCacheRetention:
			body["prompt_cache_options"] = map[string]any{"ttl": "12h"}
		}
	}
	if options.MaxTokens != nil {
		body["max_output_tokens"] = *options.MaxTokens
	}
	if len(input.Tools) > 0 {
		body["tools"] = ConvertResponsesTools(input.Tools)
	}
	AppendCompactionTrigger(body)
	apiKey := GetEnvAPIKey(model.Provider)
	if options.APIKey != nil {
		apiKey = *options.APIKey
	}
	headers := BuildOpenAIResponsesHeaders(model.Provider, apiKey, model.Headers, options.Headers, options.SessionID, compat.SendSessionIDHeader)
	url := strings.TrimRight(model.BaseURL, "/") + "/responses"
	events, requestID, err := postCompactionEvents(model, url, headers, body, options)
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	payload, ok := ExtractCompactionItem(events)
	if !ok {
		return RemoteCompactionOutput{}, fmt.Errorf("OpenAI returned no compaction item")
	}
	inputTokens, outputTokens := CompactionTokenUsage(events)
	usage := types.Usage{Input: inputTokens, Output: outputTokens}
	usage.TotalTokens = UsageTotalTokens(&usage)
	CalculateCost(model, &usage, nil)
	wrapped, err := json.Marshal([]json.RawMessage{payload})
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	return RemoteCompactionOutput{Payload: wrapped, Usage: usage, RequestID: requestID}, nil
}

func compactCodexRemote(model *Model, input *Context, options StreamOptions) (RemoteCompactionOutput, error) {
	token := ""
	if options.APIKey != nil && *options.APIKey != "" {
		token = *options.APIKey
	} else {
		token = GetEnvAPIKey(model.Provider)
	}
	if token == "" {
		return RemoteCompactionOutput{}, fmt.Errorf("No API key for provider: %s", model.Provider)
	}
	accountID, err := ExtractAccountID(token)
	if err != nil {
		return RemoteCompactionOutput{}, fmt.Errorf("Failed to extract accountId from token: %w", err)
	}
	params := map[string]any{}
	if options.SessionID != nil {
		params["prompt_cache_key"] = *options.SessionID
	}
	if options.TailContext != nil {
		params["tail_context"] = *options.TailContext
	}
	if options.Temperature != nil {
		params["temperature"] = *options.Temperature
	}
	if options.ServiceTier != nil {
		params["service_tier"] = string(*options.ServiceTier)
	}
	var systemPrompt string
	if input.SystemPrompt != nil {
		systemPrompt = *input.SystemPrompt
	}
	body := BuildCodexRequestBody(model.ID, systemPrompt, ConvertResponsesMessages(*input, true), params)
	if len(input.Tools) > 0 {
		body["tools"] = ConvertResponsesTools(input.Tools)
	}
	AppendCompactionTrigger(body)
	headers := BuildSSEHeaders(model.Headers, options.Headers, accountID, token, options.SessionID)
	events, requestID, err := postCompactionEvents(model, ResolveCodexURL(model.BaseURL), headers, body, options)
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	payload, ok := ExtractCompactionItem(events)
	if !ok {
		return RemoteCompactionOutput{}, fmt.Errorf("OpenAI returned no compaction item")
	}
	inputTokens, outputTokens := CompactionTokenUsage(events)
	usage := types.Usage{Input: inputTokens, Output: outputTokens}
	usage.TotalTokens = UsageTotalTokens(&usage)
	CalculateCost(model, &usage, nil)
	wrapped, err := json.Marshal([]json.RawMessage{payload})
	if err != nil {
		return RemoteCompactionOutput{}, err
	}
	return RemoteCompactionOutput{Payload: wrapped, Usage: usage, RequestID: requestID}, nil
}

func postCompactionEvents(model *Model, url string, headers []Header, body any, options StreamOptions) ([]map[string]any, *string, error) {
	text, requestID, err := postCompaction(model, url, headers, body, options)
	if err != nil {
		return nil, nil, err
	}
	decoder := NewSseDecoder()
	parsed := decoder.PushText(string(text))
	parsed = append(parsed, decoder.Finish()...)
	events := make([]map[string]any, 0, len(parsed))
	for _, event := range parsed {
		data := strings.TrimSpace(event.Data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var value map[string]any
		if json.Unmarshal([]byte(data), &value) == nil {
			events = append(events, value)
		}
	}
	return events, requestID, nil
}

func postCompactionJSON(model *Model, url string, headers []Header, body any, options StreamOptions) (json.RawMessage, *string, error) {
	response, requestID, err := postCompaction(model, url, headers, body, options)
	if err != nil {
		return nil, nil, err
	}
	var value any
	if err := json.Unmarshal(response, &value); err != nil {
		return nil, nil, fmt.Errorf("Invalid compaction reply JSON: %w", err)
	}
	return json.RawMessage(response), requestID, nil
}

func postCompaction(model *Model, url string, headers []Header, body any, options StreamOptions) ([]byte, *string, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	if options.OnPayload != nil {
		if changed := options.OnPayload(encoded, model); changed != nil {
			encoded = *changed
		}
	}
	ctx := options.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	if options.TimeoutMS != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*options.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(encoded)))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	for _, header := range headers {
		request.Header.Add(header[0], header[1])
	}
	if _, ok := request.Header["Accept"]; !ok {
		request.Header.Set("Accept", "application/json")
	}
	transport := NewHTTPClient().Transport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = false
	if transport.TLSClientConfig != nil {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	client := &http.Client{Transport: transport}
	response, err := client.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	requestID := response.Header.Get("request-id")
	if requestID == "" {
		requestID = response.Header.Get("x-request-id")
	}
	var requestIDPtr *string
	if requestID != "" {
		requestIDPtr = &requestID
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, requestIDPtr, err
	}
	if response.StatusCode >= http.StatusBadRequest {
		return nil, requestIDPtr, fmt.Errorf("HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(data)))
	}
	return data, requestIDPtr, nil
}
