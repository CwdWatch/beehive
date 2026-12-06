package ai

import (
	"context"
	"encoding/json"
	"github.com/csmoke66/beehive/internal/types"
	"sync"
	"time"
)

type AssistantMessageEventExt struct{ Event types.AssistantMessageEvent }

func (e AssistantMessageEventExt) EventType() string { return e.Event.Type }
func (e AssistantMessageEventExt) IsTerminal() bool {
	return e.Event.Type == "done" || e.Event.Type == "error"
}
func (e AssistantMessageEventExt) TerminalMessage() *types.AssistantMessage {
	if !e.IsTerminal() {
		return nil
	}
	k := "message"
	if e.Event.Type == "error" {
		k = "error"
	}
	return eventMessage(e.Event, k)
}
func (e AssistantMessageEventExt) Partial() *types.AssistantMessage {
	k := "partial"
	if e.Event.Type == "done" {
		k = "message"
	}
	if e.Event.Type == "error" {
		k = "error"
	}
	return eventMessage(e.Event, k)
}
func (e AssistantMessageEventExt) ContentIndex() *uint64 {
	var v struct {
		ContentIndex *uint64 `json:"contentIndex"`
	}
	_ = json.Unmarshal(e.Event.Raw, &v)
	return v.ContentIndex
}
func (e AssistantMessageEventExt) Delta() *string {
	if e.Event.Type != "text_delta" && e.Event.Type != "thinking_delta" && e.Event.Type != "toolcall_delta" {
		return nil
	}
	var v struct {
		Delta *string `json:"delta"`
	}
	_ = json.Unmarshal(e.Event.Raw, &v)
	return v.Delta
}
func eventMessage(e types.AssistantMessageEvent, key string) *types.AssistantMessage {
	var v map[string]json.RawMessage
	var m types.AssistantMessage
	if json.Unmarshal(e.Raw, &v) != nil || json.Unmarshal(v[key], &m) != nil {
		return nil
	}
	return &m
}

type eventStreamState struct {
	done     bool
	queue    []types.AssistantMessageEvent
	resolved *types.AssistantMessage
	notify   chan struct{}
}
type AssistantMessageEventWriter struct{ shared *eventStreamShared }
type AssistantMessageEventStream struct{ shared *eventStreamShared }
type eventStreamShared struct {
	mu    sync.Mutex
	state eventStreamState
}

