package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
)

type inputPauseEntry struct{ ActiveSessionID, OwnerClientID, LeaseKey string }
type InputPauseTable struct {
	mu      sync.Mutex
	pauses  map[string]inputPauseEntry
	changed chan struct{}
}
type PauseReleaseResult uint8

const (
	PauseReleased PauseReleaseResult = iota
	PauseUnknown
	PauseOwnedByAnotherClient
	PauseOwnedByAnotherSession
)

func (t *InputPauseTable) Paused() bool { t.mu.Lock(); defer t.mu.Unlock(); return len(t.pauses) > 0 }
func (t *InputPauseTable) signalLocked() {
	if t.changed == nil {
		t.changed = make(chan struct{})
		return
	}
	close(t.changed)
	t.changed = make(chan struct{})
}

// WaitUntilOpen parks queued work until every external and internal pause lease is released.
func (t *InputPauseTable) WaitUntilOpen(ctx context.Context) error {
	for {
		t.mu.Lock()
		if len(t.pauses) == 0 {
			t.mu.Unlock()
			return nil
		}
		if t.changed == nil {
			t.changed = make(chan struct{})
		}
		changed := t.changed
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// HoldQueuedWorkPause installs a unique internal lease which parks queued work until Close.
func (t *InputPauseTable) HoldQueuedWorkPause(purpose string) *QueuedWorkPause {
	id := t.Acquire("internal", INTERNAL_PAUSE_OWNER, purpose+"-"+randomPauseID())
	return &QueuedWorkPause{table: t, pauseID: id}
}

const INTERNAL_PAUSE_OWNER = "internal"

type QueuedWorkPause struct {
	table   *InputPauseTable
	pauseID string
	once    sync.Once
}

func (p *QueuedWorkPause) Close() {
	if p != nil && p.table != nil {
		p.once.Do(func() { p.table.Release(p.pauseID, INTERNAL_PAUSE_OWNER, "internal") })
	}
}
func randomPauseID() string { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func (t *InputPauseTable) Acquire(session, owner, lease string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pauses == nil {
		t.pauses = make(map[string]inputPauseEntry)
	}
	if t.changed == nil {
		t.changed = make(chan struct{})
	}
	for id, e := range t.pauses {
		if e.ActiveSessionID == session && e.OwnerClientID == owner && e.LeaseKey == lease {
			return id
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	id := hex.EncodeToString(b[:])
	t.pauses[id] = inputPauseEntry{session, owner, lease}
	t.signalLocked()
	return id
}
func (t *InputPauseTable) Release(id, owner, session string) PauseReleaseResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.pauses[id]
	if !ok {
		return PauseUnknown
	}
	if entry.OwnerClientID != owner {
		return PauseOwnedByAnotherClient
	}
	if entry.ActiveSessionID != session {
		return PauseOwnedByAnotherSession
	}
	delete(t.pauses, id)
	t.signalLocked()
	return PauseReleased
}
func (t *InputPauseTable) ReleaseAllForOwner(owner string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	changed := false
	for id, e := range t.pauses {
		if e.OwnerClientID == owner {
			delete(t.pauses, id)
			changed = true
		}
	}
	if changed {
		t.signalLocked()
	}
	return changed
}
func (t *InputPauseTable) Count() int { t.mu.Lock(); defer t.mu.Unlock(); return len(t.pauses) }
