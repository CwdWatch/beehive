package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/csmoke66/beehive/internal/workerdescriptors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// AdoptionOutcome is the disposition of one persisted worker during boot.
type AdoptionOutcome uint8

const (
	AdoptionAdoptedLive AdoptionOutcome = iota
	AdoptionRevived
	AdoptionSkippedIdle
	AdoptionStopped
	AdoptionFailed
)

func (s *Supervisor) refreshRosterEntry(ctx context.Context, resident *ResidentWorker) bool {
	return s.RefreshRosterEntry(ctx, resident)
}

// RecordedProcessAlive treats unknown process identity as inconclusive; only a dead process or
// observed start-identity mismatch proves that the recorded process is gone.
func RecordedProcessAlive(alive *bool, expected, observed *string) bool {
	if alive != nil && !*alive {
		return false
	}
	return expected == nil || observed == nil || *expected == *observed
}

// AdoptPersistedWorkers concurrently reconciles descriptor records with live workers. The
// bounded fanout keeps a collection of dead workers from creating a boot-time relaunch storm.
func (s *Supervisor) AdoptPersistedWorkers(ctx context.Context) error {
	descriptors, loadErr := LoadDescriptors(s.descriptorDir, s.options.SocketPath)
	var counts [5]atomic.Uint64
	descriptors = s.retireSupersededDescriptors(descriptors, &counts)
	outcomes := make([]AdoptionOutcome, len(descriptors))
	adopt := func(i int, intent adoptionIntent) func() {
		return func() {
			if ctx.Err() != nil {
				outcomes[i] = AdoptionFailed
				return
			}
			d := descriptors[i]
			path := filepath.Join(s.descriptorDir, d.WorkerID+".json")
			outcomes[i] = s.adoptPersistedWorkerWithIntent(ctx, path, d, intent)
		}
	}
	jobs := make([]func(), 0, len(descriptors))
	for i := range descriptors {
		jobs = append(jobs, adopt(i, adoptionAtBoot))
	}
	runBounded(jobs, adoptionConcurrency)

	// Only a resident subagent needs a live parent. Walk up one generation at a
	// time, consuming each idle descriptor once even for siblings or cycles.
	idle := make(map[string]int)
	for i, outcome := range outcomes {
		if outcome == AdoptionSkippedIdle {
			idle[descriptors[i].RootActiveSessionID] = i
		}
	}
	children := s.registry.List()
	for len(children) > 0 && len(idle) > 0 {
		jobs = jobs[:0]
		var parents []int
		for _, child := range children {
			state := child.RouteState()
			if state.End != WorkerLive || !state.Connected || !state.SessionReady {
				continue
			}
			d := child.DescriptorSnapshot()
			var metadata struct {
				Kind                  string `json:"kind"`
				ParentActiveSessionID string `json:"parentActiveSessionId"`
				ParentSessionID       string `json:"parentSessionId"`
			}
			if d.StopRequestedAt != nil || json.Unmarshal(d.CreateCommand.Rest["runtimeMetadata"], &metadata) != nil || metadata.Kind != "subagent" {
				continue
			}
			i, ok := idle[metadata.ParentActiveSessionID]
			if !ok || metadata.ParentActiveSessionID == d.RootActiveSessionID {
				continue
			}
			if id := descriptors[i].RootSessionID; id != nil && metadata.ParentSessionID != "" && metadata.ParentSessionID != *id {
				continue
			}
			delete(idle, metadata.ParentActiveSessionID)
			parents = append(parents, i)
			jobs = append(jobs, adopt(i, adoptionForChild))
		}
		runBounded(jobs, adoptionConcurrency)
		children = children[:0]
		for _, i := range parents {
			if parent := s.registry.Get(descriptors[i].WorkerID); parent != nil {
				children = append(children, parent)
			}
		}
	}
	for _, outcome := range outcomes {
		counts[outcome].Add(1)
	}
	for _, resident := range s.registry.List() {
		s.scheduleOwnedWorkerCleanup(resident)
	}
	s.SpawnRosterBootSeed(ctx)
	s.logLine(fmt.Sprintf("boot adoption settled: %d adopted, %d revived, %d idle, %d stopped, %d failed", counts[AdoptionAdoptedLive].Load(), counts[AdoptionRevived].Load(), counts[AdoptionSkippedIdle].Load(), counts[AdoptionStopped].Load(), counts[AdoptionFailed].Load()))
	if failed := counts[AdoptionFailed].Load(); failed != 0 {
		return errors.Join(loadErr, fmt.Errorf("%d worker descriptor adoptions failed; see daemon log for details", failed))
	}
	return loadErr
}