func NewAssistantMessageEventStream() (*AssistantMessageEventWriter, *AssistantMessageEventStream) {
	s := &eventStreamShared{state: eventStreamState{notify: make(chan struct{})}}
	return &AssistantMessageEventWriter{s}, &AssistantMessageEventStream{s}
}
func CreateAssistantMessageEventStream() (*AssistantMessageEventWriter, *AssistantMessageEventStream) {
	return NewAssistantMessageEventStream()
}
func (s *eventStreamShared) wake() {
	close(s.state.notify)
	s.state.notify = make(chan struct{})
}
func (w *AssistantMessageEventWriter) Push(e types.AssistantMessageEvent) {
	s := w.shared
	s.mu.Lock()
	if !s.state.done {
		s.state.queue = append(s.state.queue, e)
		if (AssistantMessageEventExt{Event: e}).IsTerminal() {
			s.state.done = true
			if m := (AssistantMessageEventExt{Event: e}).TerminalMessage(); m != nil && s.state.resolved == nil {
				s.state.resolved = m
			}
		}
		s.wake()
	}
	s.mu.Unlock()
}
func (w *AssistantMessageEventWriter) End(m *types.AssistantMessage) {
	s := w.shared
	s.mu.Lock()
	s.state.done = true
	if m != nil && s.state.resolved == nil {
		s.state.resolved = m
	}
	s.wake()
	s.mu.Unlock()
}
func (w *AssistantMessageEventWriter) IsDone() bool {
	s := w.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.done
}
func (s *AssistantMessageEventStream) NextEvent() (types.AssistantMessageEvent, bool) {
	for {
		s.shared.mu.Lock()
		st := &s.shared.state
		if len(st.queue) > 0 {
			e := st.queue[0]
			st.queue = st.queue[1:]
			s.shared.mu.Unlock()
			return e, true
		}
		done := st.done
		notify := st.notify
		s.shared.mu.Unlock()
		if done {
			return types.AssistantMessageEvent{}, false
		}
		<-notify
	}
}
func (s *AssistantMessageEventStream) NextEventContext(ctx context.Context) (types.AssistantMessageEvent, bool) {
	for {
		s.shared.mu.Lock()
		st := &s.shared.state
		if len(st.queue) > 0 {
			e := st.queue[0]
			st.queue = st.queue[1:]
			s.shared.mu.Unlock()
			return e, true
		}
		done := st.done
		notify := st.notify
		s.shared.mu.Unlock()
		if done {
			return types.AssistantMessageEvent{}, false
		}
		select {
		case <-notify:
		case <-ctx.Done():
			return types.AssistantMessageEvent{}, false
		}
	}
}
func (s *AssistantMessageEventStream) Collect() []types.AssistantMessageEvent {
	out := []types.AssistantMessageEvent{}
	for {
		e, ok := s.NextEvent()
		if !ok {
			return out
		}
		out = append(out, e)
	}
}
func (s *AssistantMessageEventStream) Result() *types.AssistantMessage {
	for {
		s.shared.mu.Lock()
		m := s.shared.state.resolved
		done := s.shared.state.done
		notify := s.shared.state.notify
		s.shared.mu.Unlock()
		if m != nil || done {
			return m
		}
		<-notify
	}
}
func (s *AssistantMessageEventStream) ResultContext(ctx context.Context) *types.AssistantMessage {
	for {
		s.shared.mu.Lock()
		m := s.shared.state.resolved
		done := s.shared.state.done
		notify := s.shared.state.notify
		s.shared.mu.Unlock()
		if m != nil || done {
			return m
		}
		select {
		case <-notify:
		case <-ctx.Done():
			return nil
		}
	}
}
func (s *AssistantMessageEventStream) Wait() (*types.AssistantMessage, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	return s.ResultContext(ctx), nil
}
func (s *AssistantMessageEventStream) Close() {
	s.shared.mu.Lock()
	s.shared.state.done = true
	s.shared.wake()
	s.shared.mu.Unlock()
}
func (s *AssistantMessageEventStream) CollectContext(ctx context.Context) []types.AssistantMessageEvent {
	out := []types.AssistantMessageEvent{}
	for {
		e, ok := s.NextEventContext(ctx)
		if !ok {
			return out
		}
		out = append(out, e)
	}
}
func (s *AssistantMessageEventStream) Done() <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		for {
			s.shared.mu.Lock()
			done := s.shared.state.done
			notify := s.shared.state.notify
			s.shared.mu.Unlock()
			if done {
				close(ch)
				return
			}
			<-notify
		}
	}()
	return ch
}
func (s *AssistantMessageEventStream) IsDone() bool {
	s.shared.mu.Lock()
	defer s.shared.mu.Unlock()
	return s.shared.state.done
}
func (s *AssistantMessageEventStream) WaitUntilDone(ctx context.Context) bool {
	select {
	case <-s.Done():
		return true
	case <-ctx.Done():
		return false
	}
}

func InitialAssistantMessage(api, provider, modelID string) types.AssistantMessage {
	return types.AssistantMessage{Content: []types.AssistantContentBlock{}, Api: api, Provider: provider, Model: modelID, Usage: types.Usage{}, StopReason: types.StopReasonStop, Timestamp: uint64(time.Now().UnixMilli()), Rest: types.NewOrderedObject()}
}
func FailedAssistantMessageEventStream(api string, model *types.Model, errorMessage string) *AssistantMessageEventStream {
	w, r := NewAssistantMessageEventStream()
	msg := InitialAssistantMessage(api, model.Provider, model.ID)
	msg.StopReason = types.StopReasonError
	msg.ErrorMessage = &errorMessage
	raw, _ := json.Marshal(map[string]any{"type": "error", "reason": "error", "error": msg})
	w.Push(types.AssistantMessageEvent{Type: "error", Raw: raw})
	w.End(&msg)
	return r
}
func MissingAPIKeyEventStream(api string, model *types.Model) *AssistantMessageEventStream {
	return FailedAssistantMessageEventStream(api, model, "No API key for provider: "+model.Provider)
}
