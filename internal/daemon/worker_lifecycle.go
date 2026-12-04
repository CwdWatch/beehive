package daemon

import (
	"context"
	"sync"
)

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

// activeLifecycle classifies session visibility from runtime identity, transcript state, and activity.
func activeLifecycle(runtimeKind string, messageless, busy bool) string {
	if runtimeKind == "subagent" || !messageless || busy {
		return "live"
	}
	return "draft"
}
