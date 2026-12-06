package daemon

import (
	"encoding/json"
	"sync"
	"time"
)

const UpdateFlushInterval = 50 * time.Millisecond

type pendingStreamUpdate struct {
	message     json.RawMessage
	kind, delta string
	sequence    uint64
}

// TurnStreamCoalescer preserves event ordering while collapsing streamed snapshots.
type TurnStreamCoalescer struct {
	mu                          sync.Mutex
	activeSessionID, generation string
	pending                     *pendingStreamUpdate
	closed                      bool
}

func NewTurnStreamCoalescer(activeSessionID, generation string) *TurnStreamCoalescer {
	return &TurnStreamCoalescer{activeSessionID: activeSessionID, generation: generation}
}

func (c *TurnStreamCoalescer) ParkUpdate(message AssistantSnapshot, kind, delta string, sequence uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	wire := message.IntoWire()
	if len(wire) == 0 {
		return false
	}
	if c.pending != nil && c.pending.kind == kind {
		c.pending.delta += delta
		c.pending.message = wire
		c.pending.sequence = sequence
	} else {
		c.pending = &pendingStreamUpdate{wire, kind, delta, sequence}
	}
	return true
}

func (c *TurnStreamCoalescer) SendDirect(payloads [][]byte, events *EventPump) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushLocked(events)
	for _, payload := range payloads {
		events.Send(SessionEventFrame(payload))
	}
}
func (c *TurnStreamCoalescer) FlushPending(events *EventPump) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	c.flushLocked(events)
	return true
}
func (c *TurnStreamCoalescer) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.pending = nil
}
func (c *TurnStreamCoalescer) flushLocked(events *EventPump) {
	p := c.pending
	if p == nil {
		return
	}
	c.pending = nil
	var message any
	if json.Unmarshal(p.message, &message) != nil {
		return
	}
	event := map[string]any{"type": "message_update", "message": message}
	if p.kind != "" {
		stream := map[string]any{"type": p.kind}
		if p.delta != "" {
			stream["delta"] = p.delta
		}
		event["assistantMessageEvent"] = stream
	}
	seq := p.sequence
	generation := c.generation
	meta := CreateDaemonEventMeta(c.activeSessionID, seq, nil, &generation)
	payload, err := json.Marshal(map[string]any{"type": "session_event", "activeSessionId": c.activeSessionID, "event": event, "meta": meta})
	if err == nil {
		events.Send(SessionEventFrame(payload))
	}
}
