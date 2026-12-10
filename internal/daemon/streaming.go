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
}

// TurnStreamCoalescer collapses streamed snapshots before they are sequenced.
type TurnStreamCoalescer struct {
	mu         sync.Mutex
	generation string
	pending    *pendingStreamUpdate
	closed     bool
}

func NewTurnStreamCoalescer(generation string) *TurnStreamCoalescer {
	return &TurnStreamCoalescer{generation: generation}
}

func (c *TurnStreamCoalescer) ParkUpdate(message AssistantSnapshot, kind, delta string) bool {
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
	} else {
		c.pending = &pendingStreamUpdate{message: wire, kind: kind, delta: delta}
	}
	return true
}

func (c *TurnStreamCoalescer) takePending() (json.RawMessage, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, false, nil
	}
	p := c.pending
	if p == nil {
		return nil, true, nil
	}
	c.pending = nil
	var message any
	if err := json.Unmarshal(p.message, &message); err != nil {
		return nil, true, err
	}
	event := map[string]any{"type": "message_update", "message": message}
	if p.kind != "" {
		stream := map[string]any{"type": p.kind}
		if p.delta != "" {
			stream["delta"] = p.delta
		}
		event["assistantMessageEvent"] = stream
	}
	payload, err := json.Marshal(event)
	return payload, true, err
}

func (c *TurnStreamCoalescer) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.pending = nil
}
