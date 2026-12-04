package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// WorkerDescriptor is the durable identity needed by supervisor routing.
// Fields mirror the daemon worker descriptor where Go has no bh-types crate.
type WorkerCreateCommand struct {
	SessionPath *string
	Rest        map[string]json.RawMessage
}
type WorkerDescriptor struct {
	Version                         uint32
	WorkerID                        string
	PID                             uint64
	ProcessStartID                  *string
	SocketPath, RecoveryJournalPath string
	OrphanProcessJournalPath        *string
	SupervisorSocketPath            string
	AuthenticationToken             string
	WorkerInstanceID                *string
	RootActiveSessionID             string
	OwnerClientID, RootSessionID    *string
	SessionFile, SessionDir         string
	TelemetryDisabled               *bool
	CreatedAt, UpdatedAt, Lifecycle string
	CreateCommand                   WorkerCreateCommand
	ConsecutiveFailures             uint64
	StopRequestedAt                 *string
	ArchiveOnStop                   *bool
	LastFailureAt, LastError        *string
	Rest                            map[string]json.RawMessage
	SessionName                     string
}

type WorkerRegistration struct {
	ActiveSessionID  string
	SessionID        *string
	SocketPath       string
	WorkerInstanceID *string
	PID              int
}
type RegistrationRecord struct {
	Registration WorkerRegistration
	RegisteredAt string
	Epoch        uint64
}
type WorkerRouteState struct {
	Connected, SessionReady bool
	End                     WorkerEnd
}
type WorkerEnd uint8

const (
	WorkerLive WorkerEnd = iota
	WorkerStopping
	WorkerStopped
	WorkerGaveUp
)

type WorkerTransition uint8

const (
	ConnectionInstalled WorkerTransition = iota
	ConnectionLost
	SessionCreated
	SessionReplaying
	RequestStop
	RetireStopped
	GiveUp
)

type WorkerRequest struct {
	RequestID, CommandType string
	Payload                json.RawMessage
}
type WorkerRelay struct {
	Success         *bool
	ActiveSessionID *string
	Payload         []byte
}
type WorkerReply struct {
	Typed   json.RawMessage
	Relayed *WorkerRelay
}
type WorkerHeartbeatSnapshot struct {
	Rows       []json.RawMessage
	Generation uint64
}
type WorkerCronSnapshot struct {
	Jobs       []json.RawMessage
	Generation uint64
}
type ResidentWorker struct {
	WorkerID                                    string
	Descriptor                                  WorkerDescriptor
	DescriptorPath                              string
	IdentityQuarantined                         bool
	mu                                          sync.Mutex
	route                                       WorkerRouteState
	connectionEpoch, endedEpoch                 uint64
	identityPersistPending, identityQuarantined bool
	heartbeatSnapshot                           *WorkerHeartbeatSnapshot
	cronSnapshot                                *WorkerCronSnapshot
	heartbeatSnapshotGeneration                 uint64
	launchEnv                                   map[string]string
	routeWatchers                               map[chan WorkerRouteState]struct{}
	commandChannel                              chan WorkerRequest
	pending                                     map[string]chan WorkerReply
	inflight                                    chan struct{}
	consecutiveFailures                         uint32
	spawnedAtMillis, monitorEpoch               uint64
	peerTransportCapable                        bool
	heartbeatGeneration                         uint64
	rosterFamilySeedOwnedByCreate               bool
	spawnedAtMillis                             uint64
	ownerCleanup                                func()
}
type SessionRegistry struct {
	mu            sync.RWMutex
	workers       map[string]*ResidentWorker
	registrations map[string]RegistrationRecord
	adoptionLocks map[string]*sync.Mutex
}

