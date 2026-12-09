package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/types"
	"io"
	"net/http"
	"strings"
	"time"
)

var anthropicReadTimeout = providerReadTimeout

type anthropicBodyReader struct {
	response *HttpResponse
	pending  []byte
}

func (r *anthropicBodyReader) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		chunk, ok, err := r.response.NextBytes()
		if err != nil {
			return 0, err
		}
		if !ok {
			return 0, io.EOF
		}
		r.pending = chunk
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

var anthropicMessageEvents = map[string]bool{"message_start": true, "message_delta": true, "message_stop": true, "content_block_start": true, "content_block_delta": true, "content_block_stop": true}

type anthropicBlockState struct {
	indices        []uint64
	partial        []strings.Builder
	cacheWriteCost *float64
}

func (s *anthropicBlockState) position(index uint64) (int, bool) {
	for i, v := range s.indices {
		if v == index {
			return i, true
		}
	}
	return 0, false
}
func (s *anthropicBlockState) add(index uint64) int {
	s.indices = append(s.indices, index)
	s.partial = append(s.partial, strings.Builder{})
	return len(s.indices) - 1
}
func emitAnthropicEvent(w *AssistantMessageEventWriter, kind string, fields map[string]any) {
	fields["type"] = kind
	b, err := json.Marshal(fields)
	if err == nil {
		w.Push(types.AssistantMessageEvent{Type: kind, Raw: b})
	}
}
func streamAnthropic(model Model, input Context, options *AnthropicOptions) *AssistantMessageEventStream {
	writer, reader := NewAssistantMessageEventStream()
	go func() {
		defer func() {
			if !writer.IsDone() {
				writer.End(nil)
			}
		}()
		output := InitialAssistantMessage(model.Api, model.Provider, model.ID)
		base := StreamOptions{}
		if options != nil {
			base = options.Base
		}
		apiKey := base.APIKey
		if apiKey == nil || *apiKey == "" {
			if key := GetEnvAPIKey(model.Provider); key != "" {
				apiKey = &key
			}
		}
		if apiKey == nil || *apiKey == "" {
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer("Missing Anthropic API key")
			emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
			writer.End(&output)
			return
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
		interleaved := true
		if options != nil && options.InterleavedThinking != nil {
			interleaved = *options.InterleavedThinking
		}
		cacheRetention := base.CacheRetention
		_, cache := getCacheControl(&model, cacheRetention)
		headers, isOAuth := buildRequestHeaders(&model, *apiKey, interleaved, shouldUseFineGrainedToolStreamingBeta(&model, &input), replaysRemoteCompaction(&model, &input), base.Headers, base.SessionID)
		body, err := json.Marshal(buildParams(model, input, isOAuth, options, cache))
		if err != nil {
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer(err.Error())
			emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
			writer.End(&output)
			return
		}
		if base.OnPayload != nil {
			if next := base.OnPayload(body, &model); next != nil {
				body = *next
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(model.BaseURL, "/")+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer(err.Error())
			emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
			writer.End(&output)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		for _, h := range headers {
			req.Header.Set(h[0], h[1])
		}
		if isOAuth {
			req.Header.Set("Authorization", "Bearer "+*apiKey)
		} else {
			req.Header.Set("x-api-key", *apiKey)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				output.StopReason = types.StopReasonAborted
			} else {
				output.StopReason = types.StopReasonError
			}
			output.ErrorMessage = stringPointer(err.Error())
			emitAnthropicEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
			return
		}
		defer response.Body.Close()
		requestID := response.Header.Get("request-id")
		if requestID == "" {
			requestID = response.Header.Get("x-request-id")
		}
		if requestID != "" {
			output.ResponseID = &requestID
		}
		if base.OnResponse != nil {
			headers := map[string]string{}
			for k, v := range response.Header {
				if len(v) > 0 {
					headers[strings.ToLower(k)] = v[0]
				}
			}
			base.OnResponse(types.ProviderResponse{Status: uint16(response.StatusCode), Headers: headers}, &model)
		}
		if response.StatusCode >= 400 {
			raw, _ := io.ReadAll(response.Body)
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer(anthropicHTTPError(response.StatusCode, string(raw)))
			headers := make(map[string]string, len(response.Header))
			for key := range response.Header {
				headers[key] = response.Header.Get(key)
			}
			failure := ProviderErrorFromHTTPStatusBody(uint16(response.StatusCode), string(raw), headers)
			RecordStreamFailure(model.Provider, model.ID, model.Api, &output, &failure)
			emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
			writer.End(&output)
			return
		}
		emitAnthropicEvent(writer, "start", map[string]any{"partial": output})
		state := anthropicBlockState{}
		if cache != nil && HasStandardAnthropicCachePricing(&model) {
			cost := GetAnthropicCacheWriteCost(float64(model.Cost.Input), AnthropicCacheDuration(cache.Duration()), nil)
			state.cacheWriteCost = &cost
		}
		sawStart, sawStop := false, false
		eventName := ""
		data := make([]string, 0)
		scanner := bufio.NewScanner(&anthropicBodyReader{response: &HttpResponse{body: response.Body, ctx: ctx, readTimeout: anthropicReadTimeout}})
		scanner.Buffer(make([]byte, 4096), 8*1024*1024)
		flush := func() bool {
			if eventName == "" && len(data) == 0 {
				return true
			}
			payload := strings.Join(data, "\n")
			if eventName == "error" {
				output.StopReason = types.StopReasonError
				output.ErrorMessage = stringPointer(anthropicSSEErrorMessage(payload, requestID))
				emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
				return false
			}
			if anthropicMessageEvents[eventName] {
				var event map[string]json.RawMessage
				if json.Unmarshal([]byte(payload), &event) != nil {
					output.StopReason = types.StopReasonError
					output.ErrorMessage = stringPointer("Could not parse Anthropic SSE event " + eventName)
					emitAnthropicEvent(writer, "error", map[string]any{"reason": "error", "error": output})
					return false
				}
				if !handleAnthropicEvent(event, &output, &state, writer, isOAuth, &input, &model, cache, &sawStart, &sawStop) {
					return false
				}
			}
			eventName = ""
			data = data[:0]
			return true
		}
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				if !flush() {
					break
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			field, value, ok := strings.Cut(line, ":")
			if ok {
				value = strings.TrimPrefix(value, " ")
			}
			switch field {
			case "event":
				eventName = value
			case "data":
				data = append(data, value)
			}
		}
		if writer.IsDone() {
			return
		}
		if len(data) > 0 && !flush() {
			writer.End(&output)
			return
		}
		if ctx.Err() != nil {
			output.StopReason = types.StopReasonAborted
			output.ErrorMessage = stringPointer(ctx.Err().Error())
		} else if err := scanner.Err(); err != nil {
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer(err.Error())
		}
		if sawStart && !sawStop && output.StopReason != types.StopReasonError && output.StopReason != types.StopReasonAborted {
			output.StopReason = types.StopReasonError
			output.ErrorMessage = stringPointer("Anthropic stream ended before message_stop")
		}
		if output.StopReason == types.StopReasonError || output.StopReason == types.StopReasonAborted {
			settleAnthropicToolCalls(&output, &state)
			emitAnthropicEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
			return
		}
		emitAnthropicEvent(writer, "done", map[string]any{"reason": DoneReason(output.StopReason), "message": output})
		writer.End(nil)
	}()
	return reader
}
func anthropicHTTPError(status int, raw string) string {
	var value struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &value) == nil && value.Error.Message != "" {
		return value.Error.Message
	}
	return fmt.Sprintf("Anthropic API request failed with HTTP %d: %s", status, strings.TrimSpace(raw))
}

func anthropicSSEErrorMessage(raw, requestID string) string {
	var v struct {
		Error     struct{ Type, Message string } `json:"error"`
		RequestID string                         `json:"request_id"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil {
		return raw
	}
	if v.RequestID != "" {
		requestID = v.RequestID
	}
	if v.Error.Message != "" {
		return v.Error.Message
	}
	if v.Error.Type != "" {
		return v.Error.Type
	}
	return "Anthropic stream error (request_id=" + requestID + ")"
}
func handleAnthropicEvent(event map[string]json.RawMessage, out *AssistantMessage, state *anthropicBlockState, w *AssistantMessageEventWriter, isOAuth bool, ctx *Context, model *Model, cache *CacheControl, sawStart, sawStop *bool) bool {
	var head struct {
		Type         string          `json:"type"`
		Index        uint64          `json:"index"`
		Message      json.RawMessage `json:"message"`
		ContentBlock json.RawMessage `json:"content_block"`
		Delta        json.RawMessage `json:"delta"`
		Usage        json.RawMessage `json:"usage"`
	}
	raw, _ := json.Marshal(event)
	_ = json.Unmarshal(raw, &head)
	switch head.Type {
	case "message_start":
		*sawStart = true
		var m struct {
			ID    string            `json:"id"`
			Model string            `json:"model"`
			Usage map[string]uint64 `json:"usage"`
		}
		_ = json.Unmarshal(head.Message, &m)
		if m.ID != "" {
			out.ResponseID = &m.ID
		}
		if m.Model != "" {
			out.ResponseModel = &m.Model
		}
		out.Usage.Input = m.Usage["input_tokens"]
		out.Usage.Output = m.Usage["output_tokens"]
		out.Usage.CacheRead = m.Usage["cache_read_input_tokens"]
		out.Usage.CacheWrite = m.Usage["cache_creation_input_tokens"]
		out.Usage.TotalTokens = UsageTotalTokens(&out.Usage)
		if cache != nil && state.cacheWriteCost != nil {
			var message struct {
				Usage struct {
					Creation *AnthropicCacheCreationUsage `json:"cache_creation"`
				} `json:"usage"`
			}
			if json.Unmarshal(head.Message, &message) == nil && message.Usage.Creation != nil {
				cost := GetAnthropicCacheWriteCost(float64(model.Cost.Input), AnthropicCacheDuration(cache.Duration()), message.Usage.Creation)
				state.cacheWriteCost = &cost
			}
		}
		CalculateCost(model, &out.Usage, &CostOverrides{CacheWrite: state.cacheWriteCost})
	case "content_block_start":
		var b struct {
			Type  string              `json:"type"`
			ID    string              `json:"id"`
			Name  string              `json:"name"`
			Data  string              `json:"data"`
			Input types.OrderedObject `json:"input"`
		}
		_ = json.Unmarshal(head.ContentBlock, &b)
		idx := state.add(head.Index)
		switch b.Type {
		case "text":
			out.Content = append(out.Content, types.AssistantContentBlock{Type: "text", Text: &types.TextContent{}})
			emitAnthropicEvent(w, "text_start", map[string]any{"contentIndex": idx, "partial": out})
		case "thinking":
			sig := ""
			out.Content = append(out.Content, types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{ThinkingSignature: &sig}})
			emitAnthropicEvent(w, "thinking_start", map[string]any{"contentIndex": idx, "partial": out})
		case "redacted_thinking":
			sig := b.Data
			redacted := true
			out.Content = append(out.Content, types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{Thinking: "[Reasoning redacted]", ThinkingSignature: &sig, Redacted: &redacted}})
			emitAnthropicEvent(w, "thinking_start", map[string]any{"contentIndex": idx, "partial": out})
		case "tool_use":
			name := b.Name
			if isOAuth {
				name = fromClaudeCodeName(name, ctx.Tools)
			}
			out.Content = append(out.Content, types.AssistantContentBlock{Type: "toolCall", ToolCall: &types.ToolCall{ID: b.ID, Name: name, Arguments: b.Input}})
			emitAnthropicEvent(w, "toolcall_start", map[string]any{"contentIndex": idx, "partial": out})
		}
	case "content_block_delta":
		pos, ok := state.position(head.Index)
		if !ok {
			return true
		}
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(head.Delta, &fields)
		get := func(k string) string { var s string; _ = json.Unmarshal(fields[k], &s); return s }
		switch {
		case string(fields["type"]) == `"text_delta"`:
			delta := get("text")
			if b := out.Content[pos].Text; b != nil {
				b.Text += delta
			}
			emitAnthropicEvent(w, "text_delta", map[string]any{"contentIndex": pos, "delta": delta, "partial": out})
		case string(fields["type"]) == `"thinking_delta"`:
			delta := get("thinking")
			if b := out.Content[pos].Thinking; b != nil {
				b.Thinking += delta
			}
			emitAnthropicEvent(w, "thinking_delta", map[string]any{"contentIndex": pos, "delta": delta, "partial": out})
		case string(fields["type"]) == `"input_json_delta"`:
			delta := get("partial_json")
			state.partial[pos].WriteString(delta)
			if out.Content[pos].ToolCall != nil {
				if parsed, ok := parseAnthropicPartialJSON(state.partial[pos].String()); ok {
					_ = json.Unmarshal(parsed, &out.Content[pos].ToolCall.Arguments)
				}
			}
			emitAnthropicEvent(w, "toolcall_delta", map[string]any{"contentIndex": pos, "delta": delta, "partial": out})
		case string(fields["type"]) == `"signature_delta"`:
			sig := get("signature")
			if b := out.Content[pos].Thinking; b != nil {
				if b.ThinkingSignature == nil {
					b.ThinkingSignature = new(string)
				}
				*b.ThinkingSignature += sig
			}
		}
	case "content_block_stop":
		pos, ok := state.position(head.Index)
		if !ok {
			return true
		}
		b := out.Content[pos]
		switch b.Type {
		case "text":
			emitAnthropicEvent(w, "text_end", map[string]any{"contentIndex": pos, "content": b.Text.Text, "partial": out})
		case "thinking":
			emitAnthropicEvent(w, "thinking_end", map[string]any{"contentIndex": pos, "content": b.Thinking.Thinking, "partial": out})
		case "toolCall":
			var args types.OrderedObject
			if parsed, ok := parseAnthropicPartialJSON(state.partial[pos].String()); ok {
				_ = json.Unmarshal(parsed, &args)
			}
			b.ToolCall.Arguments = args
			emitAnthropicEvent(w, "toolcall_end", map[string]any{"contentIndex": pos, "toolCall": b.ToolCall, "partial": out})
		}
	case "message_delta":
		var delta map[string]json.RawMessage
		_ = json.Unmarshal(head.Delta, &delta)
		var stopReason string
		_ = json.Unmarshal(delta["stop_reason"], &stopReason)
		if stopReason != "" {
			reason, err := mapStopReason(stopReason)
			if err != nil {
				out.StopReason = types.StopReasonError
				out.StopReasonRaw = &stopReason
				out.ErrorMessage = stringPointer(err.Error())
				return false
			}
			out.StopReason = reason
			if reason == types.StopReasonError {
				out.StopReasonRaw = &stopReason
			}
			if reason == types.StopReasonError && out.ErrorMessage == nil {
				// Without a message the session reports "Unknown error" and retries a refusal
				// that will not change.
				out.ErrorMessage = stringPointer(StreamFailureFromStopReason(&stopReason, nil).Message)
			}
			if stopReason == "refusal" {
				failure := StreamFailureFromStopReason(&stopReason, nil)
				diagnostic, _ := json.Marshal(failure.Info)
				AppendAssistantMessageDiagnostic(out, CreateAssistantMessageDiagnostic("provider_stream_failure", nil, diagnostic))
				details := types.NewOrderedObject()
				for key, value := range delta {
					if key != "stop_reason" && key != "stop_sequence" {
						details.Set(key, value)
					}
				}
				if len(details.Keys) > 0 {
					raw, _ := json.Marshal(details)
					out.Rest.Set("refusalDetails", raw)
				}
			}
		}
		var usage map[string]json.RawMessage
		_ = json.Unmarshal(head.Usage, &usage)
		read := func(key string, target *uint64) {
			raw, ok := usage[key]
			if !ok || string(raw) == "null" {
				return
			}
			var value uint64
			if json.Unmarshal(raw, &value) == nil {
				*target = value
			}
		}
		read("input_tokens", &out.Usage.Input)
		read("output_tokens", &out.Usage.Output)
		read("cache_read_input_tokens", &out.Usage.CacheRead)
		read("cache_creation_input_tokens", &out.Usage.CacheWrite)
		if cache != nil && state.cacheWriteCost != nil {
			var creation *AnthropicCacheCreationUsage
			if json.Unmarshal(usage["cache_creation"], &creation) == nil && creation != nil {
				cost := GetAnthropicCacheWriteCost(float64(model.Cost.Input), AnthropicCacheDuration(cache.Duration()), creation)
				state.cacheWriteCost = &cost
			}
		}
		out.Usage.TotalTokens = UsageTotalTokens(&out.Usage)
		CalculateCost(model, &out.Usage, &CostOverrides{CacheWrite: state.cacheWriteCost})
	case "message_stop":
		*sawStop = true
	}
	return true
}

func stringPointer(s string) *string { return &s }

func settleAnthropicToolCalls(output *AssistantMessage, state *anthropicBlockState) {
	for i := range output.Content {
		block := &output.Content[i]
		if block.ToolCall == nil || i >= len(state.partial) {
			continue
		}
		if parsed, ok := parseAnthropicPartialJSON(state.partial[i].String()); ok {
			_ = json.Unmarshal(parsed, &block.ToolCall.Arguments)
		}
	}
}

// parseAnthropicPartialJSON closes incomplete streaming JSON containers without inventing values.
func parseAnthropicPartialJSON(raw string) ([]byte, bool) {
	var closers []byte
	inString, escaped := false, false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			closers = append(closers, '}')
		case '[':
			closers = append(closers, ']')
		case '}', ']':
			if len(closers) == 0 || closers[len(closers)-1] != c {
				return nil, false
			}
			closers = closers[:len(closers)-1]
		}
	}
	candidate := strings.TrimRight(raw, " \t\r\n")
	if inString {
		if escaped {
			candidate += `\\`
		}
		candidate += `"`
	}
	if strings.HasSuffix(candidate, ",") {
		candidate = strings.TrimSuffix(candidate, ",")
	}
	for i := len(closers) - 1; i >= 0; i-- {
		candidate += string(closers[i])
	}
	candidate = strings.TrimSpace(candidate)
	if len(candidate) == 0 || candidate[0] != '{' || !json.Valid([]byte(candidate)) {
		return nil, false
	}
	return []byte(candidate), true
}
