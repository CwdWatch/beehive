package ai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
)

const maxMistralErrorBodyChars = 4000

var mistralHTTP1Client = func() *http.Client {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{Proxy: http.ProxyFromEnvironment}
	} else {
		transport = transport.Clone()
	}
	transport.ForceAttemptHTTP2 = false
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return &http.Client{Transport: transport}
}()

const mistralConnectErrorMessage = "Unexpected HTTP client error: TypeError: Unable to connect. Is the computer able to access the url?"

type mistralConnectionError struct{ message string }

func (e *mistralConnectionError) Error() string { return e.message }
func mistralConnectionFailure(err error, timeoutMS *uint64) error {
	if errors.Is(err, context.DeadlineExceeded) || isMistralTimeout(err) {
		cause := err.Error()
		if timeoutMS != nil {
			cause = fmt.Sprintf("request exceeded the %dms timeout", *timeoutMS)
		}
		return &mistralConnectionError{message: "Request timed out: " + cause}
	}
	return &mistralConnectionError{message: mistralConnectErrorMessage}
}
func isMistralTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func mapMistralChatStopReason(reason *string) StopReason {
	if reason == nil {
		return StopReasonStop
	}
	switch *reason {
	case "length", "model_length":
		return StopReasonLength
	case "tool_calls":
		return StopReasonToolUse
	case "error":
		return StopReasonError
	default:
		return StopReasonStop
	}
}
func truncateMistralErrorText(text string, maxUTF16 int) string {
	total := utf16Length(text)
	if total <= maxUTF16 {
		return text
	}
	consumed, end := 0, len(text)
	for i, r := range text {
		if consumed >= maxUTF16 {
			end = i
			break
		}
		width := 1
		if r > 0xffff {
			width = 2
		}
		consumed += width
		if consumed > maxUTF16 {
			end = i
			break
		}
	}
	return fmt.Sprintf("%s... [truncated %d chars]", text[:end], total-maxUTF16)
}

const mistralSDKErrorName = "SDKError"

type mistralAPIError struct {
	status      int
	body        string
	contentType string
	message     string
}

func (e *mistralAPIError) Error() string { return e.message }
func mistralSDKErrorMessage(status int, contentType, body string) string {
	message := fmt.Sprintf("API error occurred: Status %d", status)
	if contentType == "" {
		contentType = `""`
	}
	if contentType != "application/json" {
		if strings.Contains(contentType, " ") {
			contentType = `"` + contentType + `"`
		}
		message += " Content-Type " + contentType
	}
	bodyText := body
	if utf16Length(bodyText) > 10000 {
		bodyText = truncateJSSubstring(bodyText, 10000) + fmt.Sprintf("...and %d more chars", utf16Length(body)-10000)
	} else if bodyText == "" {
		bodyText = `""`
	}
	if utf16Length(body) > 100 {
		message += "\n"
	} else {
		message += ". "
	}
	return strings.TrimSpace(message + "Body: " + bodyText)
}
func truncateJSSubstring(text string, max int) string {
	consumed, end := 0, len(text)
	for i, r := range text {
		width := 1
		if r > 0xffff {
			width = 2
		}
		if consumed+width > max {
			end = i
			break
		}
		consumed += width
	}
	return text[:end]
}
func mistralHTTPError(status int, body, contentType string) error {
	trimmed := strings.TrimSpace(body)
	message := ""
	if trimmed == "" {
		message = fmt.Sprintf("Mistral API error (%d): %s", status, mistralSDKErrorMessage(status, contentType, body))
	} else {
		message = fmt.Sprintf("Mistral API error (%d): %s", status, truncateMistralErrorText(trimmed, maxMistralErrorBodyChars))
	}
	return &mistralAPIError{status: status, body: body, contentType: contentType, message: message}
}
func recordMistralStreamFailure(output *types.AssistantMessage, err error) {
	if output.StopReason != types.StopReasonError {
		return
	}
	var name *string
	details := map[string]any{"kind": "unknown"}
	if apiErr, ok := err.(*mistralAPIError); ok {
		n := mistralSDKErrorName
		name = &n
		details["kind"] = classifyMistralHTTPStatus(apiErr.status)
		details["providerErrorType"] = mistralSDKErrorName
		details["status"] = uint16(apiErr.status)
		if apiErr.body != "" {
			details["raw"] = truncateMistralErrorText(apiErr.body, maxMistralErrorBodyChars)
		}
		if output.ResponseID != nil {
			details["requestId"] = *output.ResponseID
		}
	}
	if _, ok := err.(*mistralConnectionError); ok {
		n := "UnexpectedClientError"
		name = &n
		details["providerErrorType"] = n
	}
	if streamErr, ok := err.(*mistralStopReasonError); ok {
		details["kind"] = streamErr.kind
		if streamErr.rawReason != nil {
			details["providerErrorType"] = *streamErr.rawReason
		}
		if streamErr.requestID != nil {
			details["requestId"] = *streamErr.requestID
		}
	}
	detailsJSON, _ := json.Marshal(details)
	diagnostic := CreateAssistantMessageDiagnostic("provider_stream_failure", &types.DiagnosticErrorInfo{Name: name, Message: err.Error()}, detailsJSON)
	AppendAssistantMessageDiagnostic(output, diagnostic)
}

