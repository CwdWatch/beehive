package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// RecoveryJournalOwnerIsGone applies the journal-owner proof used before retiring
// a recovery journal. Unknown liveness is never treated as proof of death.
func RecoveryJournalOwnerIsGone(processAlive *bool, expectedStartID, currentStartID *string) bool {
	if processAlive == nil {
		return false
	}
	if !*processAlive {
		return true
	}
	return expectedStartID != nil && currentStartID != nil && *expectedStartID != *currentStartID
}

// WorkerProcessIdentityGone reports whether a known PID is dead or has been
// reused by a different process. PID zero and out-of-range identities prove nothing.
func WorkerProcessIdentityGone(pid uint64, processAlive *bool, expectedStartID, currentStartID *string) bool {
	if pid == 0 || pid > uint64(^uint32(0)) {
		return false
	}
	return RecoveryJournalOwnerIsGone(processAlive, expectedStartID, currentStartID)
}

// WorkerStopOperations is the supervisor-owned side-effect boundary for stopping a
// resident worker. PersistStopTombstone must durably record intent before any route
// or process action; RetireWorkerAfterStop may remove the descriptor only after
// proving the process is gone.
type WorkerStopOperations interface {
	PersistStopTombstone(context.Context, *ResidentWorker) error
	TransitionWorker(*ResidentWorker, WorkerTransition)
	RouteWorkerCommand(context.Context, *ResidentWorker, string, uint64) error
	RetireWorkerAfterStop(context.Context, *ResidentWorker, bool) bool
	WorkerIsClientOwned(*ResidentWorker) bool
	FinalizeOwnedWorkerStop(context.Context, *ResidentWorker)
	RemoveWorker(context.Context, *ResidentWorker)
	BroadcastHeartbeatsChanged()
	PassivateRosterWorker(context.Context, *ResidentWorker, bool)
	LogWorkerStop(string)
}

// StopWorker preserves the durable stop ordering: write tombstone first, then
// stop routing, request graceful shutdown, retire only when safe, and settle
// registry/roster state even when the worker does not answer shutdown.
func StopWorker(ctx context.Context, ops WorkerStopOperations, resident *ResidentWorker) error {
	if err := ops.PersistStopTombstone(ctx, resident); err != nil {
		return err
	}
	ops.TransitionWorker(resident, RetireStopped)
	if err := ops.RouteWorkerCommand(ctx, resident, "shutdown", RouteTimeout()); err != nil {
		ops.LogWorkerStop("shutdown request failed: " + err.Error())
	}
	ops.RetireWorkerAfterStop(ctx, resident, false)
	ephemeral := ops.WorkerIsClientOwned(resident)
	if ephemeral {
		ops.FinalizeOwnedWorkerStop(ctx, resident)
	}
	ops.RemoveWorker(ctx, resident)
	ops.BroadcastHeartbeatsChanged()
	ops.PassivateRosterWorker(ctx, resident, ephemeral)
	return nil
}

// FinishPlainKillStop completes the durable half of a kill command regardless
// of its forwarding result. Unlike a resumable stop, the archived tombstone and
// scheduled-job cleanup are owned by the implementation hook.
type PlainKillStopOperations interface {
	StopWorker(context.Context, *ResidentWorker) error
	FinalizeArchivedWorkerStop(context.Context, *ResidentWorker, map[string]any)
	LogWorkerStop(string)
}

func FinishPlainKillStop(ctx context.Context, ops PlainKillStopOperations, resident *ResidentWorker, rest map[string]any) {
	if err := ops.StopWorker(ctx, resident); err != nil {
		ops.LogWorkerStop("stop after kill failed; stop remains retryable: " + err.Error())
		return
	}
	ops.FinalizeArchivedWorkerStop(ctx, resident, rest)
}

// TombstonedStopOperations provides the recovery/adoption stop legs. The archive
// flag distinguishes irreversible kill from resumable per-session shutdown.
type TombstonedStopOperations interface {
	ArchiveOnStop(context.Context, *ResidentWorker) bool
	TransitionWorker(*ResidentWorker, WorkerTransition)
	ConnectWorkerForStop(context.Context, *ResidentWorker, time.Time) error
	RouteWorkerCommand(context.Context, *ResidentWorker, string, time.Duration) error
	FinalizeArchivedWorkerStop(context.Context, *ResidentWorker) bool
	FinalizeOwnedWorkerStop(context.Context, *ResidentWorker)
	RetireWorkerAfterStop(context.Context, *ResidentWorker, bool) bool
	WorkerIsClientOwned(*ResidentWorker) bool
	LogWorkerStop(string)
}

// FinishTombstonedStop completes a stop interrupted by a supervisor restart.
// It retries the original command when the process is alive and retains the
// descriptor whenever finalization or process retirement is not proven.
func FinishTombstonedStop(ctx context.Context, ops TombstonedStopOperations, resident *ResidentWorker, alive bool) {
	kill := ops.ArchiveOnStop(ctx, resident)
	if alive {
		ops.TransitionWorker(resident, RequestStop)
		command := "shutdown"
		if kill {
			command = "kill"
		}
		deadline := time.Now().Add(time.Second)
		if ops.ConnectWorkerForStop(ctx, resident, deadline) == nil {
			if remaining := time.Until(deadline); remaining > 0 {
				_ = ops.RouteWorkerCommand(ctx, resident, command, remaining)
			}
		}
	}
	if kill {
		if ops.FinalizeArchivedWorkerStop(ctx, resident) && ops.RetireWorkerAfterStop(ctx, resident, false) {
			ops.LogWorkerStop("finished tombstoned kill stop")
		} else {
			ops.LogWorkerStop("tombstoned kill stop unsettled; descriptor retained")
		}
		return
	}
	if ops.WorkerIsClientOwned(resident) {
		ops.FinalizeOwnedWorkerStop(ctx, resident)
	}
	if ops.RetireWorkerAfterStop(ctx, resident, false) {
		ops.LogWorkerStop("finished tombstoned per-session stop")
	}
}

