package daemon

import (
	"context"
	"math"
	"strconv"
	"time"
)

const (
	DefaultLostExitMS          uint64 = 5 * 60_000
	FirstSupervisorCheck              = 1500 * time.Millisecond
	SupervisorCheckInterval           = 5 * time.Second
	SupervisorCheckIntervalEnv        = "BEEHIVE_WORKER_SUPERVISOR_CHECK_INTERVAL_MS"
	SupervisorLostExitEnv             = "BEEHIVE_WORKER_SUPERVISOR_LOST_EXIT_MS"
	SupervisorConnectTimeout          = time.Second
)

// LostExitMS parses the TS Number(raw) contract: finite non-negative values survive.
func LostExitMS(raw string) uint64 {
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return DefaultLostExitMS
	}
	return uint64(value)
}

// LostExitMSFrom applies the default when no override is supplied.
func LostExitMSFrom(raw *string) uint64 {
	if raw == nil {
		return DefaultLostExitMS
	}
	return LostExitMS(*raw)
}

// SupervisorOrphanWorker exposes the worker state inspected by the orphan monitor.
type SupervisorOrphanWorker interface {
	SupervisorSocketPath() string
	ShutdownRequested() bool
	SupervisorClaimCount() int64
	HasOngoingSessionWork() bool
	UserBashRunning() bool
	DisposeKernel(context.Context) error
	RecordShutdownRecovery() error
	WriteRecoverySidecars()
	CloseListenerThenCleanupSocket(context.Context) error
	ExitProcess(int)
	LogOrphanExit(string)
}

// MonitorSupervisor runs the bounded supervisor availability checks for a worker lifetime.
// A live supervisor resets the absence window; work in flight postpones exit.
func MonitorSupervisor(ctx context.Context, worker SupervisorOrphanWorker, reachable func(context.Context, string, time.Duration) bool, exitWindow time.Duration, first, interval time.Duration) {
	if first <= 0 {
		first = FirstSupervisorCheck
	}
	if interval <= 0 {
		interval = SupervisorCheckInterval
	}
	delay := first
	var absent time.Time
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = interval
		if worker.ShutdownRequested() || worker.SupervisorClaimCount() > 0 {
			absent = time.Time{}
			continue
		}
		if reachable(ctx, worker.SupervisorSocketPath(), SupervisorConnectTimeout) {
			absent = time.Time{}
			continue
		}
		if absent.IsZero() {
			absent = time.Now()
		}
		if time.Since(absent) < exitWindow || worker.HasOngoingSessionWork() || worker.UserBashRunning() {
			continue
		}
		elapsed := uint64(time.Since(absent).Seconds())
		worker.LogOrphanExit("supervisor " + worker.SupervisorSocketPath() + " unreachable for " + strconv.FormatUint(elapsed, 10) + "s; exiting orphaned worker")
		_ = worker.DisposeKernel(ctx)
		_ = worker.RecordShutdownRecovery()
		worker.WriteRecoverySidecars()
		_ = worker.CloseListenerThenCleanupSocket(ctx)
		worker.ExitProcess(0)
		return
	}
}