type mistralStopReasonError struct {
	message, kind        string
	rawReason, requestID *string
}

func (e *mistralStopReasonError) Error() string { return e.message }
func mistralFailureFromStopReason(raw, requestID *string) error {
	kind, message := "unknown", "Provider stream failed"
	if raw != nil {
		lower := strings.ToLower(*raw)
		switch {
		case strings.Contains(lower, "overloaded"):
			kind = "overloaded"
			message = "Provider overloaded"
		case strings.Contains(lower, "rate_limit") || strings.Contains(lower, "throttl"):
			kind = "rate_limit"
			message = "Provider rate limit exceeded"
		case strings.Contains(lower, "authentication") || strings.Contains(lower, "unauthorized"):
			kind = "auth"
			message = "Provider authentication failed"
		case strings.Contains(lower, "permission") || strings.Contains(lower, "forbidden"):
			kind = "permission"
			message = "Provider denied access to the requested resource"
		case strings.Contains(lower, "invalid_request") || strings.Contains(lower, "not_found_error"):
			kind = "invalid_request"
			message = "Provider rejected the request"
		case strings.Contains(lower, "malformed"):
			kind = "malformed_response"
			message = "Provider returned a malformed response"
		case strings.Contains(lower, "api_error") || strings.Contains(lower, "server_error") || strings.Contains(lower, "unavailable"):
			kind = "server_error"
			message = "Provider server error"
		}
		message += " (" + *raw + ")"
	} else {
		message += ": stream ended with an error and no stop reason"
	}
	if requestID != nil {
		message += " [request_id: " + *requestID + "]"
	}
	return &mistralStopReasonError{message: message, kind: kind, rawReason: raw, requestID: requestID}
}
func classifyMistralHTTPStatus(status int) string {
	switch {
	case status == 402:
		return "payment_required"
	case status == 401:
		return "auth"
	case status == 403:
		return "permission"
	case status == 429:
		return "rate_limit"
	case status == 400 || status == 404 || status == 422:
		return "invalid_request"
	case status >= 500:
		return "server_error"
	default:
		return "unknown"
	}
}

