package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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

// PauseAcquireTicket fences an in-flight worker request against detach/reattach epoch changes.
type PauseAcquireTicket struct {
	Epoch              uint64
	RequestedSessionID string
	ConnectionID       string
}

func (c *ClientConnectionState) BeginPauseAcquire(session string) (PauseAcquireTicket, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if session == "" {
		return PauseAcquireTicket{}, fmt.Errorf("activeSessionId is required")
	}
	if _, ok := c.detaching[session]; ok {
		return PauseAcquireTicket{}, fmt.Errorf("Session is detaching: %s", session)
	}
	return PauseAcquireTicket{Epoch: c.pauseEpoch.Load(), RequestedSessionID: session, ConnectionID: c.connectionID}, nil
}
func (c *ClientConnectionState) PauseAcquireInvalidated(ticket PauseAcquireTicket) bool {
	return c.pauseEpoch.Load() != ticket.Epoch
}

// BeginDetachPauseBookkeeping marks selectors before releasing leases and invalidates in-flight acquisitions.
func BeginDetachPauseBookkeeping(connection *ClientConnectionState, activeSessionID *string, attached []string) []string {
	sessions := append([]string(nil), attached...)
	if activeSessionID != nil {
		sessions = []string{*activeSessionID}
	}
	connection.MarkDetaching(sessions)
	connection.BumpPauseEpoch()
	return sessions
}

// ClearDetachingAfterReattach allows new pause leases after the connection resumes.
func ClearDetachingAfterReattach(connection *ClientConnectionState, sessions []string) {
	connection.ClearDetaching(sessions)
}

// PauseLeaseError returns the worker protocol's stable ownership/detaching errors.
func PauseLeaseError(result PauseLeaseReleaseOutcome, pauseID string) string {
	switch result {
	case PauseLeaseUnknown:
		return ""
	case PauseLeaseOwnedByAnotherClient:
		return fmt.Sprintf("Session input pause is owned by another client: %s", pauseID)
	case PauseLeaseBelongsToAnotherSession:
		return fmt.Sprintf("Session input pause belongs to another session: %s", pauseID)
	case PauseLeaseReleased:
		return ""
	}
	return ""
}

// PauseAcquireResult mirrors the supervisor's worker-route admission outcome.
type PauseAcquireResult struct {
	PauseID     string
	Invalidated bool
	Reused      bool
}

// AcquireSessionInputPause resolves and forwards an acquire while fencing detach races.
func AcquireSessionInputPause(connection *ClientConnectionState, table *SupervisorPauseTable, requested, leaseKey, effectiveClientID string, resolve func(string) (workerID, sessionID string, err error), forward func(workerID, sessionID, rewrittenLease, connectionID string) (string, error)) (PauseAcquireResult, error) {
	ticket, err := connection.BeginPauseAcquire(requested)
	if err != nil {
		return PauseAcquireResult{}, err
	}
	worker, active, err := resolve(requested)
	if err != nil {
		return PauseAcquireResult{}, err
	}
	if connection.IsDetaching(requested) || connection.IsDetaching(active) {
		return PauseAcquireResult{}, fmt.Errorf("Session is detaching: %s", requested)
	}
	for _, entry := range table.Snapshot() {
		if entry.OwnerConnectionID == ticket.ConnectionID && entry.WorkerID == worker && entry.ActiveSessionID == active && entry.LeaseKey == leaseKey {
			return PauseAcquireResult{PauseID: entry.PauseID, Reused: true}, nil
		}
	}
	rewritten, _ := json.Marshal([]string{ticket.ConnectionID, effectiveClientID, leaseKey})
	pauseID, err := forward(worker, active, string(rewritten), ticket.ConnectionID)
	if err != nil {
		return PauseAcquireResult{}, err
	}
	if pauseID == "" {
		return PauseAcquireResult{}, fmt.Errorf("Worker returned an invalid session input pause id")
	}
	table.Record(pauseID, SupervisorPauseEntry{OwnerConnectionID: ticket.ConnectionID, WorkerID: worker, ActiveSessionID: active, RequestedActiveSessionID: requested, LeaseKey: leaseKey})
	if connection.PauseAcquireInvalidated(ticket) {
		return PauseAcquireResult{PauseID: pauseID, Invalidated: true}, fmt.Errorf("Session input pause acquisition was invalidated before completion")
	}
	return PauseAcquireResult{PauseID: pauseID}, nil
}

// ReleaseSessionInputPause applies the unknown/owner/session/released outcome ladder.
func ReleaseSessionInputPause(connection *ClientConnectionState, table *SupervisorPauseTable, requested, pauseID string, workerLive func(workerID string) bool, forward func(workerID, activeSession, pauseID, connectionID string) error) (PauseLeaseReleaseOutcome, error) {
	entry, ok := table.Get(pauseID)
	if !ok {
		return PauseLeaseUnknown, nil
	}
	if entry.OwnerConnectionID != connection.ConnectionID() {
		return PauseLeaseOwnedByAnotherClient, fmt.Errorf("Session input pause is owned by another client: %s", pauseID)
	}
	if requested != entry.ActiveSessionID && requested != entry.RequestedActiveSessionID {
		return PauseLeaseBelongsToAnotherSession, fmt.Errorf("Session input pause belongs to another session: %s", pauseID)
	}
	if workerLive != nil && !workerLive(entry.WorkerID) {
		table.Remove(pauseID)
		return PauseLeaseUnknown, nil
	}
	if err := forward(entry.WorkerID, entry.ActiveSessionID, pauseID, entry.OwnerConnectionID); err != nil {
		return PauseLeaseReleased, err
	}
	table.Remove(pauseID)
	return PauseLeaseReleased, nil
}
