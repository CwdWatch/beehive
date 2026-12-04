package daemon

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	MaxConsecutiveFailures uint32 = 5
	StableLifetimeMS       uint64 = 30_000
	BaseRestartBackoffMS   uint64 = 250
	MaxRestartBackoffMS    uint64 = 30_000
	RestartBackoffEnv             = "BEEHIVE_DAEMON_RESTART_BACKOFF_BASE_MS"
)

// NextFailureCount resets to one after a worker proves stable for the configured lifetime.
func NextFailureCount(current uint32, spawnedAtMS, nowMS uint64) uint32 {
	if spawnedAtMS > 0 && nowMS >= spawnedAtMS && nowMS-spawnedAtMS >= StableLifetimeMS {
		return 1
	}
	return current + 1
}

// RestartBackoffMS applies the capped exponential crash-loop delay.
func RestartBackoffMS(failures uint32, override string) uint64 {
	base := BaseRestartBackoffMS
	if n, err := strconv.ParseUint(strings.TrimSpace(override), 10, 64); err == nil && n > 0 {
		base = n
	}
	shift := failures
	if shift > 0 {
		shift--
	}
	if shift > 7 {
		shift = 7
	}
	if base > MaxRestartBackoffMS>>shift {
		return MaxRestartBackoffMS
	}
	delay := base << shift
	if delay > MaxRestartBackoffMS {
		return MaxRestartBackoffMS
	}
	return delay
}

// SupervisionFailure captures the crash-loop bookkeeping performed after an
// observed worker exit. GiveUp is true once the consecutive failure cap is crossed.
type SupervisionFailure struct {
	Consecutive uint32
	BackoffMS   uint64
	GiveUp      bool
}

// RecordWorkerFailure advances the restart state for one observed crash.
func RecordWorkerFailure(current uint32, spawnedAtMS, nowMS uint64, override string) SupervisionFailure {
	next := NextFailureCount(current, spawnedAtMS, nowMS)
	return SupervisionFailure{Consecutive: next, BackoffMS: RestartBackoffMS(next, override), GiveUp: next > MaxConsecutiveFailures}
}

// WorkerExitInput is the immutable observation used to decide whether an exit is
// intentional, stale, terminal, or eligible for restart.
type WorkerExitInput struct {
	StopRequested     bool
	ShuttingDown      bool
	MonitorSuperseded bool
}

type WorkerExitAction uint8

const (
	WorkerExitIntentional WorkerExitAction = iota
	WorkerExitSuperseded
	WorkerExitGiveUp
	WorkerExitRestart
)

type WorkerExitDecision struct {
	Action  WorkerExitAction
	Failure SupervisionFailure
}

// DecideWorkerExit applies the watch-loop fences before crash bookkeeping. A
// superseded monitor never mutates failure state; an intentional stop never restarts.
func DecideWorkerExit(input WorkerExitInput, currentFailures uint32, spawnedAtMS, nowMS uint64, override string) WorkerExitDecision {
	if input.StopRequested || input.ShuttingDown {
		return WorkerExitDecision{Action: WorkerExitIntentional}
	}
	if input.MonitorSuperseded {
		return WorkerExitDecision{Action: WorkerExitSuperseded}
	}
	failure := RecordWorkerFailure(currentFailures, spawnedAtMS, nowMS, override)
	if failure.GiveUp {
		return WorkerExitDecision{Action: WorkerExitGiveUp, Failure: failure}
	}
	return WorkerExitDecision{Action: WorkerExitRestart, Failure: failure}
}

// WorkerMonitorGeneration is the synchronous ownership fence for successive
// watchers attached to one resident. Claim before scheduling the goroutine.
type WorkerMonitorGeneration struct{ epoch atomic.Uint64 }

func (g *WorkerMonitorGeneration) Claim() uint64               { return g.epoch.Add(1) }
func (g *WorkerMonitorGeneration) IsCurrent(epoch uint64) bool { return g.epoch.Load() == epoch }

// WorkerWatchOperations are the ordered crash-path effects performed only by
// the monitor that still owns the resident generation.
type WorkerWatchOperations interface {
	NoteWorkerExited(string)
	CloseChildrenOfDeadParent(context.Context, *ResidentWorker)
	PersistFailureCount(*ResidentWorker, uint32)
	GiveUpWorker(context.Context, *ResidentWorker)
	RestartDelay(uint64) time.Duration
	RelaunchWorker(context.Context, *ResidentWorker) (WorkerProcess, error)
	ArmWorkerMonitor(*ResidentWorker, WorkerProcess)
	LogWorkerFailure(string)
}

// HandleWorkerExit executes crash recovery after the caller has observed the
// process exit. Stopped and superseded generations return before crash bookkeeping.
func HandleWorkerExit(ctx context.Context, ops WorkerWatchOperations, resident *ResidentWorker, decision WorkerExitDecision) {
	switch decision.Action {
	case WorkerExitIntentional:
		ops.NoteWorkerExited("normal")
		return
	case WorkerExitSuperseded:
		return
	case WorkerExitGiveUp:
		ops.NoteWorkerExited("crash")
		ops.CloseChildrenOfDeadParent(ctx, resident)
		ops.PersistFailureCount(resident, decision.Failure.Consecutive)
		ops.GiveUpWorker(ctx, resident)
		return
	case WorkerExitRestart:
		ops.NoteWorkerExited("crash")
		ops.CloseChildrenOfDeadParent(ctx, resident)
		ops.PersistFailureCount(resident, decision.Failure.Consecutive)
		timer := time.NewTimer(ops.RestartDelay(decision.Failure.BackoffMS))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		child, err := ops.RelaunchWorker(ctx, resident)
		if err != nil {
			ops.LogWorkerFailure(err.Error())
			return
		}
		ops.ArmWorkerMonitor(resident, child)
	}
}

// OrphanGeneration is immutable cleanup identity for one worker process lifetime.
type OrphanGeneration struct {
	PID  uint32
	Path string
}

func OrphanGenerationFromDescriptor(pid uint64, path *string) *OrphanGeneration {
	if pid == 0 || pid > uint64(^uint32(0)) || path == nil {
		return nil
	}
	return &OrphanGeneration{PID: uint32(pid), Path: *path}
}

type OrphanProcessReaper func(path string, pid uint32)

// SpawnedWorker keeps the process handle and its cleanup journal generation
// together so a descriptor replacement cannot redirect cleanup to another child.
type SpawnedWorker struct {
	Child  WorkerProcess
	Orphan *OrphanGeneration
	Reap   OrphanProcessReaper
}

func (w *SpawnedWorker) ID() uint32 {
	if w == nil || w.Child == nil {
		return 0
	}
	return w.Child.ID()
}
func (w *SpawnedWorker) Kill() error {
	if err := w.Child.Kill(); err != nil {
		return err
	}
	if w.Orphan != nil && w.Reap != nil {
		w.Reap(w.Orphan.Path, w.Orphan.PID)
	}
	return nil
}
