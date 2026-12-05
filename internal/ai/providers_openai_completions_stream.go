package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

type CompletionToolCall struct{ ID, Type, Name, Arguments string }
type OpenAICompletionStreamState struct {
	Text, Thinking                         string
	Tools                                  map[int]*CompletionToolCall
	ContentOrder                           []string
	FinishReason                           string
	SawFinishReason, SawDoneMarker         bool
	Usage                                  map[string]any
	ResponseID, ResponseModel, ServiceTier string
	ReasoningDetails                       map[uint64]map[string]any
	NextReasoningDetailIndex               uint64
}

func NewOpenAICompletionStreamState() *OpenAICompletionStreamState {
	return &OpenAICompletionStreamState{Tools: map[int]*CompletionToolCall{}, Usage: map[string]any{}}
}
func (s *OpenAICompletionStreamState) HandleChunk(raw json.RawMessage) ([]map[string]any, error) {
	var chunk map[string]any
	if err := json.Unmarshal(raw, &chunk); err != nil {
		return nil, fmt.Errorf("invalid OpenAI completion chunk: %w", err)
	}
	if id, ok := chunk["id"].(string); ok && s.ResponseID == "" {
		s.ResponseID = id
	}
	if model, ok := chunk["model"].(string); ok && model != "" && s.ResponseModel == "" {
		s.ResponseModel = model
	}
	if tier, ok := chunk["service_tier"].(string); ok {
		s.ServiceTier = tier
	}
	if usage, ok := chunk["usage"].(map[string]any); ok {
		s.Usage = usage
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return nil, nil
	}
	choice, _ := choices[0].(map[string]any)
	if _, ok := chunk["usage"].(map[string]any); !ok {
		if usage, ok := choice["usage"].(map[string]any); ok {
			s.Usage = usage
		}
	}
	delta, _ := choice["delta"].(map[string]any)
	out := []map[string]any{}
	if content, ok := delta["content"].(string); ok && content != "" {
		s.ContentOrder = append(s.ContentOrder, "text")
		s.Text += content
		out = append(out, map[string]any{"type": "text_delta", "text": content})
	}
	for _, field := range []string{"reasoning_content", "reasoning", "reasoning_text"} {
		if text, ok := delta[field].(string); ok && text != "" {
			s.ContentOrder = append(s.ContentOrder, "thinking")
			s.Thinking += text
			out = append(out, map[string]any{"type": "thinking_delta", "text": text})
			break
		}
	}
	if calls, ok := delta["tool_calls"].([]any); ok {
		for _, v := range calls {
			call, _ := v.(map[string]any)
			idx, _ := call["index"].(float64)
			index := int(idx)
			state := s.Tools[index]
			s.ContentOrder = append(s.ContentOrder, "tool_call")
			if state == nil {
				state = &CompletionToolCall{Type: "function"}
				s.Tools[index] = state
			}
			if id, ok := call["id"].(string); ok && state.ID == "" {
				state.ID = id
			}
			fn, _ := call["function"].(map[string]any)
			if name, ok := fn["name"].(string); ok && state.Name == "" {
				state.Name = name
			}
			if args, ok := fn["arguments"].(string); ok {
				state.Arguments += args
			}
			out = append(out, map[string]any{"type": "tool_call_delta", "index": index, "id": state.ID, "name": state.Name, "arguments": state.Arguments})
		}
	}
	if reason, ok := choice["finish_reason"].(string); ok {
		s.FinishReason = reason
		s.SawFinishReason = true
		stop, errMessage := MapCompletionsStopReason(reason)
		out = append(out, map[string]any{"type": "finish", "reason": string(stop), "rawReason": reason, "error": errMessage})
	}
	return out, nil
}
func (s *OpenAICompletionStreamState) MarkDone()     { s.SawDoneMarker = true }
func (s *OpenAICompletionStreamState) Dropped() bool { return !s.SawFinishReason && !s.SawDoneMarker }
func (s *OpenAICompletionStreamState) ToolCalls() []CompletionToolCall {
	indices := make([]int, 0, len(s.Tools))
	for index := range s.Tools {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	out := make([]CompletionToolCall, 0, len(indices))
	for _, index := range indices {
		if call := s.Tools[index]; call != nil {
			copy := *call
			copy.Arguments = strings.TrimSpace(copy.Arguments)
			out = append(out, copy)
		}
	}
	return out
}

// HandleSSE consumes one decoded server-sent event. It recognizes the protocol
// terminal marker and delegates JSON chunks to HandleChunk; comments and
// malformed partial frames do not produce deltas.
func (s *OpenAICompletionStreamState) HandleSSE(event ServerSentEvent) ([]map[string]any, error) {
	if strings.TrimSpace(event.Data) == "[DONE]" {
		s.MarkDone()
		return nil, nil
	}
	data := strings.TrimSpace(event.Data)
	if data == "" || !json.Valid([]byte(data)) {
		return nil, nil
	}
	return s.HandleChunk(json.RawMessage(data))
}

func emitOpenAICompletionStreamEvent(writer *AssistantMessageEventWriter, event string, fields map[string]any) {
	fields["type"] = event
	raw, err := json.Marshal(fields)
	if err == nil {
		writer.Push(types.AssistantMessageEvent{Type: event, Raw: raw})
	}
}

// StreamOpenAICompletions performs the Chat Completions request and translates
// SSE chunks into assistant-message events while retaining a partial response
// for provider retry and failure diagnostics.
func StreamOpenAICompletions(model *Model, ctxInput *Context, options *OpenAICompletionOptions) *AssistantMessageEventStream {
	if model == nil {
		return MissingAPIKeyEventStream(APIOpenAICompletions, nil)
	}
	opt := OpenAICompletionOptions{}
	if options != nil {
		opt = *options
	}
	apiKey := opt.Base.APIKey
	if apiKey == nil || *apiKey == "" {
		key := GetEnvAPIKey(model.Provider)
		if key != "" {
			apiKey = &key
		}
	}
	if apiKey == nil || *apiKey == "" {
		return MissingAPIKeyEventStream(model.Api, model)
	}
	writer, reader := NewAssistantMessageEventStream()
	go func() {
		defer func() {
			if !writer.IsDone() {
				writer.End(nil)
			}
		}()
		output := InitialAssistantMessage(model.Api, model.Provider, model.ID)
		ctx := opt.Base.Signal
		if ctx == nil {
			ctx = context.Background()
		}
		cancel := func() {}
		if opt.Base.TimeoutMS != nil && *opt.Base.TimeoutMS > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(*opt.Base.TimeoutMS)*time.Millisecond)
		}
		defer cancel()
		compat := GetOpenAICompat(model)
		retention := ResolveOpenAICompletionCacheRetention(opt.Base.CacheRetention)
		cacheControl := GetOpenAICompletionCacheControl(compat, retention)
		params := BuildOpenAICompletionParams(model, ctxInput, &opt, compat, retention, cacheControl)
		body, err := json.Marshal(params)
		if err != nil {
			failOpenAICompletionStream(writer, &output, model, err, nil)
			return
		}
		if opt.Base.OnPayload != nil {
			if next := opt.Base.OnPayload(body, model); next != nil {
				body = *next
			}
		}
		url := strings.TrimRight(model.BaseURL, "/") + "/chat/completions"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			failOpenAICompletionStream(writer, &output, model, err, nil)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		for _, header := range BuildOpenAICompletionHeaders(model.Provider, *apiKey, model.Headers, opt.Base.Headers, opt.Base.SessionID, opt.Base.SessionID, compat.SendSessionAffinityHeaders) {
			req.Header.Set(header[0], header[1])
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			failOpenAICompletionStream(writer, &output, model, err, ctx.Err())
			return
		}
		defer response.Body.Close()
		if opt.Base.OnResponse != nil {
			headers := map[string]string{}
			for key, values := range response.Header {
				if len(values) > 0 {
					headers[key] = values[0]
				}
			}
			opt.Base.OnResponse(types.ProviderResponse{Status: uint16(response.StatusCode), Headers: headers}, model)
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			responseBody, _ := io.ReadAll(response.Body)
			h := map[string]string{}
			for key, values := range response.Header {
				if len(values) > 0 {
					h[key] = values[0]
				}
			}
			httpErr := openaiHTTPError(uint16(response.StatusCode), string(responseBody), h)
			failOpenAICompletionStream(writer, &output, model, httpErr, nil)
			return
		}
		state := NewOpenAICompletionStreamState()
		emitOpenAICompletionStreamEvent(writer, "start", map[string]any{"partial": output})
		decoder := NewSseDecoder()
		buf := make([]byte, 16*1024)
		for {
			n, readErr := response.Body.Read(buf)
			if n > 0 {
				for _, event := range decoder.PushText(string(buf[:n])) {
					if err := processOpenAICompletionSSE(writer, state, event, &output); err != nil {
						failOpenAICompletionStream(writer, &output, model, err, nil)
						return
					}
				}
			}
			if readErr != nil {
				if readErr != io.EOF {
					failOpenAICompletionStream(writer, &output, model, readErr, ctx.Err())
					return
				}
				break
			}
		}
		for _, event := range decoder.Finish() {
			if err := processOpenAICompletionSSE(writer, state, event, &output); err != nil {
				failOpenAICompletionStream(writer, &output, model, err, nil)
				return
			}
		}
		if drop := OpenAICompletionStreamDropError(state); drop != nil {
			failOpenAICompletionStream(writer, &output, model, drop, nil)
			return
		}
		output.Content = completionOutputContent(state)
		output.Usage = ParseOpenAICompletionUsage(state.Usage, model, nil)
		output.StopReasonRaw = stringPointer(state.FinishReason)
		stop, message := MapCompletionsStopReason(state.FinishReason)
		switch stop {
		case CompletionsLength:
			output.StopReason = types.StopReasonLength
		case CompletionsToolUse:
			output.StopReason = types.StopReasonToolUse
		case CompletionsError:
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer(message)
		default:
			output.StopReason = types.StopReasonStop
		}
		emitOpenAICompletionStreamEvent(writer, "done", map[string]any{"reason": DoneReason(output.StopReason), "message": output})
		writer.End(&output)
	}()
	return reader
}