// retireSupersededDescriptors keeps one descriptor per session file: the most recently written.
// Older descriptors of the same session are left from earlier workers; adopting one of them gave
// the session an old active id at every restart. Their ids stay bound to the session so callers
// holding them still reach it, and dead ones are removed.
func (s *Supervisor) retireSupersededDescriptors(descriptors []WorkerDescriptor, counts *[5]atomic.Uint64) []WorkerDescriptor {
	newest := map[string]int{}
	modified := make([]time.Time, len(descriptors))
	for i, descriptor := range descriptors {
		if when, err := workerdescriptors.Modified(filepath.Join(s.descriptorDir, descriptor.WorkerID+".json")); err == nil {
			modified[i] = when
		}
		if descriptor.SessionFile == "" {
			continue
		}
		key := canonicalBindingPath(descriptor.SessionFile)
		if j, ok := newest[key]; !ok || modified[i].After(modified[j]) {
			newest[key] = i
		}
	}
	kept := make([]WorkerDescriptor, 0, len(descriptors))
	for i, descriptor := range descriptors {
		if descriptor.SessionFile == "" || newest[canonicalBindingPath(descriptor.SessionFile)] == i || s.recordedWorkerIsLive(context.Background(), descriptor) {
			kept = append(kept, descriptor)
			continue
		}
		file := descriptor.SessionFile
		if err := s.RecordSessionBinding(descriptor.WorkerID, descriptor.RootSessionID, &file); err != nil {
			s.logLine(err.Error())
		}
		path := filepath.Join(s.descriptorDir, descriptor.WorkerID+".json")
		if err := workerdescriptors.Delete(path); err != nil && !os.IsNotExist(err) {
			s.logLine(fmt.Sprintf("could not retire superseded descriptor %s: %v", path, err))
		}
		counts[AdoptionSkippedIdle].Add(1)
	}
	return kept
}

type persistedWorkerDescriptor struct {
	Path       string
	Descriptor WorkerDescriptor
}

type adoptionIntent uint8

const (
	adoptionAtBoot adoptionIntent = iota
	adoptionForOpen
	adoptionForChild
)

// adoptPersistedWorker serializes descriptor adoption against self-registration and either
// connects the live socket, revives journal-proven interrupted work, or leaves idle workers down.
func (s *Supervisor) adoptPersistedWorker(ctx context.Context, path string, descriptor WorkerDescriptor) AdoptionOutcome {
	return s.adoptPersistedWorkerWithIntent(ctx, path, descriptor, adoptionAtBoot)
}

