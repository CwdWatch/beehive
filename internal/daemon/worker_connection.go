package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

type AuthOutcome uint8

const (
	AuthAuthenticated AuthOutcome = iota
	AuthFailed
)

var errWorkerAuthenticationFailed = errors.New("Worker authentication failed")

// AuthenticateWorkerPayload validates the supervisor's first worker_auth request.
func AuthenticateWorkerPayload(config WorkerConfig, payload json.RawMessage) error {
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return errWorkerAuthenticationFailed
	}
	var token string
	if json.Unmarshal(fields["token"], &token) != nil || token == "" || token != config.Token {
		return errWorkerAuthenticationFailed
	}
	var generation *string
	if json.Unmarshal(fields["supervisorGeneration"], &generation) != nil || generation == nil {
		return errWorkerAuthenticationFailed
	}
	var pid uint64
	if json.Unmarshal(fields["supervisorPid"], &pid) != nil || pid == 0 {
		return errWorkerAuthenticationFailed
	}
	var socket *string
	if json.Unmarshal(fields["supervisorSocketPath"], &socket) != nil || socket == nil {
		return errWorkerAuthenticationFailed
	}
	if raw, ok := fields["workerInstanceId"]; ok && !bytes.Equal(raw, []byte("null")) {
		var instance string
		if json.Unmarshal(raw, &instance) != nil {
			return errWorkerAuthenticationFailed
		}
		if instance != "" && instance != config.WorkerInstanceID {
			return errWorkerAuthenticationFailed
		}
	}
	return nil
}

type OutboundFrame struct {
	Payload      []byte
	OutboundType string
	Seq          uint64
}

func SessionEventFrame(payload []byte) OutboundFrame {
	return OutboundFrame{Payload: payload, OutboundType: "session_event"}
}
func SideQuestionEventFrame(payload []byte) OutboundFrame {
	return OutboundFrame{Payload: payload, OutboundType: "side_question_event"}
}
func HeartbeatsChangedFrame() OutboundFrame {
	return OutboundFrame{Payload: []byte(`{"type":"heartbeats_changed"}`), OutboundType: "heartbeats_changed"}
}

type EventPump struct {
	mu          sync.Mutex
	next        atomic.Uint64
	subscribers map[chan OutboundFrame]struct{}
}

func NewEventPump() *EventPump { return &EventPump{subscribers: make(map[chan OutboundFrame]struct{})} }
func (p *EventPump) Subscribe() <-chan OutboundFrame {
	ch, _, _ := p.SubscribeFrom()
	return ch
}

// SubscribeFrom atomically registers a receiver and returns the first sequence
// it can observe. A response gate below entrySeq is already satisfied.
func (p *EventPump) SubscribeFrom() (<-chan OutboundFrame, uint64, func()) {
	ch := make(chan OutboundFrame, 4096)
	p.mu.Lock()
	entrySeq := p.next.Load() + 1
	p.subscribers[ch] = struct{}{}
	p.mu.Unlock()
	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.subscribers, ch)
			p.mu.Unlock()
		})
	}
	return ch, entrySeq, unsubscribe
}
func (p *EventPump) Send(frame OutboundFrame) {
	p.mu.Lock()
	defer p.mu.Unlock()
	frame.Payload = append([]byte(nil), frame.Payload...)
	frame.Seq = p.next.Add(1)
	for ch := range p.subscribers {
		select {
		case ch <- frame:
		default:
		}
	}
}
func (p *EventPump) CurrentSeq() uint64 { return p.next.Load() }

const flushClosed = ^uint64(0)

type ConnectionSink struct {
	mu       sync.Mutex
	cond     *sync.Cond
	entrySeq uint64
	flushed  uint64
	closed   bool
}

func NewConnectionSink(entrySeq uint64) *ConnectionSink {
	sink := &ConnectionSink{entrySeq: entrySeq}
	sink.cond = sync.NewCond(&sink.mu)
	return sink
}
func (s *ConnectionSink) MarkFlushed(seq uint64) {
	s.mu.Lock()
	if seq > s.flushed {
		s.flushed = seq
	}
	s.cond.Broadcast()
	s.mu.Unlock()
}
func (s *ConnectionSink) MarkClosed() {
	s.mu.Lock()
	s.closed = true
	s.cond.Broadcast()
	s.mu.Unlock()
}
func (s *ConnectionSink) WaitFlushedFor(gate uint64, timeout time.Duration) bool {
	if gate < s.entrySeq {
		return true
	}
	deadline := time.Now().Add(timeout)
	timer := time.AfterFunc(timeout, func() { s.mu.Lock(); s.cond.Broadcast(); s.mu.Unlock() })
	defer timer.Stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed && s.flushed < gate && time.Now().Before(deadline) {
		s.cond.Wait()
	}
	return s.flushed >= gate
}

func (s *ConnectionSink) WaitFlushed(gate uint64) {
	if gate < s.entrySeq {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for !s.closed && s.flushed < gate {
		s.cond.Wait()
	}
}

// MarshalOutboundFrame creates the JSON payload for an outbound event.
func MarshalOutboundFrame(value any) ([]byte, error) { return json.Marshal(value) }
