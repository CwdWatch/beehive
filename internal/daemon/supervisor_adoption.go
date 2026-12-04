package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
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
	descriptors, err := LoadDescriptors(s.descriptorDir, s.options.SocketPath)
	if err != nil {
		return err
	}
	const maxConcurrent = adoptionConcurrency
	semaphore := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup
	var counts [5]atomic.Uint64
	for _, descriptor := range descriptors {
		descriptor := descriptor
		path := filepath.Join(s.descriptorDir, descriptor.WorkerID+".json")
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case semaphore <- struct{}{}:
			case <-ctx.Done():
				counts[AdoptionFailed].Add(1)
				return
			}
			defer func() { <-semaphore }()
			outcome := s.adoptPersistedWorker(ctx, path, descriptor)
			counts[outcome].Add(1)
		}()
	}
	wg.Wait()
	total := uint64(0)
	for _, count := range counts {
		total += count.Load()
	}
	if total > 0 {
		s.noteWorkerAdoption(counts[AdoptionAdoptedLive].Load(), counts[AdoptionRevived].Load(), counts[AdoptionSkippedIdle].Load(), counts[AdoptionStopped].Load(), counts[AdoptionFailed].Load())
	}
	for _, resident := range s.registry.List() {
		s.scheduleOwnedWorkerCleanup(resident)
	}
	s.spawnRosterBootSeed()
	s.logLine(fmt.Sprintf("boot adoption settled: %d adopted, %d revived, %d idle, %d stopped, %d failed", counts[AdoptionAdoptedLive].Load(), counts[AdoptionRevived].Load(), counts[AdoptionSkippedIdle].Load(), counts[AdoptionStopped].Load(), counts[AdoptionFailed].Load()))
	return nil
}

type persistedWorkerDescriptor struct {
	Path       string
	Descriptor WorkerDescriptor
}

