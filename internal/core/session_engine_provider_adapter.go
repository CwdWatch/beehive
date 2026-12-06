package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/ai"
	"github.com/csmoke66/beehive/internal/types"
)

func JSONRoundTrip[T any, U any](value T) (U, bool) {
	var out U
	b, err := json.Marshal(value)
	if err != nil {
		return out, false
	}
	err = json.Unmarshal(b, &out)
	return out, err == nil
}

func MapThinkingLevel(v types.ModelThinkingLevel) agent.ThinkingLevel {
	return agent.ThinkingLevel(v)
}

func ModelThinkingLevel(v agent.ThinkingLevel) types.ModelThinkingLevel {
	return types.ModelThinkingLevel(v)
}

type ProviderTarget struct {
	APIKey      *string
	Model       types.Model
	ServiceTier *types.ServiceTier
	Headers     map[string]string
}

type LiveAuthResolver func(*types.Model) ResolvedRequestAuth

type ResolvedRequestAuth struct {
	OK           bool
	APIKey       *string
	Headers      map[string]string
	Error        *string
	RequestModel *types.Model
}

type ProviderTargetSlot struct {
	sync.RWMutex
	Value *ProviderTarget
}

func (s *ProviderTargetSlot) get() (ProviderTarget, error) {
	if s == nil {
		return ProviderTarget{}, errors.New("provider target not set before the first stream")
	}
	s.RLock()
	defer s.RUnlock()
	if s.Value == nil {
		return ProviderTarget{}, errors.New("provider target not set before the first stream")
	}
	return *s.Value, nil
}

func SwitchableStreamFn(slot *ProviderTargetSlot) agent.StreamFn {
	return switchableStreamFn(slot, nil)
}

func SwitchableStreamFnWithLiveAuth(slot *ProviderTargetSlot, resolver LiveAuthResolver) agent.StreamFn {
	return switchableStreamFn(slot, resolver)
}

type turnProviderTargetKey struct{}

// WithTurnProviderTarget sets the serving target for a turn without changing its session slot.
func WithTurnProviderTarget(ctx context.Context, target ProviderTarget) context.Context {
	return context.WithValue(ctx, turnProviderTargetKey{}, target)
}

