package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	shared "github.com/csmoke66/beehive/internal/types"
)

type ResponsesStreamEvent struct {
	Type         string         `json:"type"`
	OutputIndex  *int           `json:"output_index,omitempty"`
	ContentIndex *int           `json:"content_index,omitempty"`
	Delta        string         `json:"delta,omitempty"`
	Item         map[string]any `json:"item,omitempty"`
	Response     map[string]any `json:"response,omitempty"`
}

type ResponsesStreamState struct {
	ResponseID            string
	Events                []map[string]any
	OutputItems           map[int]map[string]any
	Content               []map[string]any
	Terminal              bool
	Failure               string
	ErrorCode             string
	StopReason            string
	Usage                 map[string]any
	outputContent         map[int]int
	arguments             map[int]string
	currentOutputIndex    int
	hasCurrentOutputIndex bool
	LastDeltaApplied      bool
}

func NewResponsesStreamState() *ResponsesStreamState {
	return &ResponsesStreamState{OutputItems: map[int]map[string]any{}, outputContent: map[int]int{}, arguments: map[int]string{}}
}

// HandleResponsesEvent applies one Responses API event while retaining the provider's
// canonical output items for replay and the assembled content for callers.
func (s *ResponsesStreamState) HandleResponsesEvent(event map[string]any) error {
	typ, _ := event["type"].(string)
	if typ == "" {
		return fmt.Errorf("Responses event is missing type")
	}
	s.Events = append(s.Events, event)
	s.LastDeltaApplied = false
	idx, hasIndex := responsesIndex(event["output_index"])
	if _, present := event["output_index"]; present {
		s.currentOutputIndex = idx
		s.hasCurrentOutputIndex = hasIndex
	}
	if !hasIndex && s.hasCurrentOutputIndex {
		idx = s.currentOutputIndex
		hasIndex = true
	}
	if hasIndex {
		item, ok := event["item"].(map[string]any)
		if ok {
			s.OutputItems[idx] = item
		}
	}
	switch typ {
	case "response.created":
		if resp, ok := event["response"].(map[string]any); ok {
			if id, ok := resp["id"].(string); ok {
				s.ResponseID = id
			}
		}
	case "response.output_item.added":
		item, _ := event["item"].(map[string]any)
		if hasIndex && item != nil && (item["type"] == "reasoning" || item["type"] == "message" || item["type"] == "function_call") {
			s.outputContent[idx] = len(s.Content)
			s.Content = append(s.Content, map[string]any{"type": item["type"], "text": "", "item": item})
			if args, ok := item["arguments"].(string); ok {
				s.arguments[idx] = args
			}
		}
	case "response.reasoning_summary_part.added":
		if slot := s.slot(idx, hasIndex); slot != nil {
			appendArray(slot["item"].(map[string]any), "summary", event["part"])
		}
	case "response.reasoning_summary_part.done":
		if slot := s.slot(idx, hasIndex); slot != nil {
			if item, ok := slot["item"].(map[string]any); ok {
				if parts, ok := item["summary"].([]any); ok && len(parts) > 0 {
					if part, ok := parts[len(parts)-1].(map[string]any); ok {
						if text, ok := part["text"].(string); ok {
							part["text"] = text + "\n\n"
						}
					}
				}
			}
		}
	case "response.content_part.added":
		if slot := s.slot(idx, hasIndex); slot != nil {
			part, _ := event["part"].(map[string]any)
			if part["type"] == "output_text" || part["type"] == "refusal" {
				appendArray(slot["item"].(map[string]any), "content", part)
			}
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.output_text.delta", "response.refusal.delta":
		delta, _ := event["delta"].(string)
		if slot := s.slot(idx, hasIndex); slot != nil {
			field := "text"
			kind, _ := slot["type"].(string)
			if typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta" {
				field = "thinking"
			}
			applied := true
			if kind == "message" {
				applied = appendPartText(slot["item"].(map[string]any), "content", typ, delta)
			} else if typ == "response.reasoning_summary_text.delta" {
				parts, _ := slot["item"].(map[string]any)["summary"].([]any)
				applied = false
				if len(parts) > 0 {
					if part, ok := parts[len(parts)-1].(map[string]any); ok {
						if text, ok := part["text"].(string); ok {
							part["text"] = text + delta
							applied = true
						}
					}
				}
			}
			if applied {
				slot[field] = responsesStringValue(slot[field]) + delta
				s.LastDeltaApplied = true
			}
		}
	case "response.function_call_arguments.delta":
		if hasIndex {
			d, _ := event["delta"].(string)
			s.arguments[idx] += d
		}
	case "response.function_call_arguments.done":
		if hasIndex {
			if a, ok := event["arguments"].(string); ok {
				s.arguments[idx] = a
			}
		}
	case "response.output_item.done":
		if hasIndex {
			if item, ok := event["item"].(map[string]any); ok {
				s.OutputItems[idx] = item
				if contentIndex, ok := s.outputContent[idx]; ok && contentIndex < len(s.Content) {
					s.Content[contentIndex]["item"] = item
				}
				if item["type"] == "function_call" {
					if args := responsesStringValue(item["arguments"]); args != "" {
						s.arguments[idx] = args
					}
				}
			}
		}
	case "response.completed", "response.done", "response.incomplete":
		s.Terminal = true
		resp, _ := event["response"].(map[string]any)
		if id, ok := resp["id"].(string); ok {
			s.ResponseID = id
		}
		s.StopReason = responsesStopReason(resp["status"])
		if usage, ok := resp["usage"].(map[string]any); ok {
			s.Usage = usage
		}
		if output, ok := resp["output"].([]any); ok {
			for i, raw := range output {
				if item, ok := raw.(map[string]any); ok {
					s.OutputItems[i] = item
				}
			}
		}
	case "response.failed", "error":
		s.Terminal = true
		s.Failure = responsesFailureMessage(event)
		if code, ok := event["code"].(string); ok && code != "" {
			s.ErrorCode = code
		}
		if response, ok := event["response"].(map[string]any); ok {
			if failure, ok := response["error"].(map[string]any); ok {
				if code, ok := failure["code"].(string); ok {
					s.ErrorCode = code
				}
			}
			if details, ok := response["incomplete_details"].(map[string]any); ok {
				if reason, ok := details["reason"].(string); ok && s.ErrorCode == "" {
					s.ErrorCode = reason
				}
			}
		}
	}
	return nil
}
func (s *ResponsesStreamState) slot(idx int, has bool) map[string]any {
	if !has && s.hasCurrentOutputIndex {
		idx = s.currentOutputIndex
		has = true
	}
	if has {
		if ci, ok := s.outputContent[idx]; ok && ci < len(s.Content) {
			return s.Content[ci]
		}
	}
	return nil
}
func responsesIndex(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n < 0 || n != float64(int64(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case json.Number:
		i, e := strconv.Atoi(string(n))
		return i, e == nil
	}
	return 0, false
}
func appendArray(m map[string]any, key string, value any) {
	a, _ := m[key].([]any)
	m[key] = append(a, value)
}
func appendPartText(item map[string]any, key, typ, delta string) bool {
	parts, _ := item[key].([]any)
	if len(parts) == 0 {
		return false
	}
	p, ok := parts[len(parts)-1].(map[string]any)
	if !ok {
		return false
	}
	expected, field := "output_text", "text"
	if typ == "response.refusal.delta" {
		expected, field = "refusal", "refusal"
	}
	if p["type"] == expected {
		if _, ok := p[field].(string); !ok {
			return false
		}
		p[field] = responsesStringValue(p[field]) + delta
		return true
	}
	return false
}
func responsesStringValue(v any) string { s, _ := v.(string); return s }
func responsesStopReason(v any) string {
	switch v {
	case "incomplete":
		return "length"
	case "completed", "in_progress", "queued", nil:
		return "stop"
	default:
		return "error"
	}
}
func responsesFailureMessage(event map[string]any) string {
	typ, _ := event["type"].(string)
	if typ == "error" {
		code, _ := event["code"].(string)
		message, _ := event["message"].(string)
		return fmt.Sprintf("Error Code %s: %s", code, message)
	}
	if resp, ok := event["response"].(map[string]any); ok {
		if rawError, present := resp["error"]; present {
			errObj, _ := rawError.(map[string]any)
			code, ok := errObj["code"].(string)
			if !ok {
				code = "unknown"
			}
			message, ok := errObj["message"].(string)
			if !ok {
				message = "no message"
			}
			return fmt.Sprintf("%s: %s", code, message)
		}
		if details, ok := resp["incomplete_details"].(map[string]any); ok {
			if reason, ok := details["reason"].(string); ok {
				return "incomplete: " + reason
			}
		}
	}
	return "Unknown error (no error details in response)"
}

// Finish enforces the xAI Responses protocol requirement for a terminal response event.
func (s *ResponsesStreamState) Finish(provider string) error {
	if provider == "xai" && !s.Terminal {
		return fmt.Errorf("xAI Responses stream ended before a terminal response event")
	}
	return nil
}

func parseResponsesSSEEvent(data string) (map[string]any, error) {
	parsed, err := ParseJSONWithRepair(data)
	if err != nil {
		input := data
		parsed = ParseStreamingJSON(&input)
	}
	event, ok := parsed.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid Responses event: expected object")
	}
	return event, nil
}
func (s *ResponsesStreamState) ConsumeJSON(data []byte) error {
	event, err := parseResponsesSSEEvent(string(data))
	if err != nil {
		return err
	}
	return s.HandleResponsesEvent(event)
}