func NewSessionRegistry() *SessionRegistry {
	return &SessionRegistry{workers: map[string]*ResidentWorker{}, registrations: map[string]RegistrationRecord{}, adoptionLocks: map[string]*sync.Mutex{}}
}
func (r *SessionRegistry) Insert(w *ResidentWorker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workers[w.WorkerID] = w
}
func (r *SessionRegistry) Remove(id string) *ResidentWorker {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := r.workers[id]
	delete(r.workers, id)
	return w
}
func (r *SessionRegistry) Clear() { r.mu.Lock(); defer r.mu.Unlock(); clear(r.workers) }
func (r *SessionRegistry) Forget(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.registrations, id)
	delete(r.adoptionLocks, id)
}
func (r *SessionRegistry) Get(id string) *ResidentWorker {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.workers[id]
}
func (r *SessionRegistry) List() []*ResidentWorker {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ResidentWorker, 0, len(r.workers))
	for _, w := range r.workers {
		out = append(out, w)
	}
	return out
}
func CanonicalSessionFileString(file string) string {
	if p, e := filepath.EvalSymlinks(file); e == nil {
		if a, e := filepath.Abs(p); e == nil {
			return a
		}
	}
	return file
}
func (r *SessionRegistry) FindBySessionFile(file string) *ResidentWorker {
	rows := r.ListBySessionFile(file)
	if len(rows) > 0 {
		return rows[0]
	}
	return nil
}
func (r *SessionRegistry) ListBySessionFile(file string) []*ResidentWorker {
	target := CanonicalSessionFileString(file)
	out := []*ResidentWorker{}
	for _, w := range r.List() {
		if w.IsIdentityQuarantined() {
			continue
		}
		if CanonicalSessionFileString(w.DescriptorSnapshot().SessionFile) == target {
			out = append(out, w)
		}
	}
	return out
}
func (r *SessionRegistry) SessionFiles() []string {
	out := []string{}
	for _, w := range r.List() {
		if w.IsIdentityQuarantined() {
			continue
		}
		if file := w.DescriptorSnapshot().SessionFile; file != "" {
			out = append(out, file)
		}
	}
	return out
}
func (r *SessionRegistry) OwnsSessionFilePath(file, canonical string) bool {
	for _, w := range r.List() {
		if w.IsIdentityQuarantined() {
			continue
		}
		owned := w.DescriptorSnapshot().SessionFile
		if owned == file || owned == canonical {
			return true
		}
	}
	return false
}
func (r *SessionRegistry) FindByToken(token string) *ResidentWorker {
	for _, w := range r.List() {
		if w.DescriptorSnapshot().AuthenticationToken == token {
			return w
		}
	}
	return nil
}

