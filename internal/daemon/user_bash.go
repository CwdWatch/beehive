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
	running atomic.Bool
	awaited atomic.Int64
	mu      sync.Mutex
	cancels []context.CancelFunc
	changed chan struct{}
}

func NewUserBash() *UserBash        { return &UserBash{changed: make(chan struct{})} }
func (b *UserBash) signal()         { close(b.changed); b.changed = make(chan struct{}) }
func (b *UserBash) IsRunning() bool { return b.running.Load() || b.awaited.Load() > 0 }
func (b *UserBash) Claim() (context.Context, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.running.CompareAndSwap(false, true) {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancels = append(b.cancels, cancel)
	return ctx, true
}
func (b *UserBash) Release() { b.running.Store(false); b.mu.Lock(); b.signal(); b.mu.Unlock() }

type AwaitedBashRun struct {
	owner   *UserBash
	Context context.Context
	cancel  context.CancelFunc
	once    sync.Once
}

func (b *UserBash) BeginAwaited() *AwaitedBashRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	b.cancels = append(b.cancels, cancel)
	b.awaited.Add(1)
	return &AwaitedBashRun{owner: b, Context: ctx, cancel: cancel}
}
func (r *AwaitedBashRun) Close() {
	r.once.Do(func() { r.cancel(); r.owner.awaited.Add(-1); r.owner.mu.Lock(); r.owner.signal(); r.owner.mu.Unlock() })
}
func (b *UserBash) Abort() {
	b.mu.Lock()
	cancels := append([]context.CancelFunc(nil), b.cancels...)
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