func (s *Supervisor) adoptPersistedWorkerWithIntent(ctx context.Context, path string, descriptor WorkerDescriptor, intent adoptionIntent) AdoptionOutcome {
	explicitOpen := intent == adoptionForOpen
	if !s.launchDrain.admit() {
		return AdoptionFailed
	}
	defer s.launchDrain.done()
	workerID := descriptor.WorkerID
	guard := s.registry.AdoptionGuard(workerID)
	defer guard()
	if s.registry.Get(workerID) != nil {
		s.logLine(fmt.Sprintf("session worker %s already registered; skipping descriptor adoption", workerID))
		return AdoptionAdoptedLive
	}
	processLive := s.recordedWorkerIsLive(ctx, descriptor)
	alive := processLive && CanConnectWorker(descriptor.SocketPath, 500*time.Millisecond)
	resident := NewResidentWorker(workerID, descriptor, path)
	s.applyIdentityPending(ctx, resident)
	if descriptor.StopRequestedAt != nil {
		s.finishTombstonedStop(ctx, resident, alive)
		return AdoptionStopped
	}
	if processLive && !alive {
		s.logLine(fmt.Sprintf("session worker %s is alive but its socket is unreachable", workerID))
		return AdoptionFailed
	}
	pid := descriptor.PID
	var child WorkerProcess
	var err error
	if alive {
		err = s.connectWorker(ctx, resident, workerConnectDeadline())
		if err == nil && !s.refreshRosterEntry(ctx, resident) {
			resident.MarkIdentityQuarantined()
			s.spawnIdentityReconciliationRetry(resident)
			s.logLine(fmt.Sprintf("session worker %s: boot reconciliation pull failed; resident is quarantined", workerID))
		}
		if err == nil {
			resident.Transition(SessionCreated)
		}
	} else {
		if s.recordedWorkerIsGone(ctx, descriptor) {
			s.reapDeadWorkerOrphans(ctx, resident)
		}
		records, readErr := ReadLatestWorkerRecords(s.options.AgentDir, descriptor.RecoveryJournalPath)
		if readErr != nil {
			s.logLine(fmt.Sprintf("could not read recovery journal for %s: %v", workerID, readErr))
			return AdoptionFailed
		}
		interrupted := false
		for _, record := range records {
			if record.Busy {
				interrupted = true
				break
			}
		}
		input := s.revivalInput(resident.DescriptorSnapshot(), records)
		activeGoal := activeGoalPersisted(descriptor.SessionFile)
		// Active goals and live children need their worker even if it was idle.
		// Unlike an explicit open, a child's request still respects all boot vetoes.
		if !interrupted && !activeGoal && intent == adoptionAtBoot {
			s.logLine(fmt.Sprintf("session worker %s was idle at exit; deferring revival", workerID))
			return AdoptionSkippedIdle
		}
		if activeGoal || explicitOpen {
			input.BusyRecordedAt = nil
		}
		if explicitOpen {
			input.Lifecycle = ""
			input.SessionArchived = false
		}
		if veto := CheckRevival(input); veto != nil {
			s.logLine(fmt.Sprintf("session worker %s not revived: %s", workerID, veto.LogReason()))
			return AdoptionSkippedIdle
		}
		child, err = s.relaunchWorker(ctx, resident)
	}
	if err != nil {
		s.logLine(fmt.Sprintf("could not adopt worker %s: %v", workerID, err))
		return AdoptionFailed
	}
	s.registry.Insert(resident)
	if child != nil {
		s.ArmWorkerMonitor(resident, child)
	} else {
		s.spawnMonitor(resident, nil, pid, OrphanGenerationFromDescriptor(pid, descriptor.OrphanProcessJournalPath))
	}
	s.refreshRosterEntry(ctx, resident)
	s.logLine(fmt.Sprintf("adopted session worker %s (was alive: %t)", workerID, alive))
	if alive {
		return AdoptionAdoptedLive
	}
	return AdoptionRevived
}

func (s *Supervisor) revivalInput(descriptor WorkerDescriptor, records []WorkerRecoveryRecord) RevivalInput {
	input := RevivalInput{Lifecycle: descriptor.Lifecycle, Now: time.Now()}
	if descriptor.SessionFile != "" {
		if info, ok := ReadSessionInfo(descriptor.SessionFile); ok && info.State != nil && *info.State == "archived" {
			input.SessionArchived = true
		}
		if owner := LiveLeaseOwnerFor(s.options.AgentDir, descriptor.SessionFile); owner != nil {
			input.LiveLeasePID = owner.PID
		}
	}
	input.BusyRecordedAt = latestBusyRecordedAt(records)
	return input
}

func (s *Supervisor) recordedWorkerIsLive(_ context.Context, descriptor WorkerDescriptor) bool {
	if descriptor.PID == 0 || descriptor.PID > uint64(^uint32(0)) {
		return true
	}
	pid := uint32(descriptor.PID)
	var alive *bool
	if observedAlive, err := IsProcessAlive(pid); err == nil {
		alive = &observedAlive
	}
	return RecordedProcessAlive(alive, descriptor.ProcessStartID, GetProcessStartID(pid))
}
func (s *Supervisor) recordedWorkerIsGone(_ context.Context, descriptor WorkerDescriptor) bool {
	if descriptor.PID > uint64(^uint32(0)) {
		return false
	}
	var alive *bool
	if observedAlive, err := IsProcessAlive(uint32(descriptor.PID)); err == nil {
		alive = &observedAlive
	}
	return WorkerProcessIdentityGone(descriptor.PID, alive, descriptor.ProcessStartID, GetProcessStartID(uint32(descriptor.PID)))
}

func (s *Supervisor) reserveUnusedOrphanJournal(descriptor *WorkerDescriptor) {
	path := orphanJournalPath(s.descriptorDir, descriptor.WorkerID+"-"+uuid.NewString())
	descriptor.OrphanProcessJournalPath = &path
}

func (s *Supervisor) noteWorkerGeneration(resident *ResidentWorker, instance *string) {
	value := ""
	if instance != nil {
		value = *instance
	}
	s.rosterMu.Lock()
	s.roster.NoteWorkerGeneration(resident.WorkerID, value)
	s.rosterMu.Unlock()
}

