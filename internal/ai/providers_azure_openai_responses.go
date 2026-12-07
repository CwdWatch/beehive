package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	shared "github.com/csmoke66/beehive/internal/types"
)

const APIAzureOpenAIResponses = "azure-openai-responses"

func ParseDeploymentNameMap(value string) map[string]string {
	m := map[string]string{}
	for _, entry := range strings.Split(value, ",") {
		p := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(p) != 2 || strings.TrimSpace(p[0]) == "" || strings.TrimSpace(p[1]) == "" {
			continue
		}
		m[strings.TrimSpace(p[0])] = strings.TrimSpace(p[1])
	}
	return m
}
func ResolveDeploymentName(modelID string, explicit *string) string {
	if explicit != nil {
		return *explicit
	}
	if deployment, ok := ParseDeploymentNameMap(os.Getenv("AZURE_OPENAI_DEPLOYMENT_NAME_MAP"))[modelID]; ok {
		return deployment
	}
	return modelID
}
func NormalizeAzureBaseURL(baseURL string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("Invalid Azure OpenAI base URL: %s", baseURL)
	}
	host := u.Hostname()
	path := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(host, ".openai.azure.com") || strings.HasSuffix(host, ".cognitiveservices.azure.com") {
		if path == "" || path == "/openai" {
			u.Path = "/openai/v1"
			u.RawQuery = ""
			return strings.TrimRight(u.String(), "/"), nil
		}
	}
	return trimmed, nil
}
func BuildDefaultAzureBaseURL(resource string) string {
	return "https://" + resource + ".openai.azure.com/openai/v1"
}
func ResolveAzureResponsesURL(modelBaseURL, baseURL, resourceName, apiVersion string) (string, error) {
	if apiVersion == "" {
		apiVersion = os.Getenv("AZURE_OPENAI_API_VERSION")
	}
	if apiVersion == "" {
		apiVersion = "v1"
	}
	if baseURL == "" {
		baseURL = os.Getenv("AZURE_OPENAI_BASE_URL")
	}
	if resourceName == "" {
		resourceName = os.Getenv("AZURE_OPENAI_RESOURCE_NAME")
	}
	if baseURL == "" && resourceName != "" {
		baseURL = BuildDefaultAzureBaseURL(resourceName)
	}
	if baseURL == "" {
		baseURL = modelBaseURL
	}
	if baseURL == "" {
		return "", fmt.Errorf("Azure OpenAI base URL is required. Set AZURE_OPENAI_BASE_URL or AZURE_OPENAI_RESOURCE_NAME, or pass azureBaseUrl, azureResourceName, or model.baseUrl.")
	}
	normalized, err := NormalizeAzureBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(normalized, "/") + "/responses?api-version=" + apiVersion, nil
}

func BuildAzureResponsesParams(deployment string, input []any, options map[string]any) map[string]any {
	params := map[string]any{"model": deployment, "input": input, "stream": true, "store": false}
	if retention, ok := options["cache_retention"].(string); !ok || retention != "none" {
		if key, ok := options["session_id"].(string); ok {
			params["prompt_cache_key"] = key
		}
	}
	if value, ok := options["max_tokens"]; ok {
		params["max_output_tokens"] = value
	}
	for _, key := range []string{"temperature", "tools", "reasoning", "service_tier", "include"} {
		if value, ok := options[key]; ok {
			params[key] = value
		}
	}
	return params
}

// AzureOpenAIResponsesOptions carries provider-specific deployment and Responses settings.
type AzureOpenAIResponsesOptions struct {
	Base                                                                  StreamOptions
	ReasoningEffort                                                       *ModelThinkingLevel
	ReasoningSummary                                                      *ReasoningSummary
	AzureAPIVersion, AzureResourceName, AzureBaseURL, AzureDeploymentName *string
}

func AzureOpenAIResponsesOptionsFromBase(base StreamOptions) AzureOpenAIResponsesOptions {
	return AzureOpenAIResponsesOptions{Base: base}
}

type AzureOpenAIResponsesProvider struct{}