// ResponsesStreamProcessor is the Responses event-to-assistant-message adapter. It keeps the
// provider's output item state while publishing the same incremental event stream as other providers.
type ResponsesStreamProcessor struct {
	model  Model
	output *shared.AssistantMessage
	writer *AssistantMessageEventWriter
	state  *ResponsesStreamState
}

func NewResponsesStreamProcessor(model Model, writer *AssistantMessageEventWriter) *ResponsesStreamProcessor {
	output := InitialAssistantMessage(model.Api, model.Provider, model.ID)
	return &ResponsesStreamProcessor{model: model, output: &output, writer: writer, state: NewResponsesStreamState()}
}
func (p *ResponsesStreamProcessor) Start()                           { p.push("start", map[string]any{"partial": p.partial()}) }
func (p *ResponsesStreamProcessor) Message() shared.AssistantMessage { return *p.output }
func (p *ResponsesStreamProcessor) push(kind string, fields map[string]any) {
	fields["type"] = kind
	raw, _ := json.Marshal(fields)
	p.writer.Push(shared.AssistantMessageEvent{Type: kind, Raw: raw})
}
func (p *ResponsesStreamProcessor) partial() shared.AssistantMessage {
	b, _ := json.Marshal(p.output)
	var m shared.AssistantMessage
	_ = json.Unmarshal(b, &m)
	return m
}
func (p *ResponsesStreamProcessor) emitDelta(kind string, index int, delta string) {
	p.push(kind, map[string]any{"contentIndex": uint64(index), "delta": delta, "partial": p.partial()})
}

