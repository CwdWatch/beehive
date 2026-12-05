package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

var bedrockTransportOwnedHeaders = []string{"authorization", "host", "x-amz-date", "x-amz-security-token", "content-type", "accept"}

func (e BedrockHTTPError) Error() string { return e.Message }

func bedrockForceHTTP1() bool { return os.Getenv("AWS_BEDROCK_FORCE_HTTP1") == "1" }
func bedrockProxyConfigured() bool {
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if os.Getenv(key) != "" {
			return true
		}
	}
	return false
}
func encodeBedrockModelID(modelID string) string {
	var out strings.Builder
	for _, b := range []byte(modelID) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_' || b == '.' || b == '~' {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}

func bedrockCallerHeaders(options *BedrockOptions) [][2]string {
	if options == nil {
		return nil
	}
	headers := make([][2]string, 0, len(options.Base.Headers))
	for name, value := range options.Base.Headers {
		owned := false
		for _, reserved := range bedrockTransportOwnedHeaders {
			if strings.EqualFold(name, reserved) {
				owned = true
				break
			}
		}
		if !owned {
			headers = append(headers, [2]string{strings.ToLower(name), value})
		}
	}
	sort.Slice(headers, func(i, j int) bool {
		if headers[i][0] != headers[j][0] {
			return headers[i][0] < headers[j][0]
		}
		return headers[i][1] < headers[j][1]
	})
	dedup := headers[:0]
	for _, h := range headers {
		if len(dedup) == 0 || dedup[len(dedup)-1][0] != h[0] {
			dedup = append(dedup, h)
		}
	}
	return dedup
}
func bedrockExtraSignedHeaders(options *BedrockOptions) [][2]string {
	if options == nil {
		return nil
	}
	var headers [][2]string
	if len(options.RequestMetadata) > 0 {
		payload, _ := json.Marshal(options.RequestMetadata)
		headers = append(headers, [2]string{"x-amzn-bedrock-request-metadata", string(payload)})
	}
	headers = append(headers, bedrockCallerHeaders(options)...)
	return headers
}
func resolveBedrockCacheRetention(retention *CacheRetention) CacheRetention {
	if retention != nil {
		return *retention
	}
	if os.Getenv("BEEHIVE_CACHE_RETENTION") == "long" {
		return CacheRetentionLong
	}
	return CacheRetentionShort
}
func isGovCloudBedrockTarget(model *Model, options *BedrockOptions) bool {
	if options != nil && options.Region != nil && strings.HasPrefix(strings.ToLower(*options.Region), "us-gov-") {
		return true
	}
	id := strings.ToLower(model.ID)
	return strings.HasPrefix(id, "us-gov.") || strings.HasPrefix(id, "arn:aws-us-gov:")
}
func buildAdditionalBedrockModelRequestFields(model *Model, options *BedrockOptions) map[string]any {
	if options == nil || options.Reasoning == nil || !model.Reasoning {
		return nil
	}
	reasoning := *options.Reasoning
	if reasoning == ThinkingLevelOff {
		for _, candidate := range bedrockModelMatchCandidates(model.ID, &model.Name) {
			if isAnthropicClaudeBedrockModel(model) && strings.Contains(candidate, "haiku-5") {
				return map[string]any{"thinking": map[string]any{"type": "disabled"}}
			}
		}
		return nil
	}
	if !isAnthropicClaudeBedrockModel(model) {
		return nil
	}
	display := "summarized"
	if options.ThinkingDisplay != nil {
		display = options.ThinkingDisplay.String()
	}
	if isGovCloudBedrockTarget(model, options) {
		display = ""
	}
	if supportsBedrockAdaptiveThinking(model.ID, &model.Name) {
		thinking := map[string]any{"type": "adaptive"}
		if display != "" {
			thinking["display"] = display
		}
		return map[string]any{"thinking": thinking, "output_config": map[string]any{"effort": mapBedrockThinkingLevelToEffort(model, reasoning)}}
	}
	clamped := ClampReasoning(reasoning)
	var custom *uint64
	if options.ThinkingBudgets != nil {
		switch clamped {
		case ThinkingLevelMinimal:
			custom = options.ThinkingBudgets.Minimal
		case ThinkingLevelLow:
			custom = options.ThinkingBudgets.Low
		case ThinkingLevelMedium:
			custom = options.ThinkingBudgets.Medium
		default:
			custom = options.ThinkingBudgets.High
		}
	}
	budget := any(nil)
	if custom != nil {
		budget = *custom
	} else {
		switch reasoning {
		case ThinkingLevelMinimal:
			budget = uint64(1024)
		case ThinkingLevelLow:
			budget = uint64(2048)
		case ThinkingLevelMedium:
			budget = uint64(8192)
		case ThinkingLevelHigh, ThinkingLevelXhigh, ThinkingLevelMax:
			budget = uint64(16384)
		}
	}
	thinking := map[string]any{"type": "enabled", "budget_tokens": budget}
	if display != "" {
		thinking["display"] = display
	}
	result := map[string]any{"thinking": thinking}
	interleaved := true
	if options.InterleavedThinking != nil {
		interleaved = *options.InterleavedThinking
	}
	if interleaved {
		result["anthropic_beta"] = []string{"interleaved-thinking-2025-05-14"}
	}
	return result
}

func buildBedrockParams(model *Model, input *Context, options *BedrockOptions) map[string]any {
	var opts BedrockOptions
	if options != nil {
		opts = *options
	}
	cache := resolveBedrockCacheRetention(opts.Base.CacheRetention)
	body := map[string]any{"modelId": model.ID, "messages": convertBedrockMessages(input, model, cache)}
	if system := buildBedrockSystemPrompt(input.SystemPrompt, model, cache); len(system) > 0 {
		body["system"] = system
	}
	inference := map[string]any{}
	if opts.Base.MaxTokens != nil {
		inference["maxTokens"] = *opts.Base.MaxTokens
	}
	if opts.Base.Temperature != nil && !supportsBedrockAlwaysOnAdaptiveThinking(model.ID, &model.Name) {
		inference["temperature"] = *opts.Base.Temperature
	}
	if len(inference) > 0 {
		body["inferenceConfig"] = inference
	}
	if tools := convertBedrockToolConfig(input.Tools, opts.ToolChoice); tools != nil {
		body["toolConfig"] = tools
	}
	if extra := buildAdditionalBedrockModelRequestFields(model, &opts); extra != nil {
		body["additionalModelRequestFields"] = extra
	}
	if len(opts.RequestMetadata) > 0 {
		body["requestMetadata"] = opts.RequestMetadata
	}
	return body
}

func bedrockHeaderMap(values [][2]string) http.Header {
	headers := make(http.Header, len(values))
	for _, item := range values {
		headers.Set(item[0], item[1])
	}
	return headers
}
func bedrockResponseHeaders(header http.Header) map[string]string {
	result := make(map[string]string, len(header))
	for name, values := range header {
		result[strings.ToLower(name)] = strings.Join(values, ",")
	}
	return result
}
func bedrockHTTPClient(forceHTTP2 bool) *http.Client {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: forceHTTP2}
	return &http.Client{Transport: transport}
}