func (AzureOpenAIResponsesProvider) API() string { return APIAzureOpenAIResponses }
func (p AzureOpenAIResponsesProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	return p.stream(model, input, options, nil)
}
func (p AzureOpenAIResponsesProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	if options == nil {
		return p.stream(model, input, nil, nil)
	}
	var reasoning *ModelThinkingLevel
	if options.Reasoning != nil {
		level := ClampThinkingLevel(&model, *options.Reasoning)
		if level != ThinkingLevelOff {
			reasoning = &level
		}
	}
	return p.stream(model, input, &options.Base, reasoning)
}
func (p AzureOpenAIResponsesProvider) stream(model Model, input Context, options *StreamOptions, reasoning *ModelThinkingLevel) *AssistantMessageEventStream {
	writer, reader := CreateAssistantMessageEventStream()
	opts := StreamOptions{}
	if options != nil {
		opts = *options
	}
	go runAzureResponses(model, input, opts, reasoning, writer)
	return reader
}
func runAzureResponses(model Model, input Context, options StreamOptions, reasoning *ModelThinkingLevel, writer *AssistantMessageEventWriter) {
	ctx := options.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	if options.TimeoutMS != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*options.TimeoutMS)*time.Millisecond)
		defer cancel()
	}
	apiKey := GetEnvAPIKey(model.Provider)
	if options.APIKey != nil && *options.APIKey != "" {
		apiKey = *options.APIKey
	}
	if apiKey == "" {
		emitAzureFailure(writer, model, "No API key for provider: "+model.Provider)
		return
	}
	metadata := map[string]any{}
	for key, raw := range options.Metadata {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			metadata[key] = v
		}
	}
	readString := func(key string) *string {
		v, ok := metadata[key].(string)
		if !ok || v == "" {
			return nil
		}
		return &v
	}
	azure := AzureOpenAIResponsesOptions{Base: options, AzureAPIVersion: readString("azureApiVersion"), AzureResourceName: readString("azureResourceName"), AzureBaseURL: readString("azureBaseUrl"), AzureDeploymentName: readString("azureDeploymentName")}
	effort := reasoning
	if effort == nil {
		if v := readString("reasoningEffort"); v != nil {
			x := ModelThinkingLevel(*v)
			effort = &x
		}
	}
	deployment := ResolveDeploymentName(model.ID, azure.AzureDeploymentName)
	url, err := ResolveAzureResponsesURLForModel(model, azure)
	if err != nil {
		emitAzureFailure(writer, model, err.Error())
		return
	}
	messages := ConvertResponsesMessagesForModel(model, input, []string{"openai", "openai-codex", "opencode", "azure-openai-responses"}, true)
	paramsOptions := azureParamsOptions(azure, effort, &model)
	if len(input.Tools) > 0 {
		paramsOptions["tools"] = ConvertResponsesTools(input.Tools)
	}
	params := BuildAzureResponsesParams(deployment, messages, paramsOptions)
	body, err := json.Marshal(params)
	if err != nil {
		emitAzureFailure(writer, model, err.Error())
		return
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		emitAzureFailure(writer, model, err.Error())
		return
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "text/event-stream")
	for k, v := range model.Headers {
		request.Header.Set(k, v)
	}
	for k, v := range options.Headers {
		request.Header.Set(k, v)
	}
	request.Header.Set("api-key", apiKey)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		emitAzureFailure(writer, model, err.Error())
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		emitAzureFailure(writer, model, fmt.Sprintf("%d %s", response.StatusCode, string(raw)))
		return
	}
	scan := bufio.NewScanner(response.Body)
	scan.Buffer(make([]byte, 4096), 2*1024*1024)
	var data strings.Builder
	message := InitialAssistantMessage(APIAzureOpenAIResponses, model.Provider, model.ID)
	processor := NewResponsesStreamProcessor(model, writer)
	processor.output = &message
	processor.Start()
	var accumulated strings.Builder
	for {
		scanned := scan.Scan()
		if !scanned && data.Len() == 0 {
			break
		}
		line := ""
		if scanned {
			line = scan.Text()
		}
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
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if !json.Valid([]byte(raw)) || decoder.Decode(&event) != nil {
			continue
		}
		kind, _ := event["type"].(string)
		if kind == "response.created" {
			if resp, ok := event["response"].(map[string]any); ok {
				if id, ok := resp["id"].(string); ok {
					message.ResponseID = &id
				}
			}
		} else if kind != "response.completed" && kind != "response.done" && kind != "response.incomplete" && kind != "response.failed" && kind != "error" {
			if err := processor.HandleEvent(event); err != nil {
				emitAzureFailure(writer, model, err.Error())
				return
			}
		}
		if kind == "response.output_text.delta" && len(processor.state.Content) == 0 {
			delta, _ := event["delta"].(string)
			if delta != "" {
				accumulated.Reset()
				if len(message.Content) > 0 && message.Content[0].Text != nil {
					accumulated.WriteString(message.Content[0].Text.Text)
				}
				accumulated.WriteString(delta)
				message.Content = []shared.AssistantContentBlock{{Type: "text", Text: &shared.TextContent{Text: accumulated.String()}}}
				emitAzureTextDelta(writer, message, delta)
			}
		}
		if kind == "response.failed" || kind == "error" {
			emitAzureFailure(writer, model, responsesFailureMessage(event))
			return
		}
		if kind == "response.completed" || kind == "response.done" || kind == "response.incomplete" {
			if resp, ok := event["response"].(map[string]any); ok {
				if id, ok := resp["id"].(string); ok {
					message.ResponseID = &id
				}
				if usage, ok := resp["usage"].(map[string]any); ok {
					processor := ResponsesStreamProcessor{model: model, output: &message}
					processor.applyUsage(usage)
				}
				if accumulated.Len() == 0 && len(message.Content) == 0 {
					if text := codexResponseText(resp); text != "" {
						accumulated.WriteString(text)
						message.Content = []shared.AssistantContentBlock{{Type: "text", Text: &shared.TextContent{Text: text}}}
					}
				}
				status, _ := resp["status"].(string)
				if status == "incomplete" {
					message.StopReason = shared.StopReasonLength
				}
				if status == "failed" {
					emitAzureFailure(writer, model, responsesFailureMessage(map[string]any{"response": resp}))
					return
				}
			}
			if kind == "response.incomplete" {
				message.StopReason = shared.StopReasonLength
			}
			if message.StopReason == shared.StopReasonStop {
				for _, block := range message.Content {
					if block.ToolCall != nil {
						message.StopReason = shared.StopReasonToolUse
						break
					}
				}
			}
			break
		}
	}
	if err := scan.Err(); err != nil {
		emitAzureFailure(writer, model, err.Error())
		return
	}
	emitAzureDone(writer, message)
}
func azureParamsOptions(options AzureOpenAIResponsesOptions, effort *ModelThinkingLevel, model *Model) map[string]any {
	out := map[string]any{}
	if options.Base.SessionID != nil {
		out["session_id"] = *options.Base.SessionID
	}
	if options.Base.CacheRetention != nil {
		out["cache_retention"] = string(*options.Base.CacheRetention)
	}
	if options.Base.MaxTokens != nil {
		out["max_tokens"] = *options.Base.MaxTokens
	}
	if options.Base.Temperature != nil {
		out["temperature"] = *options.Base.Temperature
	}
	if SupportsThinking(model) {
		if effort != nil {
			e := string(*effort)
			if mapped := model.ThinkingLevelMap[*effort]; mapped != nil {
				e = *mapped
			}
			summary := "auto"
			if raw, ok := options.Base.Metadata["reasoningSummary"]; ok {
				var value string
				if json.Unmarshal(raw, &value) == nil && (value == "auto" || value == "detailed" || value == "concise") {
					summary = value
				}
			}
			out["reasoning"] = map[string]any{"effort": e, "summary": summary}
			out["include"] = []string{"reasoning.encrypted_content"}
		} else {
			mapped, exists := model.ThinkingLevelMap[shared.ThinkingLevelOff]
			if !exists || mapped != nil {
				off := "none"
				if mapped != nil {
					off = *mapped
				}
				out["reasoning"] = map[string]any{"effort": off}
			}
		}
	}
	return out
}
func emitAzureFailure(writer *AssistantMessageEventWriter, model Model, message string) {
	msg := InitialAssistantMessage(APIAzureOpenAIResponses, model.Provider, model.ID)
	msg.StopReason = shared.StopReasonError
	msg.ErrorMessage = &message
	raw, _ := json.Marshal(map[string]any{"type": "error", "reason": "error", "error": msg})
	writer.Push(shared.AssistantMessageEvent{Type: "error", Raw: raw})
	writer.End(&msg)
}
func emitAzureTextDelta(writer *AssistantMessageEventWriter, message shared.AssistantMessage, delta string) {
	raw, _ := json.Marshal(map[string]any{"type": "text_delta", "delta": delta, "contentIndex": 0, "partial": message})
	writer.Push(shared.AssistantMessageEvent{Type: "text_delta", Raw: raw})
}
func emitAzureDone(writer *AssistantMessageEventWriter, message shared.AssistantMessage) {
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
func ResolveAzureResponsesURLForModel(model Model, options AzureOpenAIResponsesOptions) (string, error) {
	return ResolveAzureResponsesURL(model.BaseURL, stringValue(options.AzureBaseURL), stringValue(options.AzureResourceName), stringValue(options.AzureAPIVersion))
}
func stringValue(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
