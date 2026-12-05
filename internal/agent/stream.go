package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

type AssistantMessageEvent struct {
	Kind         string
	ContentIndex int
	Delta        string
	Content      string
	Partial      *AssistantMessage
	ToolCall     *ToolCall
	Reason       StopReason
	Message      *AssistantMessage
	Error        *AssistantMessage
}

func (e AssistantMessageEvent) TerminalMessage() *AssistantMessage {
	switch e.Kind {
	case "done":
		return e.Message
	case "error":
		return e.Error
	default:
		return nil
	}
}
func (e AssistantMessageEvent) IsDelta() bool {
	switch e.Kind {
	case "textStart", "textDelta", "textEnd", "thinkingStart", "thinkingDelta", "thinkingEnd", "toolCallStart", "toolCallDelta", "toolCallEnd":
		return true
	default:
		return false
	}
}

type ToolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}
type LlmContext struct {
	SystemPrompt *string          `json:"systemPrompt,omitempty"`
	Messages     []AgentMessage   `json:"messages"`
	TailContext  *string          `json:"tailContext,omitempty"`
	Tools        []ToolDefinition `json:"tools"`
}
type ProviderResponse struct {
	Status  uint16
	Headers map[string]string
}
type OnPayloadHook func(payload any, model Model) (replacement any, replace bool)
type OnResponseHook func(response ProviderResponse, model Model)
type StreamRequestOptions struct {
	APIKey      *string
	SessionID   *string
	Transport   *Transport
	ServiceTier *ServiceTier
	Temperature *float64
	MaxTokens   *uint64
	Reasoning   ThinkingLevel
	Signal      AbortSignal
	Headers     map[string]string
	OnPayload   OnPayloadHook
	OnResponse  OnResponseHook
}
type StreamFn func(context.Context, Model, LlmContext, StreamRequestOptions) (ModelStream, error)
type ModelStream interface {
	NextEvent(context.Context) (*AssistantMessageEvent, error)
	Result() (AssistantMessage, error)
	Close()
}
type EventStream struct {
	mu           sync.Mutex
	events       []AssistantMessageEvent
	closed       bool
	result       *AssistantMessage
	err          error
	wake         chan struct{}
	done         chan struct{}
	resultReady  chan struct{}
	doneClosed   bool
	resultClosed bool
}

func NewEventStream() *EventStream {
	return &EventStream{wake: make(chan struct{}, 1), done: make(chan struct{}), resultReady: make(chan struct{})}
}
func (s *EventStream) signalEvent() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *EventStream) setResultLocked(message AssistantMessage) {
	if s.result != nil {
		return
	}
	copyMessage := cloneAssistantMessage(message)
	s.result = &copyMessage
	if !s.resultClosed {
		close(s.resultReady)
		s.resultClosed = true
	}
}
func (s *EventStream) Push(event AssistantMessageEvent) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	if terminal := event.TerminalMessage(); terminal != nil {
		s.setResultLocked(*terminal)
	}
	s.events = append(s.events, event)
	s.mu.Unlock()
	s.signalEvent()
	return true
}
func (s *EventStream) End(message *AssistantMessage, err error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.err = err
	if message != nil {
		s.setResultLocked(*message)
	}
	if !s.doneClosed {
		close(s.done)
		s.doneClosed = true
	}
	s.mu.Unlock()
	s.signalEvent()
}
func (s *EventStream) NextEvent(ctx context.Context) (*AssistantMessageEvent, error) {
	for {
		s.mu.Lock()
		if len(s.events) > 0 {
			event := s.events[0]
			s.events[0] = AssistantMessageEvent{}
			s.events = s.events[1:]
			s.mu.Unlock()
			return &event, nil
		}
		if s.closed {
			s.mu.Unlock()
			return nil, nil
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
func (s *EventStream) Result() (AssistantMessage, error) {
	select {
	case <-s.resultReady:
	case <-s.done:
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.result != nil {
		return cloneAssistantMessage(*s.result), nil
	}
	if s.err != nil {
		return AssistantMessage{}, s.err
	}
	return AssistantMessage{}, errors.New("Assistant message event stream ended without a terminal done/error event")
}
func (s *EventStream) Close() { s.End(nil, errors.New("stream closed")) }
func cloneAssistantMessage(message AssistantMessage) AssistantMessage {
	copyMessage := message
	copyMessage.Content = cloneAssistantContent(message.Content)
	copyMessage.Diagnostics = append([]AssistantMessageDiagnostic(nil), message.Diagnostics...)
	if message.ResponseModel != nil {
		v := *message.ResponseModel
		copyMessage.ResponseModel = &v
	}
	if message.ResponseID != nil {
		v := *message.ResponseID
		copyMessage.ResponseID = &v
	}
	if message.StopReasonRaw != nil {
		v := *message.StopReasonRaw
		copyMessage.StopReasonRaw = &v
	}
	if message.ErrorMessage != nil {
		v := *message.ErrorMessage
		copyMessage.ErrorMessage = &v
	}
	return copyMessage
}

func cloneAssistantMessageEvent(event AssistantMessageEvent) AssistantMessageEvent {
	if event.Partial != nil {
		v := cloneAssistantMessage(*event.Partial)
		event.Partial = &v
	}
	if event.Message != nil {
		v := cloneAssistantMessage(*event.Message)
		event.Message = &v
	}
	if event.Error != nil {
		v := cloneAssistantMessage(*event.Error)
		event.Error = &v
	}
	if event.ToolCall != nil {
		v := *event.ToolCall
		v.Arguments = append(json.RawMessage(nil), v.Arguments...)
		if v.ThoughtSignature != nil {
			sig := *v.ThoughtSignature
			v.ThoughtSignature = &sig
		}
		event.ToolCall = &v
	}
	return event
}

func NewLlmContext() LlmContext {
	return LlmContext{Messages: []AgentMessage{}, Tools: []ToolDefinition{}}
}
func DefaultStreamRequestOptions() StreamRequestOptions {
	return StreamRequestOptions{Reasoning: ThinkingOff, Signal: Never()}
}
func (o StreamRequestOptions) String() string {
	key := "<unset>"
	if o.APIKey != nil {
		key = "<set>"
	}
	return fmt.Sprintf("StreamRequestOptions{temperature:%v,max_tokens:%v,reasoning:%v,session_id:%v,transport:%v,service_tier:%v,api_key:%s,headers:%v,on_payload:%t,on_response:%t}", o.Temperature, o.MaxTokens, o.Reasoning, o.SessionID, o.Transport, o.ServiceTier, key, o.Headers, o.OnPayload != nil, o.OnResponse != nil)
}
