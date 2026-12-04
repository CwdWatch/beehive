package ai

import "sync"

// AssistantMessageEventStream is a thread-safe asynchronous event queue paired with a writer.
type AssistantMessageEventStream struct {
	mu        sync.Mutex
	queue     []any
	closed    bool
	notify    chan struct{}
	result    any
	hasResult bool
}
type AssistantMessageEventWriter struct{ stream *AssistantMessageEventStream }

func NewAssistantMessageEventStream() (*AssistantMessageEventWriter, *AssistantMessageEventStream) {
	s := &AssistantMessageEventStream{notify: make(chan struct{}, 1)}
	return &AssistantMessageEventWriter{stream: s}, s
}
func CreateAssistantMessageEventStream() (*AssistantMessageEventWriter, *AssistantMessageEventStream) {
	return NewAssistantMessageEventStream()
}
func (w *AssistantMessageEventWriter) Push(event any) {
	s := w.stream
	s.mu.Lock()
	if !s.closed {
		s.queue = append(s.queue, event)
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}
func (w *AssistantMessageEventWriter) End(result any) {
	s := w.stream
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.result = result
		s.hasResult = result != nil
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}
func (w *AssistantMessageEventWriter) IsDone() bool {
	s := w.stream
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}
func (s *AssistantMessageEventStream) NextEvent() (any, bool) {
	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			e := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			return e, true
		}
		if s.closed {
			s.mu.Unlock()
			return nil, false
		}
		s.mu.Unlock()
		<-s.notify
	}
}
func (s *AssistantMessageEventStream) Collect() []any {
	out := []any{}
	for {
		e, ok := s.NextEvent()
		if !ok {
			return out
		}
		out = append(out, e)
	}
}
func (s *AssistantMessageEventStream) Result() any {
	for {
		s.mu.Lock()
		if s.hasResult {
			r := s.result
			s.mu.Unlock()
			return r
		}
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return nil
		}
		<-s.notify
	}
}
