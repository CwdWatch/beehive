package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
)

type inputPauseEntry struct{ ActiveSessionID, OwnerClientID, LeaseKey string }
type InputPauseTable struct {
	mu     sync.Mutex
	pauses map[string]inputPauseEntry
}
type PauseReleaseResult uint8

const (
	PauseReleased PauseReleaseResult = iota
	PauseUnknown
	PauseOwnedByAnotherClient
)

func (t *InputPauseTable) Paused() bool { t.mu.Lock(); defer t.mu.Unlock(); return len(t.pauses) > 0 }
func (t *InputPauseTable) Acquire(session, owner, lease string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pauses == nil {
		t.pauses = make(map[string]inputPauseEntry)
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
	return id
}
func (t *InputPauseTable) Release(id, owner, session string) PauseReleaseResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.pauses[id]
	if !ok {
		return PauseUnknown
	}
	if entry.OwnerClientID != owner || entry.ActiveSessionID != session {
		return PauseOwnedByAnotherClient
	}
	delete(t.pauses, id)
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
	return changed
}
func (t *InputPauseTable) Count() int { t.mu.Lock(); defer t.mu.Unlock(); return len(t.pauses) }