func (r *SessionRegistry) RecordRegistration(reg WorkerRegistration, registeredAt string) RegistrationRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	epoch := uint64(1)
	if old, ok := r.registrations[reg.ActiveSessionID]; ok {
		epoch = old.Epoch + 1
	}
	rec := RegistrationRecord{Registration: reg, RegisteredAt: registeredAt, Epoch: epoch}
	r.registrations[reg.ActiveSessionID] = rec
	return rec
}
func selectorMatches(candidate, suffix string) bool {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, "-", "")) }
	a, b := norm(candidate), norm(suffix)
	return a != "" && b != "" && strings.HasSuffix(a, b)
}
func (r *SessionRegistry) Resolve(selector string) (*ResidentWorker, error) {
	if w := r.Get(selector); w != nil && !w.IsIdentityQuarantined() {
		return w, nil
	}
	matches := []*ResidentWorker{}
	for _, w := range r.List() {
		if w.IsIdentityQuarantined() {
			continue
		}
		root, stem, name := w.Labels()
		if selectorMatches(root, selector) || selectorMatches(stem, selector) || (name != "" && name == selector) {
			matches = append(matches, w)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		labels := make([]string, 0, len(matches))
		for _, w := range matches {
			root, _, name := w.Labels()
			if name != "" {
				root += " (" + name + ")"
			}
			labels = append(labels, root)
		}
		return nil, fmt.Errorf("Ambiguous active session %q: matches %s", selector, strings.Join(labels, ", "))
	}
	return nil, fmt.Errorf("Unknown active session: %s", selector)
}

func NewResidentWorker(id string, descriptor WorkerDescriptor, descriptorPath string) *ResidentWorker {
	return &ResidentWorker{WorkerID: id, Descriptor: descriptor, DescriptorPath: descriptorPath, route: WorkerRouteState{End: WorkerLive}, routeWatchers: make(map[chan WorkerRouteState]struct{}), pending: make(map[string]chan WorkerReply), inflight: make(chan struct{}, WorkerInflightCapacity)}
}
func (w *ResidentWorker) RouteState() WorkerRouteState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.route
}
func (w *ResidentWorker) Transition(t WorkerTransition) {
	w.mu.Lock()
	old := w.route
	switch t {
	case ConnectionInstalled:
		w.route.Connected = true
	case ConnectionLost:
		w.route.Connected = false
	case SessionCreated:
		w.route.SessionReady = true
	case SessionReplaying:
		w.route.SessionReady = false
	case RequestStop:
		if w.route.End == WorkerLive || w.route.End == WorkerStopping {
			w.route.End = WorkerStopping
		} else {
			w.route.End = WorkerStopped
		}
	case RetireStopped:
		w.route.End = WorkerStopped
	case GiveUp:
		if w.route.End == WorkerLive || w.route.End == WorkerGaveUp {
			w.route.End = WorkerGaveUp
		} else {
			w.route.End = WorkerStopped
		}
	}
	if old != w.route {
		for ch := range w.routeWatchers {
			select {
			case ch <- w.route:
			default:
				select {
				case <-ch:
				default:
				}
				ch <- w.route
			}
		}
	}
	w.mu.Unlock()
}
func (w *ResidentWorker) BeginConnection() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.connectionEpoch++
	return w.connectionEpoch
}
func (w *ResidentWorker) ConnectionIsCurrent(epoch uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return epoch == w.connectionEpoch
}
func (w *ResidentWorker) IdentityPersistPending() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.identityPersistPending
}
func (w *ResidentWorker) MarkIdentityPersistPending() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.identityPersistPending = true
}
func (w *ResidentWorker) ClearIdentityPersistPending() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.identityPersistPending = false
}
func (w *ResidentWorker) MarkIdentityQuarantined() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.identityQuarantined = true
	w.IdentityQuarantined = true
}
func (w *ResidentWorker) ClearIdentityQuarantine() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.identityQuarantined = false
	w.IdentityQuarantined = false
}
func (w *ResidentWorker) IsIdentityQuarantined() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.identityQuarantined || w.IdentityQuarantined
}
func (w *ResidentWorker) SetLaunchEnv(env map[string]string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if env == nil {
		w.launchEnv = nil
		return
	}
	w.launchEnv = make(map[string]string, len(env))
	for k, v := range env {
		w.launchEnv[k] = v
	}
}
func (w *ResidentWorker) ClearLaunchEnv() { w.SetLaunchEnv(nil) }
func (w *ResidentWorker) Labels() (string, string, string) {
	d := w.DescriptorSnapshot()
	stem := strings.TrimSuffix(filepath.Base(d.SessionFile), filepath.Ext(d.SessionFile))
	name := d.SessionName
	if name == "" {
		_ = json.Unmarshal(d.CreateCommand.Rest["name"], &name)
	}
	return d.RootActiveSessionID, stem, name
}
func (w *ResidentWorker) StoreHeartbeatSnapshot(rows []json.RawMessage, generation uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.heartbeatSnapshot == nil || generation >= w.heartbeatSnapshot.Generation {
		cp := append([]json.RawMessage(nil), rows...)
		w.heartbeatSnapshot = &WorkerHeartbeatSnapshot{Rows: cp, Generation: generation}
	}
}
func (w *ResidentWorker) StoreCronSnapshot(jobs []json.RawMessage, generation uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cronSnapshot == nil || generation >= w.cronSnapshot.Generation {
		cp := append([]json.RawMessage(nil), jobs...)
		w.cronSnapshot = &WorkerCronSnapshot{Jobs: cp, Generation: generation}
	}
}