func (p *ResponsesStreamProcessor) HandleEvent(event map[string]any) error {
	idxBefore, hasBefore := responsesIndex(event["output_index"])
	previousArgs := ""
	if hasBefore {
		previousArgs = p.state.arguments[idxBefore]
	}
	if err := p.state.HandleResponsesEvent(event); err != nil {
		return err
	}
	typ, _ := event["type"].(string)
	idx, has := responsesIndex(event["output_index"])
	if _, present := event["output_index"]; !present && p.state.hasCurrentOutputIndex {
		idx = p.state.currentOutputIndex
		has = true
	}
	item, _ := event["item"].(map[string]any)
	switch typ {
	case "response.created":
		if resp, ok := event["response"].(map[string]any); ok {
			if id, ok := resp["id"].(string); ok {
				p.output.ResponseID = stringPointer(id)
			}
		}
	case "response.output_item.added":
		if !has || item == nil {
			break
		}
		ci := len(p.output.Content)
		switch item["type"] {
		case "reasoning":
			p.output.Content = append(p.output.Content, shared.AssistantContentBlock{Type: "thinking", Thinking: &shared.ThinkingContent{}})
			p.push("thinking_start", map[string]any{"contentIndex": uint64(ci), "partial": p.partial()})
		case "message":
			p.output.Content = append(p.output.Content, shared.AssistantContentBlock{Type: "text", Text: &shared.TextContent{}})
			p.push("text_start", map[string]any{"contentIndex": uint64(ci), "partial": p.partial()})
		case "function_call":
			call := &shared.ToolCall{ID: responsesStringValue(item["call_id"]) + "|" + responsesStringValue(item["id"]), Name: responsesStringValue(item["name"]), Arguments: shared.NewOrderedObject()}
			p.output.Content = append(p.output.Content, shared.AssistantContentBlock{Type: "toolCall", ToolCall: call})
			p.push("toolcall_start", map[string]any{"contentIndex": uint64(ci), "partial": p.partial()})
		}
	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.output_text.delta", "response.refusal.delta":
		if !has || !p.state.LastDeltaApplied {
			break
		}
		ci, ok := p.state.outputContent[idx]
		if !ok || ci >= len(p.output.Content) {
			break
		}
		delta, _ := event["delta"].(string)
		block := p.output.Content[ci]
		if typ == "response.reasoning_summary_text.delta" || typ == "response.reasoning_text.delta" {
			if block.Thinking != nil {
				block.Thinking.Thinking += delta
				p.emitDelta("thinking_delta", ci, delta)
			}
		} else if block.Text != nil {
			block.Text.Text += delta
			p.emitDelta("text_delta", ci, delta)
		}
	case "response.reasoning_summary_part.done":
		if has {
			if ci, ok := p.state.outputContent[idx]; ok && ci < len(p.output.Content) && p.output.Content[ci].Thinking != nil {
				p.output.Content[ci].Thinking.Thinking += "\n\n"
				p.emitDelta("thinking_delta", ci, "\n\n")
			}
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		if !has {
			break
		}
		ci, ok := p.state.outputContent[idx]
		if !ok || ci >= len(p.output.Content) || p.output.Content[ci].ToolCall == nil {
			break
		}
		delta, _ := event["delta"].(string)
		if typ == "response.function_call_arguments.done" {
			full, _ := event["arguments"].(string)
			delta = ""
			if strings.HasPrefix(full, previousArgs) {
				delta = strings.TrimPrefix(full, previousArgs)
			}
		}
		p.setToolArgs(ci, p.state.arguments[idx])
		if delta != "" {
			p.emitDelta("toolcall_delta", ci, delta)
		}
	case "response.output_item.done":
		if item == nil {
			break
		}
		ci, ok := p.state.outputContent[idx]
		if !ok && item["type"] == "function_call" {
			argsText := responsesStringValue(item["arguments"])
			if argsText == "" {
				argsText = p.state.arguments[idx]
			}
			call := &shared.ToolCall{ID: responsesStringValue(item["call_id"]) + "|" + responsesStringValue(item["id"]), Name: responsesStringValue(item["name"]), Arguments: shared.NewOrderedObject()}
			p.output.Content = append(p.output.Content, shared.AssistantContentBlock{Type: "toolCall", ToolCall: call})
			ci = len(p.output.Content) - 1
			p.setToolArgs(ci, argsText)
			p.push("toolcall_end", map[string]any{"contentIndex": uint64(ci), "toolCall": call, "partial": p.partial()})
			break
		}
		if !ok || ci >= len(p.output.Content) {
			break
		}
		block := p.output.Content[ci]
		switch item["type"] {
		case "message":
			if block.Text == nil {
				break
			}
			text := responsesMessageText(item)
			block.Text.Text = text
			var phase *TextSignaturePhase
			if item["phase"] == "commentary" {
				v := TextSignatureCommentary
				phase = &v
			} else if item["phase"] == "final_answer" {
				v := TextSignatureFinalAnswer
				phase = &v
			}
			sig := EncodeTextSignatureV1(responsesStringValue(item["id"]), phase)
			block.Text.TextSignature = &sig
			p.push("text_end", map[string]any{"contentIndex": uint64(ci), "content": text, "partial": p.partial()})
		case "reasoning":
			if block.Thinking == nil {
				break
			}
			text := responsesReasoningText(item)
			if text == "" {
				text = block.Thinking.Thinking
			}
			block.Thinking.Thinking = text
			raw, _ := json.Marshal(item)
			signature := string(raw)
			block.Thinking.ThinkingSignature = &signature
			p.push("thinking_end", map[string]any{"contentIndex": uint64(ci), "content": text, "partial": p.partial()})
		case "function_call":
			if block.ToolCall == nil {
				break
			}
			p.setToolArgs(ci, p.state.arguments[idx])
			p.push("toolcall_end", map[string]any{"contentIndex": uint64(ci), "toolCall": block.ToolCall, "partial": p.partial()})
		}
	case "response.completed", "response.incomplete", "response.done":
		p.complete(event)
	case "response.failed", "error":
		var code *string
		if typ == "error" {
			if value, ok := event["code"].(string); ok {
				code = &value
			}
		} else if response, ok := event["response"].(map[string]any); ok {
			if failure, ok := response["error"].(map[string]any); ok {
				if value, ok := failure["code"].(string); ok {
					code = &value
				}
			}
			if code == nil {
				if details, ok := response["incomplete_details"].(map[string]any); ok {
					if value, ok := details["reason"].(string); ok {
						code = &value
					}
				}
			}
		}
		return &StreamFailureError{Message: p.state.Failure, Info: StreamFailureInfo{Kind: ClassifyStreamFailure(code, nil), ProviderErrorType: code}}
	}
	return nil
}

func (p *ResponsesStreamProcessor) setToolArgs(index int, raw string) {
	if p.output.Content[index].ToolCall == nil {
		return
	}
	if json.Valid([]byte(raw)) {
		parser := partialParser{chars: []rune(raw), ordered: true, preserveUnsigned: true}
		parser.skipWS()
		if parsed, err := parser.value(); err == nil {
			if value, ok := parsed.(*shared.OrderedObject); ok {
				p.output.Content[index].ToolCall.Arguments = *value
				return
			}
		}
	}
	parsed, err := parsePartialJSONMode(raw, true)
	if err != nil {
		parsed, err = parsePartialJSONMode(repairJSON(raw), true)
	}
	if err == nil {
		if value, ok := parsed.(*shared.OrderedObject); ok {
			p.output.Content[index].ToolCall.Arguments = *value
			return
		}
	} else {
		p.output.Content[index].ToolCall.Arguments = shared.NewOrderedObject()
	}
}

func (p *ResponsesStreamProcessor) settlePartialToolCalls() {
	for outputIndex, raw := range p.state.arguments {
		contentIndex, ok := p.state.outputContent[outputIndex]
		if ok && contentIndex < len(p.output.Content) && p.output.Content[contentIndex].ToolCall != nil {
			p.setToolArgs(contentIndex, raw)
		}
	}
}
func responsesMessageText(item map[string]any) string {
	parts, _ := item["content"].([]any)
	var b strings.Builder
	for _, v := range parts {
		m, _ := v.(map[string]any)
		if m["type"] == "output_text" {
			b.WriteString(responsesStringValue(m["text"]))
		} else {
			b.WriteString(responsesStringValue(m["refusal"]))
		}
	}
	return b.String()
}
func responsesReasoningText(item map[string]any) string {
	for _, key := range []string{"summary", "content"} {
		parts, _ := item[key].([]any)
		var texts []string
		for _, v := range parts {
			m, _ := v.(map[string]any)
			if text, ok := m["text"].(string); ok {
				texts = append(texts, text)
			}
		}
		if text := strings.Join(texts, "\n\n"); text != "" {
			return text
		}
	}
	return ""
}
func (p *ResponsesStreamProcessor) complete(event map[string]any) {
	resp, _ := event["response"].(map[string]any)
	if id, ok := resp["id"].(string); ok {
		p.output.ResponseID = &id
	}
	p.output.StopReason = shared.StopReason(responsesStopReason(resp["status"]))
	if p.output.StopReason == shared.StopReasonError {
		if status, ok := resp["status"].(string); ok {
			p.output.StopReasonRaw = &status
		}
	}
	if p.model.Provider == "xai" {
		p.restoreXAIReasoning(resp)
	}
	if usage, ok := resp["usage"].(map[string]any); ok {
		p.applyUsage(usage)
	}
	if p.output.StopReason == shared.StopReasonStop {
		for _, block := range p.output.Content {
			if block.ToolCall != nil {
				p.output.StopReason = shared.StopReasonToolUse
				break
			}
		}
	}
}
func (p *ResponsesStreamProcessor) restoreXAIReasoning(response map[string]any) {
	output, _ := response["output"].([]any)
	for _, raw := range output {
		item, ok := raw.(map[string]any)
		if !ok || item["type"] != "reasoning" {
			continue
		}
		encrypted := item["encrypted_content"]
		if encrypted == nil {
			continue
		}
		id := responsesStringValue(item["id"])
		for i := range p.output.Content {
			block := &p.output.Content[i]
			if block.Thinking == nil || block.Thinking.ThinkingSignature == nil {
				continue
			}
			var stored map[string]any
			if json.Unmarshal([]byte(*block.Thinking.ThinkingSignature), &stored) != nil || stored["id"] != id || stored["encrypted_content"] != nil {
				continue
			}
			stored["encrypted_content"] = encrypted
			b, _ := json.Marshal(stored)
			sig := string(b)
			block.Thinking.ThinkingSignature = &sig
		}
	}
}

func (p *ResponsesStreamProcessor) applyUsage(usage map[string]any) {
	in := responseUint(usage["input_tokens"])
	out := responseUint(usage["output_tokens"])
	detail, _ := usage["input_tokens_details"].(map[string]any)
	cached := responseUint(detail["cached_tokens"])
	write := responseUint(detail["cache_write_tokens"])
	if p.model.Api == "openai-codex-responses" {
		write = 0
	}
	input := in - min(in, cached)
	input -= min(input, write)
	p.output.Usage.Input = input
	p.output.Usage.Output = out
	p.output.Usage.CacheRead = cached
	p.output.Usage.CacheWrite = write
	p.output.Usage.TotalTokens = responseUint(usage["total_tokens"])
	var overrides *CostOverrides
	if write > 0 && p.model.Api != "openai-codex-responses" {
		details, _ := detail["cache_write_tokens_details"].(map[string]any)
		longTTL := responseUint(details["ttl_12h_tokens"])
		if longTTL > write {
			longTTL = write
		}
		share := float64(longTTL) / float64(write)
		blended := float64(p.model.Cost.Input) * (1.25 + (2.5-1.25)*share)
		overrides = &CostOverrides{CacheWrite: &blended}
	}
	CalculateCost(&p.model, &p.output.Usage, overrides)
}
func responseUint(v any) uint64 {
	switch n := v.(type) {
	case json.Number:
		value, err := strconv.ParseUint(string(n), 10, 64)
		if err != nil {
			return 0
		}
		return value
	case float64:
		if n >= 0 && n < 18446744073709551616 && n == float64(uint64(n)) {
			return uint64(n)
		}
	}
	return 0
}
func (p *ResponsesStreamProcessor) Finish() error { return p.state.Finish(p.model.Provider) }
func responsesMustJSON(v any) json.RawMessage     { b, _ := json.Marshal(v); return b }

// ResponsesRequest is the transport-independent request prepared by the OpenAI/Azure provider.
type ResponsesRequest struct {
	URL     string
	Headers map[string]string
	Params  map[string]any
	Hooks   ResponsesStreamHooks
}
type ResponsesStreamHooks struct {
	RequestServiceTier *string
	ResolveServiceTier func(response, request *string) *string
}

// StreamResponsesRequest sends a Responses request and forwards parsed SSE events to the writer.
func StreamResponsesRequest(model Model, options StreamOptions, request ResponsesRequest, writer *AssistantMessageEventWriter) (*shared.AssistantMessage, error) {
	params := request.Params
	if options.OnPayload != nil {
		raw, _ := json.Marshal(params)
		if next := options.OnPayload(raw, &model); next != nil {
			params = map[string]any{}
			if json.Unmarshal(*next, &params) != nil {
				return nil, fmt.Errorf("invalid modified Responses payload")
			}
		}
	}
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, request.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range request.Headers {
		req.Header.Set(k, v)
	}
	for k, v := range options.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	headers := map[string]string{}
	for k, values := range resp.Header {
		if len(values) > 0 {
			headers[k] = values[0]
		}
	}
	if options.OnResponse != nil {
		options.OnResponse(shared.ProviderResponse{Status: uint16(resp.StatusCode), Headers: headers}, &model)
	}
	processor := NewResponsesStreamProcessor(model, writer)
	var requestID *string
	if id := resp.Header.Get("x-request-id"); id != "" {
		requestID = &id
	}
	if resp.StatusCode >= 400 {
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		status := uint16(resp.StatusCode)
		providerError := ProviderErrorFromHTTPStatusBody(status, string(payload), headers)
		if providerError.HTTP != nil {
			providerError.HTTP.RequestID = requestID
		}
		err := &providerError
		processor.fail(err)
		return nil, err
	}
	processor.Start()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	var data strings.Builder
	process := func() error {
		raw := strings.TrimSpace(data.String())
		data.Reset()
		if raw == "" || raw == "[DONE]" {
			return nil
		}
		event, err := parseResponsesSSEEvent(raw)
		if err != nil {
			return err
		}
		return processor.HandleEvent(event)
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		if line == "" {
			if err := process(); err != nil {
				processor.fail(err)
				return nil, err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		processor.fail(err)
		return nil, err
	}
	if err := process(); err != nil {
		processor.fail(err)
		return nil, err
	}
	if err := processor.Finish(); err != nil {
		processor.fail(err)
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		processor.abort(err)
		return nil, err
	}
	if processor.output.StopReason == shared.StopReasonError {
		raw := processor.output.StopReasonRaw
		var code *string
		if raw != nil {
			code = raw
		}
		failure := &StreamFailureError{Message: "Responses stream ended with stop reason error", Info: StreamFailureInfo{Kind: ClassifyStreamFailure(code, nil), ProviderErrorType: code, RequestID: requestID}}
		processor.fail(failure)
		return nil, failure
	}
	return processor.finish(request.Hooks), nil
}
func (p *ResponsesStreamProcessor) abort(err error) {
	p.output.StopReason = shared.StopReasonAborted
	msg := err.Error()
	p.output.ErrorMessage = &msg
	p.writer.Push(shared.AssistantMessageEvent{Type: "error", Raw: responsesMustJSON(map[string]any{"type": "error", "reason": "aborted", "error": p.output})})
	p.writer.End(p.output)
}
func (p *ResponsesStreamProcessor) fail(err error) {
	p.settlePartialToolCalls()
	msg := err.Error()
	p.output.StopReason = shared.StopReasonError
	p.output.ErrorMessage = &msg
	p.writer.Push(shared.AssistantMessageEvent{Type: "error", Raw: responsesMustJSON(map[string]any{"type": "error", "reason": "error", "error": p.output})})
	p.writer.End(p.output)
}
func (p *ResponsesStreamProcessor) finish(hooks ResponsesStreamHooks) *shared.AssistantMessage {
	if p.output.StopReason == shared.StopReasonStop {
		for _, b := range p.output.Content {
			if b.ToolCall != nil {
				p.output.StopReason = shared.StopReasonToolUse
				break
			}
		}
	}
	if hooks.ResolveServiceTier != nil || hooks.RequestServiceTier != nil {
		var responseTier *string
		for i := len(p.state.Events) - 1; i >= 0; i-- {
			if p.state.Events[i]["type"] == "response.completed" || p.state.Events[i]["type"] == "response.done" || p.state.Events[i]["type"] == "response.incomplete" {
				if r, ok := p.state.Events[i]["response"].(map[string]any); ok {
					if tier, ok := r["service_tier"].(string); ok {
						responseTier = &tier
					}
				}
				break
			}
		}
		tier := responseTier
		if hooks.ResolveServiceTier != nil {
			tier = hooks.ResolveServiceTier(responseTier, hooks.RequestServiceTier)
		} else if tier == nil {
			tier = hooks.RequestServiceTier
		}
		if tier != nil {
			cost := map[string]float64{"input": float64(p.output.Usage.Cost.Input), "output": float64(p.output.Usage.Cost.Output), "cache_read": float64(p.output.Usage.Cost.CacheRead), "cache_write": float64(p.output.Usage.Cost.CacheWrite), "total": float64(p.output.Usage.Cost.Total)}
			ApplyServiceTierPricing(cost, p.model.ID, tier)
			p.output.Usage.Cost.Input = shared.JsNumber(cost["input"])
			p.output.Usage.Cost.Output = shared.JsNumber(cost["output"])
			p.output.Usage.Cost.CacheRead = shared.JsNumber(cost["cache_read"])
			p.output.Usage.Cost.CacheWrite = shared.JsNumber(cost["cache_write"])
			p.output.Usage.Cost.Total = shared.JsNumber(cost["total"])
		}
	}
	p.writer.Push(shared.AssistantMessageEvent{Type: "done", Raw: responsesMustJSON(struct {
		Type    string                   `json:"type"`
		Reason  DoneStopReason           `json:"reason"`
		Message *shared.AssistantMessage `json:"message"`
	}{"done", DoneReason(p.output.StopReason), p.output})})
	p.writer.End(p.output)
	return p.output
}

// OpenAIResponsesProvider owns the native OpenAI Responses API stream path.
type OpenAIResponsesProvider struct{}

func (OpenAIResponsesProvider) API() string { return APIOpenAIResponses }
func (p OpenAIResponsesProvider) Stream(model Model, input Context, options *StreamOptions) *AssistantMessageEventStream {
	return p.stream(model, input, options, nil)
}
func (p OpenAIResponsesProvider) StreamSimple(model Model, input Context, options *SimpleStreamOptions) *AssistantMessageEventStream {
	key := GetEnvAPIKey(model.Provider)
	if options != nil && options.Base.APIKey != nil && *options.Base.APIKey != "" {
		key = *options.Base.APIKey
	}
	if key == "" {
		return MissingAPIKeyEventStream(model.Api, &model)
	}
	base := BuildBaseOptions(model, options, &key)
	var reasoning *ModelThinkingLevel
	if options != nil && options.Reasoning != nil {
		clamped := ClampThinkingLevel(&model, *options.Reasoning)
		if clamped != ThinkingLevelOff {
			reasoning = &clamped
		}
	}
	return p.stream(model, input, &base, reasoning)
}
func (OpenAIResponsesProvider) stream(model Model, input Context, options *StreamOptions, reasoning *ModelThinkingLevel) *AssistantMessageEventStream {
	writer, reader := CreateAssistantMessageEventStream()
	base := StreamOptions{}
	if options != nil {
		base = *options
	}
	go runOpenAIResponses(model, input, base, reasoning, writer)
	return reader
}
func runOpenAIResponses(model Model, input Context, options StreamOptions, reasoning *ModelThinkingLevel, writer *AssistantMessageEventWriter) {
	key := GetEnvAPIKey(model.Provider)
	if options.APIKey != nil && *options.APIKey != "" {
		key = *options.APIKey
	}
	if key == "" {
		p := NewResponsesStreamProcessor(model, writer)
		p.fail(fmt.Errorf("No API key for provider: %s", model.Provider))
		return
	}
	apiCompat := GetOpenAIResponsesCompatibilityForModel(model)
	apiOptions := map[string]any{}
	if options.SessionID != nil {
		apiOptions["session_id"] = *options.SessionID
	}
	if options.Temperature != nil {
		apiOptions["temperature"] = *options.Temperature
	}
	if options.MaxTokens != nil {
		apiOptions["max_tokens"] = *options.MaxTokens
	}
	if options.ServiceTier != nil {
		apiOptions["service_tier"] = string(*options.ServiceTier)
	}
	var requestTier *string
	if options.ServiceTier != nil {
		v := string(*options.ServiceTier)
		requestTier = &v
	}
	if reasoning != nil {
		effort := string(*reasoning)
		if mapped, ok := model.ThinkingLevelMap[*reasoning]; ok && mapped != nil {
			effort = *mapped
		}
		apiOptions["reasoning"] = map[string]any{"effort": effort, "summary": "auto"}
	}
	retention := ResolveResponsesCacheRetention(options.CacheRetention)
	params := BuildOpenAIResponsesParamsForModel(model, input, apiOptions, retention, apiCompat)
	cacheSessionID := options.SessionID
	if retention == openaiResponsesRetentionNone {
		cacheSessionID = nil
	}
	headers := map[string]string{}
	for _, h := range BuildOpenAIResponsesHeaders(model.Provider, key, model.Headers, options.Headers, cacheSessionID, options.SessionID, apiCompat.SendSessionIDHeader) {
		headers[h[0]] = h[1]
	}
	req := ResponsesRequest{URL: ResponsesAPIBaseURL(model.BaseURL), Headers: headers, Params: params, Hooks: ResponsesStreamHooks{RequestServiceTier: requestTier}}
	_, err := StreamResponsesRequest(model, options, req, writer)
	if err != nil && !writer.IsDone() {
		p := NewResponsesStreamProcessor(model, writer)
		p.fail(err)
	}
}

func init() { RegisterAPIProvider(OpenAIResponsesProvider{}, "builtin") }
