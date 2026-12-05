package daemon

import (
	"context"
	"sync"
	"sync/atomic"
)

const DefaultBashMaxBytes = 50 * 1024
const StreamBashMaxBytes = 2 * DefaultBashMaxBytes
const DefaultBashMaxLines = 2000

type UserBash struct {
	running   atomic.Bool
	awaited   atomic.Int64
	mu        sync.Mutex
	nextID    uint64
	runningID uint64
	cancels   map[uint64]context.CancelFunc
	changed   chan struct{}
}

func NewUserBash() *UserBash {
	return &UserBash{changed: make(chan struct{}), cancels: make(map[uint64]context.CancelFunc)}
}
func (b *UserBash) signal()         { close(b.changed); b.changed = make(chan struct{}) }
func (b *UserBash) IsRunning() bool { return b.running.Load() || b.awaited.Load() > 0 }
func (b *UserBash) newContextLocked() (context.Context, context.CancelFunc, uint64) {
	b.nextID++
	ctx, cancel := context.WithCancel(context.Background())
	b.cancels[b.nextID] = cancel
	return ctx, cancel, b.nextID
}
func (b *UserBash) Claim() (context.Context, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running.CompareAndSwap(false, true) {
		return nil, false
	}
	ctx, _, id := b.newContextLocked()
	b.runningID = id
	return ctx, true
}
func (b *UserBash) Release() {
	b.mu.Lock()
	delete(b.cancels, b.runningID)
	b.runningID = 0
	b.running.Store(false)
	b.signal()
	b.mu.Unlock()
}

type AwaitedBashRun struct {
	owner   *UserBash
	Context context.Context
	cancel  context.CancelFunc
	id      uint64
	once    sync.Once
}

func (b *UserBash) BeginAwaited() *AwaitedBashRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel, id := b.newContextLocked()
	b.awaited.Add(1)
	return &AwaitedBashRun{owner: b, Context: ctx, cancel: cancel, id: id}
}
func (r *AwaitedBashRun) Close() {
	r.once.Do(func() {
		r.owner.mu.Lock()
		delete(r.owner.cancels, r.id)
		r.owner.awaited.Add(-1)
		r.owner.signal()
		r.owner.mu.Unlock()
	})
}
func (b *UserBash) Abort() {
	b.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(b.cancels))
	for _, cancel := range b.cancels {
		cancels = append(cancels, cancel)
	}
	b.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}
func (b *UserBash) AbortAndSettle(ctx context.Context) bool {
	b.Abort()
	for b.IsRunning() {
		b.mu.Lock()
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
	return true
}