func switchableStreamFn(slot *ProviderTargetSlot, resolver LiveAuthResolver) agent.StreamFn {
	return func(ctx context.Context, _ agent.Model, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		target, routed := ctx.Value(turnProviderTargetKey{}).(ProviderTarget)
		if !routed {
			var err error
			target, err = slot.get()
			if err != nil {
				return nil, err
			}
		}
		if resolver != nil {
			resolvedCh := make(chan ResolvedRequestAuth, 1)
			resolveModel, ok := JSONRoundTrip[types.Model, types.Model](target.Model)
			if !ok {
				resolveModel = target.Model
			}
			go func() {
				var resolved ResolvedRequestAuth
				defer func() {
					if panicValue := recover(); panicValue != nil {
						message := fmt.Sprintf("request auth resolution failed: %v", panicValue)
						resolved = ResolvedRequestAuth{Error: &message}
					}
					resolvedCh <- resolved
				}()
				resolved = resolver(&resolveModel)
			}()
			select {
			case <-ctx.Done():
				if o.Signal.IsAborted() {
					return nil, agent.AbortedErrorValue()
				}
				return nil, ctx.Err()
			case <-o.Signal.Aborted():
				return nil, agent.AbortedErrorValue()
			case resolved := <-resolvedCh:
				if o.Signal.IsAborted() {
					return nil, agent.AbortedErrorValue()
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if !resolved.OK {
					if resolved.Error != nil {
						return nil, errors.New(*resolved.Error)
					}
					return nil, errors.New("request auth resolution failed")
				}
				target.APIKey = resolved.APIKey
				target.Headers = resolved.Headers
				if resolved.RequestModel != nil {
					target.Model = *resolved.RequestModel
				}
			}
		}
		return streamOnce(ctx, target.Model, target.APIKey, target.ServiceTier, target.Headers, c, o)
	}
}

func StreamOnce(model types.Model, key *string, tier *types.ServiceTier, headers map[string]string, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
	return streamOnce(o.Signal.Context(), model, key, tier, headers, c, o)
}

func streamOnce(parent context.Context, model types.Model, key *string, tier *types.ServiceTier, headers map[string]string, c agent.LlmContext, o agent.StreamRequestOptions) (agent.ModelStream, error) {
	if parent == nil {
		parent = context.Background()
	}
	messages := make([]types.Message, 0, len(c.Messages))
	for _, message := range c.Messages {
		if converted, ok := JSONRoundTrip[agent.AgentMessage, types.Message](message); ok {
			messages = append(messages, converted)
		}
	}
	tools := make([]types.Tool, 0, len(c.Tools))
	for _, tool := range c.Tools {
		if converted, ok := JSONRoundTrip[agent.ToolDefinition, types.Tool](tool); ok {
			tools = append(tools, converted)
		}
	}
	systemPrompt := c.SystemPrompt
	tailContext := c.TailContext
	if model.Api != "openai-codex-responses" && model.Api != "openai-responses" && tailContext != nil {
		if systemPrompt == nil {
			systemPrompt = tailContext
		} else {
			combined := *systemPrompt + "\n\n" + *tailContext
			systemPrompt = &combined
		}
		tailContext = nil
	}
	aiContext := types.Context{SystemPrompt: systemPrompt, Messages: messages, Tools: tools}

	var transport *types.Transport
	if o.Transport != nil {
		converted := types.Transport(*o.Transport)
		transport = &converted
	}
	var mergedHeaders map[string]string
	if headers != nil || o.Headers != nil {
		mergedHeaders = make(map[string]string, len(headers)+len(o.Headers))
		for name, value := range headers {
			mergedHeaders[name] = value
		}
		for name, value := range o.Headers {
			mergedHeaders[name] = value
		}
	}
	var onPayload ai.OnPayloadHook
	if o.OnPayload != nil {
		onPayload = agentPayloadHookToAI(o.OnPayload)
	}
	var onResponse ai.OnResponseHook
	if o.OnResponse != nil {
		onResponse = agentResponseHookToAI(o.OnResponse)
	}
	reasoning := types.ModelThinkingLevel(o.Reasoning)
	streamContext, cancelStream := context.WithCancel(parent)
	stopSignal := context.AfterFunc(o.Signal.Context(), cancelStream)
	cancel := func() {
		stopSignal()
		cancelStream()
	}
	streamOptions := ai.SimpleStreamOptions{
		Base: ai.StreamOptions{
			Temperature: o.Temperature,
			MaxTokens:   o.MaxTokens,
			Signal:      streamContext,
			APIKey:      key,
			Transport:   transport,
			ServiceTier: tier,
			SessionID:   o.SessionID,
			TailContext: tailContext,
			OnPayload:   onPayload,
			OnResponse:  onResponse,
			Headers:     mergedHeaders,
		},
		Reasoning: &reasoning,
	}
	stream, err := ai.StreamSimple(&model, &aiContext, &streamOptions)
	if err != nil {
		cancel()
		return nil, err
	}
	if stream == nil {
		cancel()
		return nil, errors.New("provider returned no stream")
	}

	events := agent.NewEventStream()
	go func() {
		defer cancel()
		for {
			providerEvent, ok := stream.NextEventContext(streamContext)
			if !ok {
				break
			}
			event, err := convertStreamEvent(providerEvent)
			if err != nil {
				events.End(nil, err)
				return
			}
			events.Push(*event)
		}
		result := stream.ResultContext(streamContext)
		if result == nil {
			if o.Signal.IsAborted() {
				events.End(nil, agent.AbortedErrorValue())
			} else if err := parent.Err(); err != nil {
				events.End(nil, err)
			} else {
				events.End(nil, errors.New("provider stream ended without result"))
			}
			return
		}
		converted, ok := JSONRoundTrip[types.AssistantMessage, agent.AssistantMessage](*result)
		if !ok {
			events.End(nil, errors.New("assistant wire shape mismatch"))
			return
		}
		events.End(&converted, nil)
	}()
	return &adapterModelStream{events: events, cancel: cancel}, nil
}
func agentPayloadHookToAI(hook agent.OnPayloadHook) ai.OnPayloadHook {
	return func(payload json.RawMessage, model *types.Model) *json.RawMessage {
		if model == nil {
			return &payload
		}
		agentModel, ok := JSONRoundTrip[types.Model, agent.Model](*model)
		if !ok {
			return &payload
		}
		var value any
		if err := json.Unmarshal(payload, &value); err != nil {
			return &payload
		}
		replacement, replace := hook(value, agentModel)
		if !replace {
			return nil
		}
		encoded, err := json.Marshal(replacement)
		if err != nil {
			return &payload
		}
		result := json.RawMessage(encoded)
		return &result
	}
}

func agentResponseHookToAI(hook agent.OnResponseHook) ai.OnResponseHook {
	return func(response types.ProviderResponse, model *types.Model) {
		if model == nil {
			return
		}
		agentModel, ok := JSONRoundTrip[types.Model, agent.Model](*model)
		if !ok {
			return
		}
		var headers map[string]string
		if response.Headers != nil {
			headers = make(map[string]string, len(response.Headers))
			for name, value := range response.Headers {
				headers[name] = value
			}
		}
		hook(agent.ProviderResponse{Status: response.Status, Headers: headers}, agentModel)
	}
}

type providerStreamEventFields struct {
	ContentIndex *uint64                 `json:"contentIndex"`
	Delta        *string                 `json:"delta"`
	Content      *string                 `json:"content"`
	Partial      *agent.AssistantMessage `json:"partial"`
	ToolCall     *agent.ToolCall         `json:"toolCall"`
	Reason       *agent.StopReason       `json:"reason"`
	Message      *agent.AssistantMessage `json:"message"`
	Error        *agent.AssistantMessage `json:"error"`
}

func requireProviderEventField[T any](eventType, field string, value *T) (*T, error) {
	if value == nil {
		return nil, fmt.Errorf("provider event %q is missing %s", eventType, field)
	}
	return value, nil
}

func convertStreamEvent(event types.AssistantMessageEvent) (*agent.AssistantMessageEvent, error) {
	var fields providerStreamEventFields
	if err := json.Unmarshal(event.Raw, &fields); err != nil {
		return nil, fmt.Errorf("decode provider event %q: %w", event.Type, err)
	}
	contentIndex := func() (int, error) {
		index, err := requireProviderEventField(event.Type, "contentIndex", fields.ContentIndex)
		if err != nil {
			return 0, err
		}
		return int(*index), nil
	}
	partial := func() (*agent.AssistantMessage, error) {
		return requireProviderEventField(event.Type, "partial", fields.Partial)
	}
	delta := func() (string, error) {
		value, err := requireProviderEventField(event.Type, "delta", fields.Delta)
		if err != nil {
			return "", err
		}
		return *value, nil
	}
	switch event.Type {
	case "start":
		message, err := partial()
		if err != nil {
			return nil, err
		}
		return &agent.AssistantMessageEvent{Kind: "start", Partial: message}, nil
	case "text_start", "thinking_start", "toolcall_start":
		index, err := contentIndex()
		if err != nil {
			return nil, err
		}
		message, err := partial()
		if err != nil {
			return nil, err
		}
		kind := "textStart"
		if event.Type == "thinking_start" {
			kind = "thinkingStart"
		} else if event.Type == "toolcall_start" {
			kind = "toolCallStart"
		}
		return &agent.AssistantMessageEvent{Kind: kind, ContentIndex: index, Partial: message}, nil
	case "text_delta", "thinking_delta", "toolcall_delta":
		index, err := contentIndex()
		if err != nil {
			return nil, err
		}
		text, err := delta()
		if err != nil {
			return nil, err
		}
		message, err := partial()
		if err != nil {
			return nil, err
		}
		kind := "textDelta"
		if event.Type == "thinking_delta" {
			kind = "thinkingDelta"
		} else if event.Type == "toolcall_delta" {
			kind = "toolCallDelta"
		}
		return &agent.AssistantMessageEvent{Kind: kind, ContentIndex: index, Delta: text, Partial: message}, nil
	case "text_end", "thinking_end":
		index, err := contentIndex()
		if err != nil {
			return nil, err
		}
		content, err := requireProviderEventField(event.Type, "content", fields.Content)
		if err != nil {
			return nil, err
		}
		message, err := partial()
		if err != nil {
			return nil, err
		}
		kind := "thinkingEnd"
		if event.Type == "text_end" {
			kind = "textEnd"
			return &agent.AssistantMessageEvent{Kind: kind, ContentIndex: index, Content: *content, Partial: message}, nil
		}
		return &agent.AssistantMessageEvent{Kind: kind, ContentIndex: index, Partial: message}, nil
	case "toolcall_end":
		index, err := contentIndex()
		if err != nil {
			return nil, err
		}
		toolCall, err := requireProviderEventField(event.Type, "toolCall", fields.ToolCall)
		if err != nil {
			return nil, err
		}
		message, err := partial()
		if err != nil {
			return nil, err
		}
		return &agent.AssistantMessageEvent{Kind: "toolCallEnd", ContentIndex: index, ToolCall: toolCall, Partial: message}, nil
	case "done":
		message, err := requireProviderEventField(event.Type, "message", fields.Message)
		if err != nil {
			return nil, err
		}
		reason := fields.Reason
		if reason == nil {
			reason = &message.StopReason
		}
		if *reason != agent.StopReasonStop && *reason != agent.StopReasonLength && *reason != agent.StopReasonToolUse {
			return nil, fmt.Errorf("provider event %q has invalid reason %q", event.Type, *reason)
		}
		return &agent.AssistantMessageEvent{Kind: "done", Reason: *reason, Message: message}, nil
	case "error":
		reason, err := requireProviderEventField(event.Type, "reason", fields.Reason)
		if err != nil {
			return nil, err
		}
		if *reason != agent.StopReasonError && *reason != agent.StopReasonAborted {
			return nil, fmt.Errorf("provider event %q has invalid reason %q", event.Type, *reason)
		}
		message, err := requireProviderEventField(event.Type, "error", fields.Error)
		if err != nil {
			return nil, err
		}
		return &agent.AssistantMessageEvent{Kind: "error", Reason: *reason, Error: message}, nil
	default:
		return nil, fmt.Errorf("unsupported provider event type %q", event.Type)
	}
}

type adapterModelStream struct {
	events *agent.EventStream
	cancel func()
	once   sync.Once
}

func (s *adapterModelStream) NextEvent(ctx context.Context) (*agent.AssistantMessageEvent, error) {
	return s.events.NextEvent(ctx)
}

func (s *adapterModelStream) Result() (agent.AssistantMessage, error) {
	return s.events.Result()
}

func (s *adapterModelStream) Close() {
	s.once.Do(s.cancel)
	s.events.Close()
}

func RealStreamFn(key *string, model types.Model) agent.StreamFn {
	slot := &ProviderTargetSlot{Value: &ProviderTarget{APIKey: key, Model: model}}
	return SwitchableStreamFn(slot)
}
