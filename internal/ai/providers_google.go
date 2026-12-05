package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type GoogleThinking struct {
	Enabled      bool
	BudgetTokens *int64
	Level        *GoogleThinkingLevel
}
type GoogleToolChoice uint8

const (
	GoogleToolChoiceAuto GoogleToolChoice = iota
	GoogleToolChoiceNone
	GoogleToolChoiceAny
)

func (c GoogleToolChoice) String() string {
	switch c {
	case GoogleToolChoiceAuto:
		return "auto"
	case GoogleToolChoiceNone:
		return "none"
	case GoogleToolChoiceAny:
		return "any"
	}
	return ""
}

type GoogleOptions struct {
	Base       StreamOptions
	ToolChoice *GoogleToolChoice
	Thinking   *GoogleThinking
}

func GoogleOptionsFromBase(base StreamOptions) GoogleOptions { return GoogleOptions{Base: base} }

func buildGenerateContentParams(model Model, input Context, base StreamOptions, thinking *GoogleThinking, choice *GoogleToolChoice) map[string]any {
	contents := convertGoogleMessages(&model, &input)
	generation := map[string]any{}
	if base.Temperature != nil {
		generation["temperature"] = *base.Temperature
	}
	if base.MaxTokens != nil {
		generation["maxOutputTokens"] = *base.MaxTokens
	}
	if thinking != nil {
		if thinking.Enabled && model.Reasoning {
			config := map[string]any{"includeThoughts": true}
			if thinking.Level != nil {
				config["thinkingLevel"] = thinking.Level.String()
			} else if thinking.BudgetTokens != nil {
				config["thinkingBudget"] = *thinking.BudgetTokens
			}
			generation["thinkingConfig"] = config
		} else if model.Reasoning && !thinking.Enabled {
			generation["thinkingConfig"] = GetDisabledGoogleThinkingConfig(&model)
		}
	}
	body := map[string]any{"contents": contents}
	if len(generation) > 0 {
		body["generationConfig"] = generation
	}
	if input.SystemPrompt != nil {
		body["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": SanitizeSurrogates(*input.SystemPrompt)}}}
	}
	if len(input.Tools) > 0 {
		if tools := convertGoogleTools(input.Tools, false); len(tools) > 0 {
			body["tools"] = tools
		}
		if choice != nil {
			body["toolConfig"] = map[string]any{"functionCallingConfig": map[string]any{"mode": mapGoogleToolChoice(choice.String())}}
		}
	}
	return body
}

func buildGoogleParams(model Model, input Context, options GoogleOptions) map[string]any {
	return buildGenerateContentParams(model, input, options.Base, options.Thinking, options.ToolChoice)
}