// HandleWorkerRegister authenticates a worker registration and refreshes its in-memory identity.
func (s *Supervisor) HandleWorkerRegister(ctx context.Context, commandID, typeName string, registration WorkerRegistration, token string) DaemonResponse {
	fail := func(message string) DaemonResponse {
		return DaemonResponse{Type: typeName, ID: &commandID, Success: false, Error: &message}
	}
	if s.shuttingDown.Load() {
		return fail("Supervisor is shutting down")
	}
	if registration.ActiveSessionID == "" || registration.SocketPath == "" || registration.PID <= 0 || uint64(registration.PID) > uint64(^uint32(0)) {
		return fail("Session worker registration is missing identity fields")
	}
	if registration.SessionID != nil && *registration.SessionID == "" {
		registration.SessionID = nil
	}
	if registration.WorkerInstanceID != nil && *registration.WorkerInstanceID == "" {
		registration.WorkerInstanceID = nil
	}
	guard := sync.OnceFunc(s.registry.AdoptionGuard(registration.ActiveSessionID))
	defer guard()
	resident := s.registry.Get(registration.ActiveSessionID)
	rearmMonitor := false
	if resident == nil {
		var err error
		resident, err = s.adoptRegisteredWorker(ctx, registration, token)
		if err != nil {
			return fail(err.Error())
		}
	} else {
		rearmMonitor = resident.DescriptorSnapshot().PID != uint64(registration.PID)
	}

	startID := GetProcessStartID(uint32(registration.PID))
	orphanDescriptor := WorkerDescriptor{WorkerID: registration.ActiveSessionID}
	s.reserveUnusedOrphanJournal(&orphanDescriptor)
	if !s.launchDrain.admit() {
		return fail("Supervisor is shutting down")
	}
	if s.shuttingDown.Load() {
		s.launchDrain.done()
		return fail("Supervisor is shutting down")
	}
	resident.mu.Lock()
	descriptor := cloneWorkerDescriptor(resident.Descriptor)
	if descriptor.AuthenticationToken != token {
		resident.mu.Unlock()
		s.launchDrain.done()
		return fail("Session worker authentication failed")
	}
	if descriptor.StopRequestedAt != nil || resident.route.StopRequested() || resident.route.Retired() || resident.stopDescriptorRetired {
		resident.mu.Unlock()
		s.launchDrain.done()
		return fail(TombstonedRegistrationRefusal(registration.ActiveSessionID))
	}
	pidChanged := descriptor.PID != uint64(registration.PID)
	previousInstance := descriptor.WorkerInstanceID
	owned := resident.ownedProcess
	if owned != nil && owned.child != nil && !pidChanged && descriptor.ProcessStartID == nil && startID != nil &&
		previousInstance != nil && *previousInstance != "" && registration.WorkerInstanceID != nil &&
		*previousInstance == *registration.WorkerInstanceID && sameWorkerGeneration(descriptor, owned.descriptor) &&
		uint64(owned.child.ID()) == descriptor.PID {
		enriched := cloneWorkerDescriptor(owned.descriptor)
		enriched.ProcessStartID = startID
		// Replace rather than mutate: stop retirement may hold the old pointer outside the lock.
		resident.ownedProcess = &ownedWorkerProcess{child: owned.child, descriptor: enriched}
	}
	orphan := OrphanGenerationFromDescriptor(descriptor.PID, descriptor.OrphanProcessJournalPath)
	if orphan != nil && uint64(orphan.PID) != uint64(registration.PID) {
		orphan = nil
	}
	if pidChanged {
		descriptor.OrphanProcessJournalPath = orphanDescriptor.OrphanProcessJournalPath
	}
	descriptor.PID = uint64(registration.PID)
	if startID != nil {
		descriptor.ProcessStartID = startID
	}
	descriptor.SocketPath = registration.SocketPath
	descriptor.WorkerInstanceID = registration.WorkerInstanceID
	if registration.SessionID != nil {
		value := *registration.SessionID
		descriptor.RootSessionID = &value
	}
	descriptor.Lifecycle = "ready"
	instanceChanged := previousInstance == nil && descriptor.WorkerInstanceID != nil
	if previousInstance != nil && descriptor.WorkerInstanceID == nil {
		instanceChanged = true
	} else if previousInstance != nil && descriptor.WorkerInstanceID != nil {
		instanceChanged = *previousInstance != *descriptor.WorkerInstanceID
	}
	if instanceChanged {
		// Reject predecessor updates before readers can see the replacement descriptor.
		s.noteWorkerGeneration(resident, descriptor.WorkerInstanceID)
	}
	resident.Descriptor = descriptor
	resident.mu.Unlock()

	sessionID := descriptor.RootSessionID
	var sessionFile *string
	if descriptor.SessionFile != "" {
		value := descriptor.SessionFile
		sessionFile = &value
	}
	if err := s.RecordSessionBinding(registration.ActiveSessionID, sessionID, sessionFile); err != nil {
		s.launchDrain.done()
		return fail(err.Error())
	}
	if rearmMonitor {
		s.spawnMonitor(resident, nil, uint64(registration.PID), orphan)
	}
	record := s.registry.RecordRegistration(registration, time.Now().UTC().Format(time.RFC3339Nano))
	s.launchDrain.done()
	verb := "registered"
	if record.Epoch > 1 {
		verb = "re-registered"
	}
	s.logLine(fmt.Sprintf("session worker %s %s (epoch %d, pid %d)", registration.ActiveSessionID, verb, record.Epoch, registration.PID))
	guard()
	if record.Epoch == 1 && !resident.RosterFamilySeedOwnedByCreate() {
		root := descriptor.SessionFile
		if root == "" && descriptor.CreateCommand.SessionPath != nil {
			root = *descriptor.CreateCommand.SessionPath
		}
		if root != "" {
			s.SpawnRosterRegistrationSeed(ctx, root)
		}
	}
	s.refreshRosterEntry(ctx, resident)
	return DaemonResponse{Type: typeName, ID: &commandID, Success: true, Data: map[string]any{
		"workerId":             registration.ActiveSessionID,
		"sessionId":            registration.SessionID,
		"supervisorGeneration": WorkerSupervisorPID(os.Getpid()),
		"supervisorPid":        os.Getpid(),
		"epoch":                record.Epoch,
	}}
}

