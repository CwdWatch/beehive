package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"sync/atomic"
)

type ClientConnectionState struct {
	connectionID     string
	pauseEpoch       atomic.Uint64
	mu               sync.Mutex
	detaching        map[string]struct{}
	PromptAdmissions PromptAdmissionTable
}

func NewClientConnectionState() *ClientConnectionState {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return &ClientConnectionState{connectionID: hex.EncodeToString(b[:]), detaching: make(map[string]struct{})}
}
func (c *ClientConnectionState) ConnectionID() string { return c.connectionID }
func (c *ClientConnectionState) PauseEpoch() uint64   { return c.pauseEpoch.Load() }
func (c *ClientConnectionState) BumpPauseEpoch()      { c.pauseEpoch.Add(1) }
func (c *ClientConnectionState) IsDetaching(session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.detaching[session]
	return ok
}
func (c *ClientConnectionState) MarkDetaching(sessions []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range sessions {
		c.detaching[s] = struct{}{}
	}
}
func (c *ClientConnectionState) ClearDetaching(sessions []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range sessions {
		delete(c.detaching, s)
	}
}

type SupervisorPauseEntry struct {
	PauseID                  string
	OwnerConnectionID        string
	WorkerID                 string
	ActiveSessionID          string
	RequestedActiveSessionID string
	LeaseKey                 string
}

// SupervisorPauseTable stores leases by worker-issued pause id, preserving owner and requested selector.
type SupervisorPauseTable struct {
	mu     sync.Mutex
	leases map[string]SupervisorPauseEntry
}

func (t *SupervisorPauseTable) Acquire(entry SupervisorPauseEntry) (SupervisorPauseEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.leases == nil {
		t.leases = make(map[string]SupervisorPauseEntry)
	}
	for _, prior := range t.leases {
		if prior.OwnerConnectionID == entry.OwnerConnectionID && prior.WorkerID == entry.WorkerID && prior.ActiveSessionID == entry.ActiveSessionID && prior.LeaseKey == entry.LeaseKey {
			return prior, false
		}
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		panic(err)
	}
	entry.PauseID = hex.EncodeToString(nonce[:])
	t.leases[entry.PauseID] = entry
	return entry, true
}
func (t *SupervisorPauseTable) Record(pauseID string, entry SupervisorPauseEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.leases == nil {
		t.leases = make(map[string]SupervisorPauseEntry)
	}
	entry.PauseID = pauseID
	t.leases[pauseID] = entry
}
func (t *SupervisorPauseTable) Get(pauseID string) (SupervisorPauseEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.leases[pauseID]
	return e, ok
}
func (t *SupervisorPauseTable) Release(pauseID, owner, activeSessionID string) (SupervisorPauseEntry, PauseLeaseReleaseOutcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.leases[pauseID]
	if !ok {
		return SupervisorPauseEntry{}, PauseLeaseUnknown
	}
	if e.OwnerConnectionID != owner {
		return e, PauseLeaseOwnedByAnotherClient
	}
	if activeSessionID != e.ActiveSessionID && activeSessionID != e.RequestedActiveSessionID {
		return e, PauseLeaseBelongsToAnotherSession
	}
	delete(t.leases, pauseID)
	return e, PauseLeaseReleased
}
func (t *SupervisorPauseTable) Remove(pauseID string) (SupervisorPauseEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.leases[pauseID]
	if ok {
		delete(t.leases, pauseID)
	}
	return e, ok
}
func (t *SupervisorPauseTable) RemoveConnection(owner string) []SupervisorPauseEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []SupervisorPauseEntry
	for id, e := range t.leases {
		if e.OwnerConnectionID == owner {
			out = append(out, e)
			delete(t.leases, id)
		}
	}
	return out
}
func (t *SupervisorPauseTable) RemoveSessions(owner string, sessions map[string]struct{}) []SupervisorPauseEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []SupervisorPauseEntry
	for id, e := range t.leases {
		_, a := sessions[e.ActiveSessionID]
		_, r := sessions[e.RequestedActiveSessionID]
		if e.OwnerConnectionID == owner && (len(sessions) == 0 || a || r) {
			out = append(out, e)
			delete(t.leases, id)
		}
	}
	return out
}
func (t *SupervisorPauseTable) Snapshot() map[string]SupervisorPauseEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]SupervisorPauseEntry, len(t.leases))
	for id, e := range t.leases {
		out[id] = e
	}
	return out
}

type PauseLeaseReleaseOutcome uint8

const (
	PauseLeaseReleased PauseLeaseReleaseOutcome = iota
	PauseLeaseUnknown
	PauseLeaseOwnedByAnotherClient
	PauseLeaseBelongsToAnotherSession
)
