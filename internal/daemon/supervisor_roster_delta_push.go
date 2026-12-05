package daemon

import (
	"bytes"
	"encoding/json"
	"sync"
)

// RosterPublication tracks the last value sent for each agent and suppresses
// unchanged mutations. Its lock must cover comparison and update to preserve order.
type RosterPublication struct {
	mu   sync.Mutex
	last map[string]json.RawMessage
}

// Filter returns changed entries and removals that alter the subscriber-visible roster.
func (p *RosterPublication) Filter(changed map[string]json.RawMessage, removed []string) (map[string]json.RawMessage, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = make(map[string]json.RawMessage)
	}
	out := make(map[string]json.RawMessage)
	for id, raw := range changed {
		var compact bytes.Buffer
		if json.Compact(&compact, raw) == nil {
			raw = append(json.RawMessage(nil), compact.Bytes()...)
		}
		if old, ok := p.last[id]; !ok || !jsonValuesEqual(old, raw) {
			out[id] = raw
			p.last[id] = append(json.RawMessage(nil), raw...)
		}
	}
	kept := make([]string, 0, len(removed))
	for _, id := range removed {
		if _, ok := p.last[id]; ok {
			delete(p.last, id)
			kept = append(kept, id)
		}
	}
	return out, kept
}

// RebaseAndPublish updates the baseline for replay-style seeded roster pushes,
// without suppressing an identical frame at this call site.
func (p *RosterPublication) RebaseAndPublish(changed map[string]json.RawMessage, removed []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = make(map[string]json.RawMessage)
	}
	for id, raw := range changed {
		p.last[id] = append(json.RawMessage(nil), raw...)
	}
	for _, id := range removed {
		delete(p.last, id)
	}
}

func (s *Supervisor) publishOutbound(routing ClientRouting, payload json.RawMessage) {
	s.clientEventHub().broadcastOutbound(routing, payload)
}