func (r WorkerReply) TypedResponse() (json.RawMessage, error) {
	if r.Relayed == nil {
		return append(json.RawMessage(nil), r.Typed...), nil
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(r.Relayed.Payload, &value); err != nil {
		return nil, err
	}
	return append(json.RawMessage(nil), r.Relayed.Payload...), nil
}
func (r WorkerReply) RelayedPayload() []byte {
	if r.Relayed == nil {
		return nil
	}
	return append([]byte(nil), r.Relayed.Payload...)
}
func (r WorkerReply) RelayedSuccess() *bool {
	if r.Relayed == nil || r.Relayed.Success == nil {
		return nil
	}
	v := *r.Relayed.Success
	return &v
}
func (r WorkerReply) RelayedActiveSessionID() *string {
	if r.Relayed == nil || r.Relayed.ActiveSessionID == nil {
		return nil
	}
	v := *r.Relayed.ActiveSessionID
	return &v
}
func (w *ResidentWorker) HeartbeatSnapshot() *WorkerHeartbeatSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.heartbeatSnapshot == nil {
		return nil
	}
	s := *w.heartbeatSnapshot
	s.Rows = append([]json.RawMessage(nil), s.Rows...)
	return &s
}
func (w *ResidentWorker) CronSnapshot() *WorkerCronSnapshot {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cronSnapshot == nil {
		return nil
	}
	s := *w.cronSnapshot
	s.Jobs = append([]json.RawMessage(nil), s.Jobs...)
	return &s
}
func (w *ResidentWorker) BumpHeartbeatGeneration() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.heartbeatGeneration++
	return w.heartbeatGeneration
}

// WatchRouteState yields the initial state and coalesced subsequent changes. Call stop to release its subscription.
func (w *ResidentWorker) WatchRouteState() (<-chan WorkerRouteState, func()) {
	w.mu.Lock()
	ch := make(chan WorkerRouteState, 1)
	ch <- w.route
	w.routeWatchers[ch] = struct{}{}
	w.mu.Unlock()
	var once sync.Once
	stop := func() { once.Do(func() { w.mu.Lock(); delete(w.routeWatchers, ch); close(ch); w.mu.Unlock() }) }
	return ch, stop
}
func (s WorkerRouteState) Retired() bool { return s.End == WorkerStopped || s.End == WorkerGaveUp }
func (s WorkerRouteState) StopRequested() bool {
	return s.End == WorkerStopping || s.End == WorkerStopped
}

// InstallCommandChannel publishes a new bounded request queue only for the current, still-live epoch.
func (w *ResidentWorker) InstallCommandChannel(epoch uint64, capacity int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch != w.connectionEpoch || w.endedEpoch == epoch {
		return false
	}
	if capacity < 1 {
		capacity = 1
	}
	w.commandChannel = make(chan WorkerRequest, capacity)
	w.route.Connected = true
	for ch := range w.routeWatchers {
		select {
		case ch <- w.route:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- w.route
		}
	}
	return true
}
func (w *ResidentWorker) CommandChannel() <-chan WorkerRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.commandChannel
}
func (w *ResidentWorker) NoteConnectionLost(epoch uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch != w.connectionEpoch {
		return
	}
	w.endedEpoch = epoch
	w.commandChannel = nil
	old := w.route
	w.route.Connected = false
	if old != w.route {
		for ch := range w.routeWatchers {
			select {
			case ch <- w.route:
			default:
				select {
				case <-ch:
				default:
				}
				ch <- w.route
			}
		}
	}
}

// RegisterPending installs a single response channel for a routed request.
func (w *ResidentWorker) RegisterPending(id string) (<-chan WorkerReply, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[id]; ok {
		return nil, false
	}
	ch := make(chan WorkerReply, 1)
	w.pending[id] = ch
	return ch, true
}
func (w *ResidentWorker) ResolvePending(id string, reply WorkerReply) bool {
	w.mu.Lock()
	ch, ok := w.pending[id]
	if ok {
		delete(w.pending, id)
	}
	w.mu.Unlock()
	if !ok {
		return false
	}
	ch <- reply
	close(ch)
	return true
}
func (w *ResidentWorker) CancelPending(id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.pending[id]; !ok {
		return false
	}
	delete(w.pending, id)
	return true
}