// adoptPersistedWorker serializes descriptor adoption against self-registration and either
// connects the live socket, revives journal-proven interrupted work, or leaves idle workers down.
func (s *Supervisor) adoptPersistedWorker(ctx context.Context, path string, descriptor WorkerDescriptor) AdoptionOutcome {
	workerID := descriptor.WorkerID
	guard := s.registry.AdoptionGuard(workerID)
	defer guard()
	if s.registry.Get(workerID) != nil {
		s.logLine(fmt.Sprintf("session worker %s already registered; skipping descriptor adoption", workerID))
		return AdoptionAdoptedLive
	}
	alive := s.recordedWorkerIsLive(ctx, descriptor) && CanConnectWorker(descriptor.SocketPath, 500*time.Millisecond)
	resident := NewResidentWorker(workerID, descriptor, path)
	s.applyIdentityPending(ctx, resident)
	if descriptor.StopRequestedAt != nil {
		s.finishTombstonedStop(ctx, resident, alive)
		return AdoptionStopped
	}
	pid := descriptor.PID
	var child WorkerProcess
	var err error
	if alive {
		err = s.connectWorker(ctx, resident, WorkerConnectDeadline())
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
		journal, openErr := OpenWorkerRecoveryJournal(descriptor.RecoveryJournalPath)
		if openErr != nil {
			s.logLine(fmt.Sprintf("could not read recovery journal for %s: %v", workerID, openErr))
			return AdoptionFailed
		}
		if !journal.ReadInterrupted() {
			s.logLine(fmt.Sprintf("session worker %s was idle at exit; not revived", workerID))
			return AdoptionSkippedIdle
		}
		if veto := CheckRevival(s.revivalInput(descriptor, journal)); veto != nil {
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
		s.spawnMonitor(resident, child, child.ID(), nil)
	} else {
		s.spawnMonitor(resident, nil, pid, nil)
	}
	s.refreshRosterEntry(ctx, resident)
	s.logLine(fmt.Sprintf("adopted session worker %s (was alive: %t)", workerID, alive))
	if alive {
		return AdoptionAdoptedLive
	}
	return AdoptionRevived
}

func (s *Supervisor) recordedWorkerIsLive(ctx context.Context, descriptor WorkerDescriptor) bool {
	if descriptor.PID == 0 {
		return true
	}
	alive, observed := ProcessIdentity(uint32(descriptor.PID))
	return RecordedProcessAlive(alive, descriptor.ProcessStartID, observed)
}
func (s *Supervisor) recordedWorkerIsGone(ctx context.Context, descriptor WorkerDescriptor) bool {
	return !s.recordedWorkerIsLive(ctx, descriptor)
}

// HandleWorkerRegister authenticates boot/self-registration, repairs durable identity before
// routing, and arms monitoring for the actual registered process.
func (s *Supervisor) HandleWorkerRegister(ctx context.Context, commandID, typeName string, registration WorkerRegistration, token string) DaemonResponse {
	fail := func(message string) DaemonResponse {
		return DaemonResponse{Type: typeName, ID: &commandID, Success: false, Error: &message}
	}
	if s.shuttingDown.Load() {
		return fail("Supervisor is shutting down")
	}
	if registration.ActiveSessionID == "" || registration.SocketPath == "" || registration.PID == 0 {
		return fail("Session worker registration is missing identity fields")
	}
	guard := s.registry.AdoptionGuard(registration.ActiveSessionID)
	defer guard()
	resident := s.registry.Get(registration.ActiveSessionID)
	if resident == nil {
		var err error
		resident, err = s.adoptRegisteredWorker(ctx, registration, token)
		if err != nil {
			return fail(err.Error())
		}
	}
	if resident.Descriptor.AuthenticationToken != token {
		return fail("Session worker authentication failed")
	}
	pidChanged := resident.Descriptor.PID != registration.PID
	resident.Descriptor.PID = registration.PID
	resident.Descriptor.SocketPath = registration.SocketPath
	if registration.SessionID != nil {
		resident.Descriptor.RootSessionID = *registration.SessionID
	}
	if resident.Descriptor.WorkerInstanceID != registration.WorkerInstanceID {
		s.noteWorkerGeneration(resident, registration.WorkerInstanceID)
	}
	s.RecordSessionBinding(registration.ActiveSessionID, registration.SessionID, &resident.Descriptor.SessionFile)
	if err := s.persistDescriptor(resident); err != nil {
		return fail(fmt.Sprintf("persist worker registration: %v", err))
	}
	if pidChanged {
		s.spawnMonitor(resident, nil, uint64(registration.PID), nil)
	}
	record := s.registry.RecordRegistration(registration, time.Now().UTC().Format(time.RFC3339Nano))
	s.refreshRosterEntry(ctx, resident)
	return DaemonResponse{Type: typeName, ID: &commandID, Success: true, Data: map[string]any{"workerId": registration.ActiveSessionID, "sessionId": registration.SessionID, "epoch": record.Epoch}}
}

func (s *Supervisor) adoptRegisteredWorker(ctx context.Context, registration WorkerRegistration, token string) (*ResidentWorker, error) {
	path := filepath.Join(s.descriptorDir, registration.ActiveSessionID+".json")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("unknown session worker: %s", registration.ActiveSessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("descriptor read failed for %s: %w", registration.ActiveSessionID, err)
	}
	var descriptor WorkerDescriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, fmt.Errorf("invalid descriptor %s: %w", path, err)
	}
	if err := ValidateWorkerDescriptor(descriptor, s.options.SocketPath); err != nil {
		return nil, err
	}
	if descriptor.AuthenticationToken != token {
		return nil, fmt.Errorf("Session worker authentication failed")
	}
	resident := NewResidentWorker(registration.ActiveSessionID, descriptor, path)
	s.applyIdentityPending(ctx, resident)
	if descriptor.StopRequestedAt != nil {
		s.finishTombstonedStop(ctx, resident, true)
		return nil, fmt.Errorf("registration refused: worker stop is in progress")
	}
	if err := s.connectWorker(ctx, resident, WorkerConnectDeadline()); err != nil {
		return nil, err
	}
	if !s.refreshRosterEntry(ctx, resident) {
		resident.MarkIdentityQuarantined()
		s.spawnIdentityReconciliationRetry(resident)
	}
	resident.Transition(SessionCreated)
	s.registry.Insert(resident)
	s.spawnMonitor(resident, nil, uint64(registration.PID), nil)
	return resident, nil
}