func streamMistral(model *Model, input *Context, options *MistralOptions) *AssistantMessageEventStream {
	writer, reader := NewAssistantMessageEventStream()
	go func() {
		defer func() {
			if !writer.IsDone() {
				writer.End(nil)
			}
		}()
		output := InitialAssistantMessage(APIMistralConversations, model.Provider, model.ID)
		var state *mistralStreamState
		fail := func(err error, aborted bool) {
			if state != nil {
				state.settlePartial(&output)
			}
			if aborted {
				output.StopReason = types.StopReasonAborted
			} else {
				output.StopReason = types.StopReasonError
			}
			repairMistralUnnamedToolCalls(&output)
			msg := err.Error()
			output.ErrorMessage = &msg
			recordMistralStreamFailure(&output, err)
			emitMistralEvent(writer, "error", map[string]any{"reason": ErrorReason(output.StopReason), "error": output})
			writer.End(&output)
		}
		opt := MistralOptions{}
		if options != nil {
			opt = *options
		}
		key := opt.Base.APIKey
		if key == nil || *key == "" {
			env := GetEnvAPIKey(model.Provider)
			if env != "" {
				key = &env
			}
		}
		if key == nil || *key == "" {
			fail(fmt.Errorf("No API key for provider: %s", model.Provider), false)
			return
		}
		signal := opt.Base.Signal
		ctx := signal
		if ctx == nil {
			ctx = context.Background()
		}
		cancel := func() {}
		if opt.Base.TimeoutMS != nil && *opt.Base.TimeoutMS > 0 {
			ctx, cancel = context.WithTimeout(ctx, time.Duration(*opt.Base.TimeoutMS)*time.Millisecond)
		}
		defer cancel()
		normalizer := MistralToolCallIDNormalizer{}
		messages := TransformMessagesWithNormalizer(input.Messages, model, func(id string, _ *types.Model, _ *types.AssistantMessage) *string {
			v := normalizer.Normalize(id)
			return &v
		})
		payload := buildMistralChatPayload(model, input, messages, opt)
		body, err := json.Marshal(payload)
		if err != nil {
			fail(err, false)
			return
		}
		if opt.Base.OnPayload != nil {
			if next := opt.Base.OnPayload(body, model); next != nil {
				body = *next
			}
		}
		baseURL := strings.TrimRight(model.BaseURL, "/")
		if baseURL == "" {
			baseURL = "https://api.mistral.ai"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/chat/completions", bytes.NewReader(body))
		if err != nil {
			fail(err, false)
			return
		}
		req.Header.Set("content-type", "application/json")
		req.Header.Set("accept", "text/event-stream")
		for k, v := range buildMistralRequestHeaders(model, &opt, *key) {
			req.Header.Set(k, v)
		}
		response, err := mistralHTTP1Client.Do(req)
		if err != nil {
			if signal != nil && signal.Err() != nil {
				fail(errors.New("Request was aborted"), true)
			} else {
				fail(mistralConnectionFailure(err, opt.Base.TimeoutMS), false)
			}
			return
		}
		defer response.Body.Close()
		if opt.Base.OnResponse != nil {
			headers := map[string]string{}
			for k, v := range response.Header {
				if len(v) > 0 {
					headers[strings.ToLower(k)] = v[0]
				}
			}
			opt.Base.OnResponse(types.ProviderResponse{Status: uint16(response.StatusCode), Headers: headers}, model)
		}
		if response.StatusCode >= 400 {
			raw, _ := io.ReadAll(response.Body)
			fail(mistralHTTPError(response.StatusCode, string(raw), response.Header.Get("content-type")), false)
			return
		}
		emitMistralEvent(writer, "start", map[string]any{"partial": output})
		state = newMistralStreamState()
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 4096), 8*1024*1024)
		decoder := NewSseDecoder()
		handle := func(events []ServerSentEvent) bool {
			for _, event := range events {
				data := strings.TrimSpace(event.Data)
				if data == "" || data == "[DONE]" {
					continue
				}
				parsed, e := ParseJSONWithRepair(data)
				if e != nil {
					fail(fmt.Errorf("Could not parse Mistral SSE chunk: %w", e), false)
					return false
				}
				state.handle(parsed, model, &output, writer)
			}
			return true
		}
		for scanner.Scan() {
			if !handle(decoder.PushText(scanner.Text() + "\n")) {
				return
			}
		}
		if !handle(decoder.Finish()) {
			return
		}
		if signal != nil && signal.Err() != nil {
			fail(errors.New("Request was aborted"), true)
			return
		}
		if ctx.Err() != nil {
			fail(mistralConnectionFailure(ctx.Err(), opt.Base.TimeoutMS), false)
			return
		}
		if err := scanner.Err(); err != nil {
			fail(mistralConnectionFailure(err, opt.Base.TimeoutMS), false)
			return
		}
		state.finish(&output, writer)
		if output.StopReason == types.StopReasonError {
			fail(mistralFailureFromStopReason(output.StopReasonRaw, output.ResponseID), false)
			return
		}
		if output.StopReason == types.StopReasonAborted {
			fail(errors.New("Request was aborted"), true)
			return
		}
		repairMistralUnnamedToolCalls(&output)
		reason := DoneReason(output.StopReason)
		emitMistralEvent(writer, "done", map[string]any{"reason": reason, "message": output})
		writer.End(nil)
	}()
	return reader
}
func emitMistralEvent(w *AssistantMessageEventWriter, kind string, fields map[string]any) {
	fields["type"] = kind
	raw, err := json.Marshal(fields)
	if err == nil {
		w.Push(types.AssistantMessageEvent{Type: kind, Raw: raw})
	}
}

type mistralStreamBlock struct {
	kind  string
	index int
}
type mistralToolState struct {
	index int
	args  StreamingJSONAccumulator
}
type mistralStreamState struct {
	current     *mistralStreamBlock
	toolIndexes map[int]int
	toolArgs    map[int]*StreamingJSONAccumulator
}