// AcquireInflight bounds queued plus unresolved requests; release the returned function after reply resolution.
func (w *ResidentWorker) AcquireInflight() func() {
	w.inflight <- struct{}{}
	var once sync.Once
	return func() { once.Do(func() { <-w.inflight }) }
}
func (w *ResidentWorker) InflightCount() int { return len(w.inflight) }
func (w *ResidentWorker) SetConsecutiveFailures(n uint32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.consecutiveFailures = n
}
func (w *ResidentWorker) ConsecutiveFailures() uint32 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.consecutiveFailures
}
func (w *ResidentWorker) SetMonitorEpoch(epoch uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.monitorEpoch = epoch
}
func (w *ResidentWorker) MonitorEpoch() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.monitorEpoch
}
func (w *ResidentWorker) SetPeerTransportCapable(v bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.peerTransportCapable = v
}
func (w *ResidentWorker) PeerTransportCapable() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.peerTransportCapable
}

func cloneWorkerDescriptor(d WorkerDescriptor) WorkerDescriptor {
	out := d
	if d.Rest != nil {
		out.Rest = make(map[string]json.RawMessage, len(d.Rest))
		for k, v := range d.Rest {
			out.Rest[k] = append(json.RawMessage(nil), v...)
		}
	}
	out.CreateCommand.Rest = make(map[string]json.RawMessage, len(d.CreateCommand.Rest))
	for k, v := range d.CreateCommand.Rest {
		out.CreateCommand.Rest[k] = append(json.RawMessage(nil), v...)
	}
	return out
}
func (w *ResidentWorker) DescriptorSnapshot() WorkerDescriptor {
	w.mu.Lock()
	defer w.mu.Unlock()
	return cloneWorkerDescriptor(w.Descriptor)
}

// UpdateDescriptor changes the in-memory descriptor, then persists that exact snapshot while holding the identity lock.
// A failed durable write leaves the new identity visible and marks it for repair before subsequent roster writes.
func (w *ResidentWorker) UpdateDescriptor(update func(*WorkerDescriptor) error, persist func(string, WorkerDescriptor) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	next := cloneWorkerDescriptor(w.Descriptor)
	if err := update(&next); err != nil {
		return err
	}
	w.Descriptor = next
	if persist == nil {
		w.identityPersistPending = true
		return errors.New("descriptor persistence callback is required")
	}
	if err := persist(w.DescriptorPath, cloneWorkerDescriptor(next)); err != nil {
		w.identityPersistPending = true
		return err
	}
	w.identityPersistPending = false
	w.identityQuarantined = false
	w.IdentityQuarantined = false
	return nil
}

// PersistPendingDescriptor retries the last identity write before a roster update is accepted.
func (w *ResidentWorker) PersistPendingDescriptor(persist func(string, WorkerDescriptor) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.identityPersistPending {
		return nil
	}
	if persist == nil {
		return errors.New("descriptor persistence callback is required")
	}
	if err := persist(w.DescriptorPath, cloneWorkerDescriptor(w.Descriptor)); err != nil {
		return err
	}
	w.identityPersistPending = false
	w.identityQuarantined = false
	w.IdentityQuarantined = false
	return nil
}
func (w *ResidentWorker) SetRootIdentity(rootActiveID, sessionFile string, persist func(string, WorkerDescriptor) error) error {
	return w.UpdateDescriptor(func(d *WorkerDescriptor) error {
		d.RootActiveSessionID = rootActiveID
		d.SessionFile = sessionFile
		return nil
	}, persist)
}
func (w *ResidentWorker) SetRosterFamilySeedOwnedByCreate(owned bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rosterFamilySeedOwnedByCreate = owned
}
func (w *ResidentWorker) RosterFamilySeedOwnedByCreate() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.rosterFamilySeedOwnedByCreate
}
func (w *ResidentWorker) MarkSpawnedAt(unixMillis uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.spawnedAtMillis = unixMillis
}
func (w *ResidentWorker) SpawnedAtMillis() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spawnedAtMillis
}
func (w *ResidentWorker) SetOwnerCleanup(cancel func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ownerCleanup = cancel
}
func (w *ResidentWorker) CancelOwnerCleanup() {
	w.mu.Lock()
	cancel := w.ownerCleanup
	w.ownerCleanup = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// AdoptionGuard serializes launch adoption and self-registration for one worker.
// Caller must invoke the returned unlock function and must not nest worker guards.
func (r *SessionRegistry) AdoptionGuard(id string) func() {
	r.mu.Lock()
	lock := r.adoptionLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		r.adoptionLocks[id] = lock
	}
	r.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}
