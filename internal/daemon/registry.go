package daemon

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
)

// WorkerDescriptor is the durable identity needed by supervisor routing.
// Fields mirror the daemon worker descriptor where Go has no bh-types crate.
type WorkerDescriptor struct {
	WorkerID            string
	RootActiveSessionID string
	SessionFile         string
	AuthenticationToken string
	SessionName         string
	Lifecycle           string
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
		if w.IdentityQuarantined {
			continue
		}
		if CanonicalSessionFileString(w.Descriptor.SessionFile) == target {
			out = append(out, w)
		}
	}
	return out
}
func (r *SessionRegistry) SessionFiles() []string {
	out := []string{}
	for _, w := range r.List() {
		if !w.IdentityQuarantined && w.Descriptor.SessionFile != "" {
			out = append(out, w.Descriptor.SessionFile)
		}
	}
	return out
}
func (r *SessionRegistry) OwnsSessionFilePath(file, canonical string) bool {
	for _, w := range r.List() {
		if w.IdentityQuarantined {
			continue
		}
		owned := w.Descriptor.SessionFile
		if owned == file || owned == canonical {
			return true
		}
	}
	return false
}
func (r *SessionRegistry) FindByToken(token string) *ResidentWorker {
	for _, w := range r.List() {
		if w.Descriptor.AuthenticationToken == token {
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
	if w := r.Get(selector); w != nil && !w.IdentityQuarantined {
		return w, nil
	}
	matches := []*ResidentWorker{}
	for _, w := range r.List() {
		if w.IdentityQuarantined {
			continue
		}
		d := w.Descriptor
		stem := strings.TrimSuffix(filepath.Base(d.SessionFile), filepath.Ext(d.SessionFile))
		if selectorMatches(d.RootActiveSessionID, selector) || selectorMatches(stem, selector) || (d.SessionName != "" && d.SessionName == selector) {
			matches = append(matches, w)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return nil, errors.New("ambiguous active session: " + selector)
	}
	return nil, errors.New("unknown active session: " + selector)
}

func NewResidentWorker(id string, descriptor WorkerDescriptor, descriptorPath string) *ResidentWorker {
	return &ResidentWorker{WorkerID: id, Descriptor: descriptor, DescriptorPath: descriptorPath, route: WorkerRouteState{End: WorkerLive}}
}
func (w *ResidentWorker) RouteState() WorkerRouteState {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.route
}
func (w *ResidentWorker) Transition(t WorkerTransition) {
	w.mu.Lock()
	defer w.mu.Unlock()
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
func (w *ResidentWorker) InstallCommandChannel(epoch uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch != w.connectionEpoch || w.endedEpoch == epoch {
		return false
	}
	w.route.Connected = true
	return true
}
func (w *ResidentWorker) NoteConnectionLost(epoch uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch != w.connectionEpoch {
		return
	}
	w.endedEpoch = epoch
	w.route.Connected = false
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
	return w.identityQuarantined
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
	w.mu.Lock()
	defer w.mu.Unlock()
	stem := strings.TrimSuffix(filepath.Base(w.Descriptor.SessionFile), filepath.Ext(w.Descriptor.SessionFile))
	return w.Descriptor.RootActiveSessionID, stem, w.Descriptor.SessionName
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