func newMistralStreamState() *mistralStreamState {
	return &mistralStreamState{toolIndexes: map[int]int{}, toolArgs: map[int]*StreamingJSONAccumulator{}}
}
func (s *mistralStreamState) finishCurrent(out *types.AssistantMessage, w *AssistantMessageEventWriter) {
	if s.current == nil {
		return
	}
	i := s.current.index
	if s.current.kind == "text" {
		text := ""
		if out.Content[i].Text != nil {
			text = out.Content[i].Text.Text
		}
		emitMistralEvent(w, "text_end", map[string]any{"contentIndex": i, "content": text, "partial": out})
	} else {
		text := ""
		if out.Content[i].Thinking != nil {
			text = out.Content[i].Thinking.Thinking
		}
		emitMistralEvent(w, "thinking_end", map[string]any{"contentIndex": i, "content": text, "partial": out})
	}
	s.current = nil
}
func (s *mistralStreamState) ensure(kind string, out *types.AssistantMessage, w *AssistantMessageEventWriter) int {
	if s.current != nil && s.current.kind == kind {
		return s.current.index
	}
	s.finishCurrent(out, w)
	i := len(out.Content)
	if kind == "text" {
		out.Content = append(out.Content, types.AssistantContentBlock{Type: "text", Text: &types.TextContent{Text: "", Rest: types.NewOrderedObject()}})
		emitMistralEvent(w, "text_start", map[string]any{"contentIndex": i, "partial": out})
	} else {
		out.Content = append(out.Content, types.AssistantContentBlock{Type: "thinking", Thinking: &types.ThinkingContent{Thinking: "", Rest: types.NewOrderedObject()}})
		emitMistralEvent(w, "thinking_start", map[string]any{"contentIndex": i, "partial": out})
	}
	s.current = &mistralStreamBlock{kind: kind, index: i}
	return i
}
func mistralObject(v any) types.OrderedObject {
	out := types.NewOrderedObject()
	b, e := json.Marshal(v)
	if e == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}
