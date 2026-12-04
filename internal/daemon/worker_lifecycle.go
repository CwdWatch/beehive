package daemon

import (
	"context"
	"sync"
)

// IdleGate broadcasts state transitions to waiters. A waiter can cancel without
// leaving a goroutine behind; SetIdle(true) releases every registered waiter.
type IdleGate struct {
	mu   sync.Mutex
	cond *sync.Cond
	idle bool
}

func NewIdleGate() *IdleGate { gate := &IdleGate{}; gate.cond = sync.NewCond(&gate.mu); return gate }
func (g *IdleGate) SetIdle(idle bool) {
	g.mu.Lock()
	g.idle = idle
	if idle {
		g.cond.Broadcast()
	}
	g.mu.Unlock()
}
func (g *IdleGate) Wait(ctx context.Context) bool {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			g.mu.Lock()
			g.cond.Broadcast()
			g.mu.Unlock()
		case <-done:
		}
	}()
	defer close(done)
	g.mu.Lock()
	defer g.mu.Unlock()
	for !g.idle && ctx.Err() == nil {
		g.cond.Wait()
	}
	return ctx.Err() == nil
}

// SessionWorkState captures the flags that gate runtime retirement.
type SessionWorkState struct{ Busy, Compacting bool }

func (s SessionWorkState) Settled() bool { return !s.Busy && !s.Compacting }
func (s SessionWorkState) Idle(steering, followUps int, inputPaused bool) bool {
	return !s.Busy && ((steering == 0 && followUps == 0) || inputPaused)
}

// SessionWorkGate parks until both turn and compaction work have settled.
type SessionWorkGate struct {
	mu      sync.Mutex
	state   SessionWorkState
	changed chan struct{}
}

func NewSessionWorkGate() *SessionWorkGate { return &SessionWorkGate{changed: make(chan struct{})} }
func (g *SessionWorkGate) Set(state SessionWorkState) {
	g.mu.Lock()
	g.state = state
	close(g.changed)
	g.changed = make(chan struct{})
	g.mu.Unlock()
}
func (g *SessionWorkGate) WaitSettled(ctx context.Context) bool {
	for {
		g.mu.Lock()
		if g.state.Settled() {
			g.mu.Unlock()
			return true
		}
		changed := g.changed
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
}

// activeLifecycle classifies session visibility from runtime identity, transcript state, and activity.
func activeLifecycle(runtimeKind string, messageless, busy bool) string {
	if runtimeKind == "subagent" || !messageless || busy {
		return "live"
	}
	return "draft"
}
