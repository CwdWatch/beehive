package agent

import (
	"context"
	"errors"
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
	if e.Kind == "done" {
		return e.Message
	}
	if e.Kind == "error" {
		return e.Error
	}
	return nil
}
func (e AssistantMessageEvent) IsDelta() bool {
	switch e.Kind {
	case "textStart", "textDelta", "textEnd", "thinkingStart", "thinkingDelta", "thinkingEnd", "toolCallStart", "toolCallDelta", "toolCallEnd":
		return true
	}
	return false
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
}
type ModelStream interface {
	NextEvent(context.Context) (*AssistantMessageEvent, error)
	Result() (AssistantMessage, error)
	Close()
}
type EventStream struct {
	events chan AssistantMessageEvent
	done   chan struct{}
	mu     sync.Mutex
	result *AssistantMessage
	err    error
	closed bool
}

func NewEventStream() *EventStream {
	return &EventStream{events: make(chan AssistantMessageEvent, 64), done: make(chan struct{})}
}
func (s *EventStream) Push(e AssistantMessageEvent) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.events <- e
	return true
}
func (s *EventStream) End(message *AssistantMessage, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.result = message
	s.err = err
	close(s.events)
	close(s.done)
}
func (s *EventStream) NextEvent(ctx context.Context) (*AssistantMessageEvent, error) {
	select {
	case e, ok := <-s.events:
		if !ok {
			return nil, nil
		}
		return &e, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func (s *EventStream) Result() (AssistantMessage, error) {
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return AssistantMessage{}, s.err
	}
	if s.result == nil {
		return AssistantMessage{}, errors.New("stream ended without a result")
	}
	return *s.result, nil
}
func (s *EventStream) Close() { s.End(nil, errors.New("stream closed")) }
