package daemon

import (
	"context"
	"sync"
	"sync/atomic"
)

// SessionSnapshot contains copied session fields. Callers must not mutate it.
type SessionSnapshot struct {
	ActiveSessionID      string
	CWD                  string
	Busy                 bool
	Created              bool
	Compacting           bool
	SteeringCount        int
	FollowUpCount        int
	QueuedInputSuspended bool
	ShutdownRequested    bool
	SessionFilePath      string
	storeSlot            *atomic.Pointer[sessionFileSnapshot]
}

type sessionCommand struct {
	ctx   context.Context
	apply func(*SessionCore) error
	done  chan error
}

// sessionLoop owns its core; its caller must not access the core after construction.
type sessionLoop struct {
	commands chan sessionCommand
	stopped  chan struct{}
	snapshot atomic.Pointer[SessionSnapshot]
	mu       sync.Mutex
	changed  chan struct{}
}

func newSessionLoop(ctx context.Context, core *SessionCore) *sessionLoop {
	l := &sessionLoop{commands: make(chan sessionCommand), stopped: make(chan struct{}), changed: make(chan struct{})}
	l.publish(core)
	go l.run(ctx, core)
	return l
}

func (l *sessionLoop) run(ctx context.Context, core *SessionCore) {
	defer close(l.stopped)
	for {
		select {
		case <-ctx.Done():
			return
		case cmd := <-l.commands:
			if err := cmd.ctx.Err(); err != nil {
				cmd.done <- err
				continue
			}
			err := cmd.apply(core)
			l.publish(core)
			cmd.done <- err
		}
	}
}

func snapshotSessionCore(core *SessionCore) *SessionSnapshot {
	if core == nil {
		return &SessionSnapshot{}
	}
	s := &SessionSnapshot{ActiveSessionID: core.ActiveSessionID, CWD: core.CWD, Busy: core.Busy, Created: core.Created, Compacting: core.Compacting, SteeringCount: len(core.steeringItems()), FollowUpCount: len(core.followUpItems()), QueuedInputSuspended: core.QueuedInputSuspended, ShutdownRequested: core.ShutdownRequested}
	if core.Store != nil {
		s.SessionFilePath = core.Store.Path
		// The core snapshot holds only the store's independent atomic publisher.
		s.storeSlot = &core.Store.published
	}
	return s
}

func (s *SessionSnapshot) storeSnapshot() *sessionFileSnapshot {
	if s == nil || s.storeSlot == nil {
		return nil
	}
	return s.storeSlot.Load()
}

func (l *sessionLoop) publish(core *SessionCore) {
	snapshot := snapshotSessionCore(core)
	l.mu.Lock()
	l.snapshot.Store(snapshot)
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
}

// Do serializes a mutation. Once accepted, it waits for the mutation's result even
// if ctx is cancelled, so callers never mistake a committed change for a failure.
func (l *sessionLoop) Do(ctx context.Context, fn func(*SessionCore) error) error {
	cmd := sessionCommand{ctx: ctx, apply: fn, done: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-l.stopped:
		return context.Canceled
	case l.commands <- cmd:
	}
	return <-cmd.done
}

// Snapshot returns the latest published state without waiting for a command.
func (l *sessionLoop) Snapshot() *SessionSnapshot { return l.snapshot.Load() }

// WaitFor returns when pred matches a published snapshot or the context ends.
func (l *sessionLoop) WaitFor(ctx context.Context, pred func(*SessionSnapshot) bool) error {
	for {
		l.mu.Lock()
		snapshot := l.Snapshot()
		changed := l.changed
		l.mu.Unlock()
		if pred(snapshot) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-l.stopped:
			return context.Canceled
		case <-changed:
		}
	}
}
