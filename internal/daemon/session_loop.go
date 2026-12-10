package daemon

import (
	"context"
	"encoding/json"
	"maps"
	"sync"
	"sync/atomic"
)

// SessionSnapshot contains copied session fields. Callers must not mutate it.
type SessionSnapshot struct {
	ActiveSessionID            string
	Generation                 string
	LastEventSequence          uint64
	CWD                        string
	Busy                       bool
	Created                    bool
	Compacting                 bool
	SteeringCount              int
	FollowUpCount              int
	QueuedInputSuspended       bool
	ShutdownRequested          bool
	SessionFilePath            string
	SessionID, RuntimeKind     string
	Retrying, HasPendingWork   bool
	userBash                   *UserBash
	ActiveServiceTier          *string
	SteeringMode, FollowUpMode string
	AutoCompactionEnabled      bool
	ScopedModels               []json.RawMessage
	storeSlot                  *atomic.Pointer[sessionFileSnapshot]
	attachStore                *sessionFileSnapshot
	queueView                  *SessionActionSnapshot
	queuedBashCompletions      uint64
	stateChanged               <-chan struct{}
	activeAction               *SessionActionActive
	runningToolCalls           map[string]struct{}
	summary                    summaryCoreFacts
}

type sessionCommand struct {
	ctx   context.Context
	apply func(*SessionCore) error
	done  chan error
}

// sessionLoop serializes core commands. Guarded mode coordinates with legacy
// worker writers until they are moved into the loop.
type sessionLoop struct {
	commands   chan sessionCommand
	guard      func(func())
	stopped    chan struct{}
	snapshot   atomic.Pointer[SessionSnapshot]
	mu         sync.Mutex
	changed    chan struct{}
	queueCache sessionQueueCache
}

func newSessionLoop(ctx context.Context, core *SessionCore) *sessionLoop {
	return newGuardedSessionLoop(ctx, core, nil)
}

func newGuardedSessionLoop(ctx context.Context, core *SessionCore, guard func(func())) *sessionLoop {
	l := &sessionLoop{commands: make(chan sessionCommand), stopped: make(chan struct{}), changed: make(chan struct{}), guard: guard}
	if guard != nil {
		guard(func() { l.publish(core) })
	} else {
		l.publish(core)
	}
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
			var err error
			execute := func() { err = cmd.apply(core); l.publish(core) }
			if l.guard != nil {
				l.guard(execute)
			} else {
				execute()
			}
			cmd.done <- err
		}
	}
}

func snapshotSessionCore(core *SessionCore) *SessionSnapshot {
	if core == nil {
		return &SessionSnapshot{}
	}
	s := &SessionSnapshot{ActiveSessionID: core.ActiveSessionID, Generation: core.Generation, LastEventSequence: core.LastEventSequence, CWD: core.CWD, Busy: core.Busy, Created: core.Created, Compacting: core.Compacting, SteeringCount: len(core.steeringItems()), FollowUpCount: len(core.followUpItems()), QueuedInputSuspended: core.QueuedInputSuspended, ShutdownRequested: core.ShutdownRequested, ActiveServiceTier: cloneString(core.ActiveServiceTier), SteeringMode: core.SteeringMode, FollowUpMode: core.FollowUpMode, AutoCompactionEnabled: core.AutoCompactionEnabled}
	s.RuntimeKind, s.Retrying, s.HasPendingWork = core.RuntimeKind, core.RetryAbortRequested, len(core.PendingNextTurn) != 0
	s.runningToolCalls = maps.Clone(core.RunningToolCalls)
	s.summary = snapshotSummaryCore(core)
	if core.ScopedModels != nil {
		s.ScopedModels = make([]json.RawMessage, len(core.ScopedModels))
		for i, v := range core.ScopedModels {
			s.ScopedModels[i] = cloneRaw(v)
		}
	}
	if len(core.ActiveAction) > 0 {
		_ = json.Unmarshal(core.ActiveAction, &s.activeAction)
	}
	if core.Store != nil {
		s.SessionFilePath, s.SessionID = core.Store.Path, core.Store.Header.ID
		// The core snapshot holds only the store's independent atomic publisher.
		s.storeSlot = &core.Store.published
		s.attachStore = core.Store.publishedSnapshot()
	}
	return s
}

// sessionQueueCache belongs to the core's single writer. The immutable view is
// rebuilt only after a queue mutation or a core replacement.
type sessionQueueCache struct {
	owner           *SessionCore
	revision        uint64
	view            *SessionActionSnapshot
	bashCompletions uint64
}

func (cache *sessionQueueCache) viewFor(core *SessionCore) *SessionActionSnapshot {
	if core == nil {
		cache.owner, cache.view = nil, nil
		cache.bashCompletions = 0
		return nil
	}
	if cache.view == nil || cache.owner != core || cache.revision != core.queueRevision {
		view := sessionSnapshot(core)
		view.Active = nil
		cache.owner, cache.revision, cache.view = core, core.queueRevision, &view
		cache.bashCompletions = uint64(QueuedBashCompletionNotices(core))
	}
	return cache.view
}

// sessionActions returns detached wire data, leaving the cached queue view immutable.
func (s *SessionSnapshot) sessionActions() SessionActionSnapshot {
	result := SessionActionSnapshot{Steering: []string{}, FollowUps: []string{}}
	if s == nil {
		return result
	}
	if s.queueView != nil {
		result = *s.queueView
		result.Steering = append([]string{}, s.queueView.Steering...)
		result.FollowUps = append([]string{}, s.queueView.FollowUps...)
		result.RlmChildStatus.Steering = append([]int(nil), s.queueView.RlmChildStatus.Steering...)
		result.RlmChildStatus.FollowUp = append([]int(nil), s.queueView.RlmChildStatus.FollowUp...)
		result.InjectedPrompts.Steering = append([]int(nil), s.queueView.InjectedPrompts.Steering...)
		result.InjectedPrompts.FollowUp = append([]int(nil), s.queueView.InjectedPrompts.FollowUp...)
		result.InboxNotice.Steering = append([]int(nil), s.queueView.InboxNotice.Steering...)
		result.InboxNotice.FollowUp = append([]int(nil), s.queueView.InboxNotice.FollowUp...)
	}
	if s.activeAction != nil {
		active := *s.activeAction
		active.Label = cloneString(s.activeAction.Label)
		result.Active = &active
	}
	return result
}

func (s *SessionSnapshot) storeSnapshot() *sessionFileSnapshot {
	if s == nil || s.storeSlot == nil {
		return nil
	}
	return s.storeSlot.Load()
}

func (l *sessionLoop) publish(core *SessionCore) {
	snapshot := snapshotSessionCore(core)
	snapshot.queueView = l.queueCache.viewFor(core)
	snapshot.queuedBashCompletions = l.queueCache.bashCompletions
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