func (s *Supervisor) adoptRegisteredWorker(ctx context.Context, registration WorkerRegistration, token string) (*ResidentWorker, error) {
	path := filepath.Join(s.descriptorDir, registration.ActiveSessionID+".json")
	raw, err := workerdescriptors.Read(path)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("%s: %s", UnknownSessionWorkerPrefix, registration.ActiveSessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("descriptor read failed for %s: %w", registration.ActiveSessionID, err)
	}
	descriptor, err := decodeWorkerDescriptor(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid descriptor %s: %w", path, err)
	}
	if err := ValidateDescriptor(descriptor, s.options.SocketPath); err != nil {
		return nil, err
	}
	if descriptor.AuthenticationToken != token {
		return nil, fmt.Errorf("Session worker authentication failed")
	}
	BackfillOrphanJournalPath(s.descriptorDir, &descriptor)
	orphan := OrphanGenerationFromDescriptor(descriptor.PID, descriptor.OrphanProcessJournalPath)
	if orphan != nil && uint64(orphan.PID) != uint64(registration.PID) {
		orphan = nil
	}
	resident := NewResidentWorker(registration.ActiveSessionID, descriptor, path)
	s.applyIdentityPending(ctx, resident)
	if resident.DescriptorSnapshot().StopRequestedAt != nil {
		startID := GetProcessStartID(uint32(registration.PID))
		if err := resident.UpdateDescriptor(func(d *WorkerDescriptor) error {
			if d.PID != uint64(registration.PID) {
				s.reserveUnusedOrphanJournal(d)
				d.PID = uint64(registration.PID)
			}
			d.ProcessStartID = startID
			return nil
		}, PersistWorker); err != nil {
			s.logLine(fmt.Sprintf("could not persist tombstoned worker %s registration identity: %v", registration.ActiveSessionID, err))
		}
		s.finishTombstonedStop(ctx, resident, true)
		return nil, errors.New(TombstonedRegistrationRefusal(registration.ActiveSessionID))
	}
	if err := s.connectWorker(ctx, resident, workerConnectDeadline()); err != nil {
		return nil, err
	}
	quarantined := !s.refreshRosterEntry(ctx, resident)
	if quarantined {
		resident.MarkIdentityQuarantined()
	}
	admitted := s.launchDrain.admit()
	if admitted && !s.shuttingDown.Load() {
		resident.Transition(SessionCreated)
		s.registry.Insert(resident)
		s.spawnMonitor(resident, nil, uint64(registration.PID), orphan)
		s.launchDrain.done()
		if quarantined {
			s.spawnIdentityReconciliationRetry(resident)
		}
		return resident, nil
	}
	if admitted {
		s.launchDrain.done()
	}
	resident.mu.Lock()
	epoch := resident.connectionEpoch
	resident.mu.Unlock()
	s.NoteWorkerConnectionLost(ctx, resident, epoch)
	return nil, errors.New("Supervisor is shutting down")
}
