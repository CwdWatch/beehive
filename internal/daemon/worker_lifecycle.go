package daemon

import (
	"context"
	"errors"
	"sync"
)

func (w *Worker) HandleAbortBash() DaemonResponse {
	const command = "abort_bash"
	if err := w.requireCreated(command); err != nil {
		return responseFailure(nil, command, err.Error(), nil)
	}
	if w.userBash != nil {
		w.userBash.Abort()
	}
	return responseSuccess(nil, command, nil)
}

func (w *Worker) requireCreated(command string) error {
	if w == nil || w.Core == nil {
		return errors.New("Session is still initializing")
	}
	core := w.Snapshot()
	if !core.Created {
		return errors.New("Session is still initializing")
	}
	if core.ShutdownRequested {
		return errors.New("Session is shutting down")
	}
	return nil
}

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

// WaitForIdle waits until no turn is active and the input lanes are empty or parked.
func (w *Worker) WaitForIdle(ctx context.Context) error {
	if w == nil || w.Core == nil {
		return nil
	}
	for {
		w.Mu.Lock()
		core := w.Core
		idle := !core.Busy && (len(core.Steering) == 0 && len(core.FollowUp) == 0 || core.QueuedInputSuspended)
		changed := w.stateChanged
		w.Mu.Unlock()
		if idle {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// HandleWaitForIdle waits for active and queued worker input to settle.
func (w *Worker) HandleWaitForIdle(ctx context.Context) DaemonResponse {
	if err := w.WaitForIdle(ctx); err != nil {
		return responseFailure(nil, "wait_for_idle", err.Error(), nil)
	}
	return responseSuccess(nil, "wait_for_idle", nil)
}