func streamGoogle(model Model, input Context, options *GoogleOptions) *AssistantMessageEventStream {
	writer, reader := NewAssistantMessageEventStream()
	go func() {
		output := InitialAssistantMessage(model.Api, model.Provider, model.ID)
		base := StreamOptions{}
		var opts GoogleOptions
		if options != nil {
			opts = *options
			base = opts.Base
		}
		fail := func(err error) {
			if base.Signal != nil && base.Signal.Err() != nil {
				output.StopReason = types.StopReasonAborted
			} else {
				output.StopReason = types.StopReasonError
			}
			if err != nil {
				output.ErrorMessage = stringPointer(err.Error())
			}
			googleStreamEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
		}
		ctx := base.Signal
		if ctx == nil {
			ctx = context.Background()
		}
		cancel := func() {}
		if base.TimeoutMS != nil && *base.TimeoutMS > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(*base.TimeoutMS)*time.Millisecond)
		}
		defer cancel()
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		params := buildGoogleParams(model, input, opts)
		payload, err := json.Marshal(params)
		if err != nil {
			fail(err)
			return
		}
		if base.OnPayload != nil {
			if patched := base.OnPayload(payload, &model); patched != nil {
				payload = *patched
			}
		}
		apiKey := base.APIKey
		if apiKey == nil {
			if value := GetEnvAPIKey(model.Provider); value != "" {
				apiKey = &value
			}
		}
		baseURL := strings.TrimRight(model.BaseURL, "/")
		version := ""
		if baseURL == "" {
			baseURL = "https://generativelanguage.googleapis.com"
			version = "/v1beta"
		}
		url := baseURL + version + "/models/" + model.ID + ":streamGenerateContent?alt=sse"
		headers := make([][2]string, 0, len(model.Headers)+len(base.Headers)+2)
		for name, value := range model.Headers {
			headers = append(headers, [2]string{name, value})
		}
		for name, value := range base.Headers {
			replaced := false
			for i := range headers {
				if strings.EqualFold(headers[i][0], name) {
					headers[i][1] = value
					replaced = true
					break
				}
			}
			if !replaced {
				headers = append(headers, [2]string{name, value})
			}
		}
		ApplyOpenCodeHeaders(&headers, model.Provider, base.SessionID)
		key := ""
		if apiKey != nil {
			key = *apiKey
		}
		headers = append(headers, [2]string{"x-goog-api-key", key})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			fail(err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		for _, header := range headers {
			req.Header.Set(header[0], header[1])
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			fail(err)
			return
		}
		defer response.Body.Close()
		if base.OnResponse != nil {
			responseHeaders := map[string]string{}
			for name, values := range response.Header {
				responseHeaders[name] = strings.Join(values, ",")
			}
			base.OnResponse(types.ProviderResponse{Status: uint16(response.StatusCode), Headers: responseHeaders}, &model)
		}
		if response.StatusCode >= 400 {
			body, _ := io.ReadAll(response.Body)
			fail(fmt.Errorf("Google API error (%d): %s", response.StatusCode, strings.TrimSpace(string(body))))
			return
		}
		googleStreamEvent(writer, "start", map[string]any{"partial": output})
		state := NewGoogleStreamState()
		decoder := NewSseDecoder()
		process := func(event ServerSentEvent) error {
			if strings.TrimSpace(event.Data) == "" {
				return nil
			}
			parsed, e := parseJSONWithRepair(event.Data)
			if e != nil {
				return fmt.Errorf("Could not parse Gemini SSE chunk: %w", e)
			}
			return state.HandleChunk(parsed, &model, &output, writer)
		}
		buffer := make([]byte, 4096)
		reader := bufio.NewReader(response.Body)
		for {
			n, readErr := reader.Read(buffer)
			if n > 0 {
				for _, event := range decoder.PushText(string(buffer[:n])) {
					if e := process(event); e != nil {
						fail(e)
						return
					}
				}
			}
			if readErr != nil {
				if readErr != io.EOF {
					fail(readErr)
					return
				}
				break
			}
		}
		for _, event := range decoder.Finish() {
			if e := process(event); e != nil {
				fail(e)
				return
			}
		}
		state.Finish(&output, writer)
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		if output.StopReason == types.StopReasonError || output.StopReason == types.StopReasonAborted {
			fail(fmt.Errorf("Google stream ended with stop reason %q", output.StopReason))
			return
		}
		googleStreamEvent(writer, "done", map[string]any{"reason": DoneReason(output.StopReason), "message": output})
		writer.End(nil)
	}()
	return reader
}

func StreamGoogle(model Model, input Context, options *GoogleOptions) *AssistantMessageEventStream {
	return streamGoogle(model, input, options)
}
func streamSimpleGoogle(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	var apiKey *string
	if options != nil {
		apiKey = options.Base.APIKey
	}
	if apiKey == nil {
		if value := GetEnvAPIKey(model.Provider); value != "" {
			apiKey = &value
		}
	}
	base := buildBaseOptions(model, options, apiKey)
	thinking := resolveSimpleGoogleThinking(&model, options)
	opts := GoogleOptions{Base: base, Thinking: &thinking}
	return streamGoogle(model, input, &opts)
}
func resolveSimpleGoogleThinking(model *Model, options *SimpleStreamOptions) GoogleThinking {
	var reasoning *types.ModelThinkingLevel
	if options != nil {
		reasoning = options.Reasoning
	}
	if reasoning == nil || *reasoning == types.ThinkingLevelOff {
		return GoogleThinking{}
	}
	effort := ClampThinkingLevel(model, *reasoning)
	if usesGoogleThinkingLevels(model.ID) {
		level := GetGoogleThinkingLevel(effort, model)
		return GoogleThinking{Enabled: true, Level: &level}
	}
	var budgets *ThinkingBudgets
	if options != nil {
		budgets = options.ThinkingBudgets
	}
	budget := GetGoogleThinkingBudget(model.ID, GetGoogleBudgetThinkingLevel(effort), budgets)
	return GoogleThinking{Enabled: true, BudgetTokens: &budget}
}

type GoogleGenerativeAIProvider struct{}

func (GoogleGenerativeAIProvider) API() string { return APIGoogleGenerativeAI }
func (GoogleGenerativeAIProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	var opts *GoogleOptions
	if options != nil {
		value := GoogleOptionsFromBase(*options)
		opts = &value
	}
	return streamGoogle(model, input, opts)
}
func (GoogleGenerativeAIProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	return streamSimpleGoogle(model, input, options)
}