func (s *mistralStreamState) handle(raw any, model *Model, out *types.AssistantMessage, w *AssistantMessageEventWriter) {
	chunk, ok := raw.(map[string]any)
	if !ok {
		return
	}
	if out.ResponseID == nil {
		if id, ok := chunk["id"].(string); ok && id != "" {
			out.ResponseID = &id
		}
	}
	if usage, ok := chunk["usage"].(map[string]any); ok {
		out.Usage.Input = asMistralUint(usage["prompt_tokens"])
		out.Usage.Output = asMistralUint(usage["completion_tokens"])
		out.Usage.CacheRead = 0
		out.Usage.CacheWrite = 0
		total := asMistralUint(usage["total_tokens"])
		if total == 0 {
			total = out.Usage.Input + out.Usage.Output
		}
		out.Usage.TotalTokens = total
		CalculateCost(model, &out.Usage, nil)
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return
	}
	choice, _ := choices[0].(map[string]any)
	if reason, ok := choice["finish_reason"].(string); ok {
		out.StopReason = mapMistralChatStopReason(&reason)
		if out.StopReason == types.StopReasonError {
			out.StopReasonRaw = &reason
		}
	}
	delta, _ := choice["delta"].(map[string]any)
	if content := delta["content"]; content != nil {
		items := []any{}
		switch v := content.(type) {
		case string:
			items = []any{v}
		case []any:
			items = v
		}
		for _, item := range items {
			switch v := item.(type) {
			case string:
				s.textDelta(SanitizeSurrogates(v), out, w)
			case map[string]any:
				switch v["type"] {
				case "text":
					text, _ := v["text"].(string)
					s.textDelta(SanitizeSurrogates(text), out, w)
				case "thinking":
					var b strings.Builder
					if parts, ok := v["thinking"].([]any); ok {
						for _, part := range parts {
							if p, ok := part.(map[string]any); ok {
								if t, ok := p["text"].(string); ok {
									b.WriteString(t)
								}
							}
						}
					}
					text := SanitizeSurrogates(b.String())
					if text != "" {
						s.thinkingDelta(text, out, w)
					}
				}
			}
		}
	}
	calls, _ := delta["tool_calls"].([]any)
	for _, v := range calls {
		call, ok := v.(map[string]any)
		if !ok {
			continue
		}
		s.finishCurrent(out, w)
		idx := int(asMistralInt(call["index"]))
		if idx < 0 {
			idx = 0
		}
		bi, exists := s.toolIndexes[idx]
		if !exists || bi >= len(out.Content) || out.Content[bi].ToolCall == nil {
			id, _ := call["id"].(string)
			if id == "" || id == "null" {
				id = deriveMistralToolCallID(fmt.Sprintf("toolcall:%d", idx), 0)
			}
			fn, _ := call["function"].(map[string]any)
			name, _ := fn["name"].(string)
			tc := types.ToolCall{ID: id, Name: name, Arguments: types.NewOrderedObject(), Rest: types.NewOrderedObject()}
			bi = len(out.Content)
			out.Content = append(out.Content, types.AssistantContentBlock{Type: "toolCall", ToolCall: &tc})
			s.toolIndexes[idx] = bi
			s.toolArgs[bi] = &StreamingJSONAccumulator{}
			emitMistralEvent(w, "toolcall_start", map[string]any{"contentIndex": bi, "partial": out})
		}
		tc := out.Content[bi].ToolCall
		if id, ok := call["id"].(string); ok && id != "" && id != "null" {
			tc.ID = id
		}
		fn, _ := call["function"].(map[string]any)
		if name, ok := fn["name"].(string); ok && name != "" {
			tc.Name = name
		}
		args := ""
		switch a := fn["arguments"].(type) {
		case string:
			args = a
		case nil:
		case map[string]any, []any:
			b, _ := json.Marshal(a)
			args = string(b)
		}
		acc := s.toolArgs[bi]
		if parsed, ok := acc.Append(args); ok {
			tc.Arguments = mistralObject(parsed)
		}
		emitMistralEvent(w, "toolcall_delta", map[string]any{"contentIndex": bi, "delta": args, "partial": out})
	}
}
func (s *mistralStreamState) textDelta(text string, out *types.AssistantMessage, w *AssistantMessageEventWriter) {
	i := s.ensure("text", out, w)
	out.Content[i].Text.Text += text
	emitMistralEvent(w, "text_delta", map[string]any{"contentIndex": i, "delta": text, "partial": out})
}
func (s *mistralStreamState) thinkingDelta(text string, out *types.AssistantMessage, w *AssistantMessageEventWriter) {
	i := s.ensure("thinking", out, w)
	out.Content[i].Thinking.Thinking += text
	emitMistralEvent(w, "thinking_delta", map[string]any{"contentIndex": i, "delta": text, "partial": out})
}
func (s *mistralStreamState) settlePartial(out *types.AssistantMessage) {
	for index, accumulator := range s.toolArgs {
		if index >= len(out.Content) || out.Content[index].ToolCall == nil {
			continue
		}
		if parsed, ok := accumulator.Flush(); ok {
			out.Content[index].ToolCall.Arguments = mistralObject(parsed)
		}
		text := accumulator.Text()
		out.Content[index].ToolCall.Arguments = mistralObject(ParseStreamingJSON(&text))
	}
}
func (s *mistralStreamState) finish(out *types.AssistantMessage, w *AssistantMessageEventWriter) {
	s.finishCurrent(out, w)
	indexes := make([]int, 0, len(s.toolIndexes))
	for _, index := range s.toolIndexes {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for _, i := range indexes {
		if i >= len(out.Content) || out.Content[i].ToolCall == nil {
			continue
		}
		acc := s.toolArgs[i]
		if acc != nil {
			if parsed, ok := acc.Flush(); ok {
				out.Content[i].ToolCall.Arguments = mistralObject(parsed)
			}
			text := acc.Text()
			out.Content[i].ToolCall.Arguments = mistralObject(ParseStreamingJSON(&text))
		}
		tc := out.Content[i].ToolCall
		emitMistralEvent(w, "toolcall_end", map[string]any{"contentIndex": i, "toolCall": tc, "partial": out})
	}
}
func repairMistralUnnamedToolCalls(output *types.AssistantMessage) {
	hasNamed := false
	for _, block := range output.Content {
		if block.ToolCall != nil && strings.TrimSpace(block.ToolCall.Name) != "" {
			hasNamed = true
			break
		}
	}
	if !hasNamed && output.StopReason == types.StopReasonToolUse {
		for index := range output.Content {
			call := output.Content[index].ToolCall
			if call == nil {
				continue
			}
			call.Name = "unknown_tool"
			if call.ID == "" {
				call.ID = fmt.Sprintf("call_unnamed_%d_%d", output.Timestamp, index)
			}
		}
		return
	}
	content := output.Content[:0]
	for _, block := range output.Content {
		if block.ToolCall != nil && strings.TrimSpace(block.ToolCall.Name) == "" {
			continue
		}
		content = append(content, block)
	}
	output.Content = content
}

func asMistralUint(v any) uint64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		if i > 0 {
			return uint64(i)
		}
	case float64:
		if n > 0 {
			return uint64(n)
		}
	}
	return 0
}
func asMistralInt(v any) int64 {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return i
	case float64:
		return int64(n)
	}
	return 0
}
