package daemon

import (
	"encoding/json"
	"sync"
	"sync/atomic"
)

// GoalStateSnapshot is the goal projection used by daemon event deduplication.
type GoalStateSnapshot struct {
	GoalID     string          `json:"goalId"`
	Status     string          `json:"status"`
	Projection string          `json:"-"`
	Payload    json.RawMessage `json:"-"`
}

// GoalEventSink emits a goal-state update. Returning false stops forwarding.
type GoalEventSink func(json.RawMessage) bool

// GoalUpdatePublisher suppresses unchanged states and seeds an idle baseline silently.
type GoalUpdatePublisher struct {
	mu   sync.Mutex
	last *GoalStateSnapshot
}

// Publish emits changed active/terminal states; an initial idle state only seeds dedupe.
func (p *GoalUpdatePublisher) Publish(state GoalStateSnapshot, emit GoalEventSink) bool {
	p.mu.Lock()
	if p.last != nil && p.last.GoalID == state.GoalID && p.last.Status == state.Status && p.last.Projection == state.Projection {
		p.mu.Unlock()
		return true
	}
	initialIdle := p.last == nil && state.Status == "idle"
	replaced := p.last != nil && p.last.GoalID != state.GoalID
	copy := state
	p.last = &copy
	p.mu.Unlock()
	if initialIdle {
		return true
	}
	if !emit(state.Payload) {
		return false
	}
	_ = replaced // caller retires any old-goal wake when replacing its identity.
	return true
}

// PendingContinuation is a per-mint guard; stale queued work clears only its own handle.
type PendingContinuation struct{ pending atomic.Bool }

func (p *PendingContinuation) Arm() bool     { return p.pending.CompareAndSwap(false, true) }
func (p *PendingContinuation) Release()      { p.pending.Store(false) }
func (p *PendingContinuation) Pending() bool { return p.pending.Load() }