func streamBedrock(model *Model, input *Context, options *BedrockOptions) *AssistantMessageEventStream {
	writer, stream := NewAssistantMessageEventStream()
	var contextValue Context
	if input != nil {
		contextValue = *input
	}
	var opts BedrockOptions
	if options != nil {
		opts = *options
	}
	go func() {
		output := InitialAssistantMessage(APIBedrockConverseStream, model.Provider, model.ID)
		if err := runBedrockStream(model, &contextValue, &opts, &output, writer); err != nil {
			output.StopReason = types.StopReasonError
			if opts.Base.Signal != nil && opts.Base.Signal.Err() != nil {
				output.StopReason = types.StopReasonAborted
			}
			if output.StopReason == types.StopReasonAborted {
				output.ErrorMessage = stringPointer("Request aborted")
			} else {
				output.ErrorMessage = stringPointer(err.Error())
			}
			bedrockEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
			return
		}
		bedrockEvent(writer, "done", map[string]any{"reason": DoneReason(output.StopReason), "message": output})
		writer.End(nil)
	}()
	return stream
}

func runBedrockStream(model *Model, input *Context, options *BedrockOptions, output *AssistantMessage, writer *AssistantMessageEventWriter) error {
	if model == nil || input == nil {
		return fmt.Errorf("Bedrock model and context are required")
	}
	var opts BedrockOptions
	if options != nil {
		opts = *options
	}
	ctx := opts.Base.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	cancel := func() {}
	if opts.Base.TimeoutMS != nil && *opts.Base.TimeoutMS > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*opts.Base.TimeoutMS)*time.Millisecond)
	}
	defer cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	payload, err := json.Marshal(buildBedrockParams(model, input, &opts))
	if err != nil {
		return err
	}
	if opts.Base.OnPayload != nil {
		if patched := opts.Base.OnPayload(json.RawMessage(payload), model); patched != nil {
			payload = *patched
		}
	}
	home, _ := os.UserHomeDir()
	endpoint, region := ResolveBedrockEndpoint(model.BaseURL, opts.Region, os.LookupEnv, home)
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Hostname() == "" {
		return fmt.Errorf("Invalid Bedrock endpoint: %s", endpoint)
	}
	host := parsed.Hostname()
	path := "/model/" + encodeBedrockModelID(model.ID) + "/converse-stream"
	fullURL := strings.TrimRight(endpoint, "/") + path
	headers := [][2]string{{"content-type", "application/json"}, {"accept", "application/json"}}
	extras := bedrockExtraSignedHeaders(&opts)
	bearer := opts.BearerToken
	if bearer == nil {
		if value := os.Getenv("AWS_BEARER_TOKEN_BEDROCK"); value != "" {
			bearer = &value
		}
	}
	useBearer := bearer != nil && *bearer != "" && os.Getenv("AWS_BEDROCK_SKIP_AUTH") != "1"
	if useBearer {
		headers = append(headers, [2]string{"authorization", "Bearer " + *bearer})
		headers = append(headers, extras...)
	} else {
		profile := ""
		if opts.Profile != nil {
			profile = *opts.Profile
		}
		credentials, credentialErr := ResolveBedrockCredentialsContext(ctx, profile, os.LookupEnv, home)
		if credentialErr != nil {
			return fmt.Errorf("No AWS credentials available for Bedrock: %w", credentialErr)
		}
		signed := make([][2]string, len(extras))
		copy(signed, extras)
		sigDate, authorization, session := SigV4Headers(SigV4Params{Method: http.MethodPost, Path: path, Host: host, Region: region, Service: "bedrock", Body: payload, ExtraSignedHeaders: signed}, *credentials)
		headers = append(headers, [2]string{"x-amz-date", sigDate}, [2]string{"authorization", authorization})
		if session != nil {
			headers = append(headers, [2]string{"x-amz-security-token", *session})
		}
		headers = append(headers, extras...)
	}
	transport := selectBedrockTransport(parsed.Scheme, bedrockForceHTTP1(), bedrockProxyConfigured())
	var status int
	var responseHeaders map[string]string
	var requestID *string
	var nextBytes func() ([]byte, error)
	var readAllText func() (string, error)
	var closeResponse func()
	switch transport {
	case BedrockH2Cleartext:
		response, sendErr := sendBedrockH2(H2RequestOptions{URL: fullURL, Headers: headers, Body: payload, Signal: ctx})
		if sendErr != nil {
			return sendErr
		}
		status = response.Status
		responseHeaders = response.Headers
		nextBytes = response.NextBytes
		readAllText = response.ReadAllText
		closeResponse = func() { _ = response.Close() }
	case BedrockHTTP1Handler, BedrockH2TLSALPN:
		forceHTTP2 := transport == BedrockH2TLSALPN
		client := bedrockHTTPClient(forceHTTP2)
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, fullURL, bytes.NewReader(payload))
		if requestErr != nil {
			return requestErr
		}
		request.Header = bedrockHeaderMap(headers)
		response, sendErr := client.Do(request)
		if sendErr != nil {
			client.CloseIdleConnections()
			return sendErr
		}
		status = response.StatusCode
		responseHeaders = bedrockResponseHeaders(response.Header)
		nextBytes = func() ([]byte, error) {
			buffer := make([]byte, 32*1024)
			n, readErr := response.Body.Read(buffer)
			if n > 0 {
				return buffer[:n], nil
			}
			if errors.Is(readErr, io.EOF) {
				return nil, nil
			}
			return nil, readErr
		}
		readAllText = func() (string, error) { body, readErr := io.ReadAll(response.Body); return string(body), readErr }
		closeResponse = func() { _ = response.Body.Close(); client.CloseIdleConnections() }
	default:
		return fmt.Errorf("unsupported Bedrock transport %q", transport)
	}
	defer closeResponse()
	if value := responseHeaders["x-amzn-requestid"]; value != "" {
		requestID = &value
	} else if value := responseHeaders["x-amzn-request-id"]; value != "" {
		requestID = &value
	}
	if opts.Base.OnResponse != nil {
		opts.Base.OnResponse(types.ProviderResponse{Status: uint16(status), Headers: responseHeaders}, model)
	}
	if status >= 400 {
		body, _ := readAllText()
		return bedrockHTTPError(status, body, responseHeaders)
	}
	state := NewBedrockStreamState()
	decoder := NewEventStreamDecoder()
	for {
		chunk, readErr := nextBytes()
		if readErr != nil {
			state.settlePartialToolCalls(output)
			return readErr
		}
		if len(chunk) == 0 {
			break
		}
		for _, message := range decoder.Push(chunk) {
			if eventErr := HandleBedrockEvent(message, *model, output, writer, state, requestID); eventErr != nil {
				state.settlePartialToolCalls(output)
				return eventErr
			}
		}
	}
	if ctx.Err() != nil {
		state.settlePartialToolCalls(output)
		return ctx.Err()
	}
	if output.StopReason == types.StopReasonAborted || output.StopReason == types.StopReasonError {
		state.settlePartialToolCalls(output)
		reason := ""
		if output.StopReasonRaw != nil {
			reason = *output.StopReasonRaw
		}
		if requestID != nil {
			return fmt.Errorf("Bedrock stream stopped with reason %q (request id %s)", reason, *requestID)
		}
		return fmt.Errorf("Bedrock stream stopped with reason %q", reason)
	}
	return nil
}

