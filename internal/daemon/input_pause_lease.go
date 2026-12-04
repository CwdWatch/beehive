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
	OwnerConnectionID        string
	WorkerID                 string
	ActiveSessionID          string
	RequestedActiveSessionID string
	LeaseKey                 string
}

// SupervisorPauseTable stores connection-scoped input pause leases.
type SupervisorPauseTable struct {
	mu      sync.Mutex
	entries map[string]SupervisorPauseEntry
}

func (t *SupervisorPauseTable) Acquire(entry SupervisorPauseEntry) (SupervisorPauseEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = make(map[string]SupervisorPauseEntry)
	}
	key := entry.OwnerConnectionID + "\x00" + entry.LeaseKey
	if prior, ok := t.entries[key]; ok {
		return prior, false
	}
	t.entries[key] = entry
	return entry, true
}
func (t *SupervisorPauseTable) Release(owner, leaseKey string) (SupervisorPauseEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := owner + "\x00" + leaseKey
	e, ok := t.entries[key]
	if ok {
		delete(t.entries, key)
	}
	return e, ok
}
func (t *SupervisorPauseTable) RemoveConnection(owner string) []SupervisorPauseEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []SupervisorPauseEntry
	for key, e := range t.entries {
		if e.OwnerConnectionID == owner {
			out = append(out, e)
			delete(t.entries, key)
		}
	}
	return out
}
func (t *SupervisorPauseTable) RemoveSessions(owner string, sessions map[string]struct{}) []SupervisorPauseEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []SupervisorPauseEntry
	for key, e := range t.entries {
		if e.OwnerConnectionID == owner {
			if _, ok := sessions[e.ActiveSessionID]; ok {
				out = append(out, e)
				delete(t.entries, key)
			}
		}
	}
	return out
}
