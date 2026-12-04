package daemon

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

type AuthOutcome uint8

const (
	AuthAuthenticated AuthOutcome = iota
	AuthFailed
)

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
	ch := make(chan OutboundFrame, 4096)
	p.mu.Lock()
	p.subscribers[ch] = struct{}{}
	p.mu.Unlock()
	return ch
}
func (p *EventPump) Send(frame OutboundFrame) {
	p.mu.Lock()
	defer p.mu.Unlock()
	frame.Seq = p.next.Add(1)
	for ch := range p.subscribers {
		select {
		case ch <- frame:
		default:
		}
	}
}
func (p *EventPump) CurrentSeq() uint64 { return p.next.Load() }

// MarshalOutboundFrame creates the JSON payload for an outbound event.
func MarshalOutboundFrame(value any) ([]byte, error) { return json.Marshal(value) }