func streamSimpleBedrock(model *Model, input *Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	base := buildBaseOptions(*model, options, nil)
	var reasoning *ModelThinkingLevel
	var budgets *ThinkingBudgets
	if options != nil {
		reasoning = options.Reasoning
		budgets = options.ThinkingBudgets
	}
	if reasoning == nil || *reasoning == ThinkingLevelOff {
		off := ThinkingLevelOff
		return streamBedrock(model, input, &BedrockOptions{Base: base, Reasoning: &off})
	}
	if isAnthropicClaudeBedrockModel(model) {
		if supportsBedrockAdaptiveThinking(model.ID, &model.Name) {
			return streamBedrock(model, input, &BedrockOptions{Base: base, Reasoning: reasoning, ThinkingBudgets: budgets})
		}
		adjusted, budget, err := adjustMaxTokensForThinking(base.MaxTokens, model.MaxTokens, *reasoning, budgets)
		if err != nil {
			return FailedAssistantMessageEventStream(model.Api, model, err.Error())
		}
		clamped := ClampReasoning(*reasoning)
		if budgets == nil {
			budgets = &ThinkingBudgets{}
		} else {
			copy := *budgets
			budgets = &copy
		}
		value := budget
		switch clamped {
		case ThinkingLevelMinimal:
			budgets.Minimal = &value
		case ThinkingLevelLow:
			budgets.Low = &value
		case ThinkingLevelMedium:
			budgets.Medium = &value
		default:
			budgets.High = &value
		}
		base.MaxTokens = &adjusted
		return streamBedrock(model, input, &BedrockOptions{Base: base, Reasoning: reasoning, ThinkingBudgets: budgets})
	}
	return streamBedrock(model, input, &BedrockOptions{Base: base, Reasoning: reasoning, ThinkingBudgets: budgets})
}

type BedrockConverseStreamProvider struct{}

func (BedrockConverseStreamProvider) API() string { return APIBedrockConverseStream }
func (BedrockConverseStreamProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	var opts *BedrockOptions
	if options != nil {
		value := BedrockOptionsFromBase(*options)
		opts = &value
	}
	return streamBedrock(&model, &input, opts)
}
func (BedrockConverseStreamProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	return streamSimpleBedrock(&model, &input, options)
}