func processOpenAICompletionSSE(writer *AssistantMessageEventWriter, state *OpenAICompletionStreamState, event ServerSentEvent, output *types.AssistantMessage) error {
	deltas, err := state.HandleSSE(event)
	if err != nil {
		return err
	}
	output.Content = completionOutputContent(state)
	if state.ResponseID != "" {
		output.ResponseID = stringPointer(state.ResponseID)
	}
	if state.ResponseModel != "" {
		output.ResponseModel = stringPointer(state.ResponseModel)
	}
	for _, delta := range deltas {
		kind, _ := delta["type"].(string)
		emitOpenAICompletionStreamEvent(writer, kind, delta)
	}
	return nil
}

func completionOutputContent(state *OpenAICompletionStreamState) []types.AssistantContentBlock {
	content := make([]types.AssistantContentBlock, 0, len(state.ContentOrder))
	seen := map[string]bool{}
	for _, kind := range state.ContentOrder {
		if seen[kind] {
			continue
		}
		seen[kind] = true
		switch kind {
		case "text":
			content = append(content, types.AssistantContentBlock{Type: "text", Text: &types.TextContent{Text: state.Text, Rest: types.NewOrderedObject()}})
		case "thinking":
			content = append(content, types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{Thinking: state.Thinking, Rest: types.NewOrderedObject()}})
		case "tool_call":
			for _, call := range state.ToolCalls() {
				args := types.NewOrderedObject()
				parsed, parseErr := ParseJSONWithRepair(call.Arguments)
				if parseErr == nil {
					if values, ok := parsed.(map[string]any); ok {
						keys := make([]string, 0, len(values))
						for key := range values {
							keys = append(keys, key)
						}
						sort.Strings(keys)
						for _, key := range keys {
							raw, _ := json.Marshal(values[key])
							args.Set(key, raw)
						}
					}
				}
				content = append(content, types.AssistantContentBlock{Type: "toolCall", ToolCall: &types.ToolCall{ID: call.ID, Name: call.Name, Arguments: args, Rest: types.NewOrderedObject()}})
			}
		}
	}
	return content
}

func failOpenAICompletionStream(writer *AssistantMessageEventWriter, output *types.AssistantMessage, model *Model, cause error, contextErr error) {
	if contextErr != nil {
		output.StopReason = types.StopReasonAborted
	} else {
		output.StopReason = types.StopReasonError
	}
	output.ErrorMessage = stringPointer(cause.Error())
	var providerError *ProviderError
	var httpError *openAICompletionHTTPError
	if errors.As(cause, &httpError) {
		providerError = &ProviderError{Kind: "http", HTTP: &StreamFailureProviderHttpError{Message: httpError.Message, Status: &httpError.Status, Body: &httpError.Body, Headers: httpError.Headers, RequestID: httpError.RequestID, SDKName: httpError.SDKName, RetryAfterMS: httpError.RetryAfterMS, ProviderErrorType: httpError.ProviderErrorType}}
	} else if failure, ok := cause.(*StreamFailureError); ok {
		providerError = &ProviderError{Kind: "stream_failure", Failure: failure}
	}
	if providerError != nil {
		RecordStreamFailure(model.Provider, model.ID, model.Api, output, providerError)
	}
	emitOpenAICompletionStreamEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
	writer.End(output)
}