// WorkerIdlePassivationOperations owns the settings read, permit fence and
// existing graceful-stop implementation used by worker-requested passivation.
type WorkerIdlePassivationOperations interface {
	FindWorkerByToken(context.Context, string) (*ResidentWorker, bool)
	WorkerIsClientOwned(*ResidentWorker) bool
	IdleEvictionMinutes(context.Context) (uint64, bool, error)
	TryAcquireWorkerEvictionFence(*ResidentWorker) (func(), bool)
	StopWorkerWithEvictionFence(context.Context, *ResidentWorker, func()) error
	LogWorkerStop(string)
}

// HandleWorkerIdlePassivation re-reads the setting after authentication, checks
// the reported threshold, and defers the stop when an in-flight route holds a permit.
func HandleWorkerIdlePassivation(ctx context.Context, ops WorkerIdlePassivationOperations, token string, reported *uint64) (bool, error) {
	resident, ok := ops.FindWorkerByToken(ctx, token)
	if !ok || resident == nil {
		return false, fmt.Errorf("Worker authentication failed")
	}
	if ops.WorkerIsClientOwned(resident) {
		return false, fmt.Errorf("Idle passivation is refused for a client-owned worker")
	}
	threshold, enabled, err := ops.IdleEvictionMinutes(ctx)
	if err != nil {
		return false, err
	}
	if !enabled {
		return true, nil
	}
	if reported != nil && *reported != threshold {
		return true, nil
	}
	release, acquired := ops.TryAcquireWorkerEvictionFence(resident)
	if !acquired {
		return true, nil
	}
	if err := ops.StopWorkerWithEvictionFence(ctx, resident, release); err != nil {
		return false, fmt.Errorf("idle passivation stop failed: %w", err)
	}
	ops.LogWorkerStop(fmt.Sprintf("worker passivated idle (idleEvictionMinutes=%d)", threshold))
	return true, nil
}

// RLMChildTombstoneOperations connects a supervisor resident to the durable spawn
// ledger. Ledger deletion is authoritative; display-file reconciliation is best effort.
type RLMChildTombstoneOperations interface {
	RLMChildIdentity(*ResidentWorker) (sessionFile, sessionDir, childID string, err error)
	AppendRLMChildDeletion(context.Context, string, string, string) error
	LogWorkerStop(string)
}

// TombstoneRLMChild records topology deletion before writing the display tombstone.
// Existing prompt/model metadata is retained when it can be read from the child dir.
func TombstoneRLMChild(ctx context.Context, ops RLMChildTombstoneOperations, resident *ResidentWorker, childID, reason string) error {
	sessionFile, sessionDir, descriptorChildID, err := ops.RLMChildIdentity(resident)
	if err != nil {
		return err
	}
	if sessionFile == "" {
		return fmt.Errorf("deleted RLM subagent has no session file")
	}
	if sessionDir == "" {
		sessionDir = filepath.Dir(sessionFile)
	}
	if childID == "" {
		childID = descriptorChildID
	}
	if childID == "" {
		return fmt.Errorf("deleted RLM subagent is missing its child id")
	}
	if err := ops.AppendRLMChildDeletion(ctx, childID, sessionFile, reason); err != nil {
		return fmt.Errorf("tombstone RLM subagent %s: %w", childID, err)
	}
	entry := ReadRLMSubagentDisplay(sessionDir)
	tombstone := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: childID, SessionDir: sessionDir, SessionFile: sessionFile, Status: "deleted"}
	if entry != nil {
		tombstone.SessionName = entry.SessionName
		tombstone.SessionFile = entry.SessionFile
		tombstone.RLMParentNodeID = entry.RLMParentNodeID
		tombstone.Prompt = entry.Prompt
		tombstone.SpawnCode = entry.SpawnCode
		tombstone.Model = entry.Model
		tombstone.CreatedAt = entry.CreatedAt
	}
	if _, err := WriteRLMSubagentDisplay(tombstone); err != nil {
		ops.LogWorkerStop(fmt.Sprintf("failed to reconcile display entry for tombstoned RLM subagent %s: %v", childID, err))
	}
	return nil
}

// persistStopTombstoneStop durably records the stop variant before routing it.
func (s *Supervisor) persistStopTombstoneStop(_ context.Context, resident *ResidentWorker) error {
	resident.mu.Lock()
	descriptor := resident.Descriptor
	resident.mu.Unlock()
	cleanup := &StopCleanupDescriptor{SessionFile: descriptor.SessionFile, StopRequestedAt: descriptor.StopRequestedAt, ArchiveOnStop: descriptor.ArchiveOnStop}
	persist := func(value *StopCleanupDescriptor) error {
		resident.mu.Lock()
		defer resident.mu.Unlock()
		oldAt, oldArchive := resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop
		resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop = value.StopRequestedAt, value.ArchiveOnStop
		if err := PersistWorker(resident.DescriptorPath, resident.Descriptor); err != nil {
			if oldAt == nil {
				resident.Descriptor.StopRequestedAt, resident.Descriptor.ArchiveOnStop = oldAt, oldArchive
				return err
			}
		}
		return nil
	}
	transition := func() { resident.Transition(RequestStop) }
	return PersistSessionStopIntent(cleanup, time.Now().UTC().Format(time.RFC3339Nano), persist, transition)
}
