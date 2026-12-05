package daemon

import (
	"context"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/types"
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

// SupervisorCheckCadence applies the positive-milliseconds test seam. A valid override
// controls both the initial delay and the repeating interval.
// SupervisorLostExitWindow reads the worker orphan-exit window override.
func SupervisorLostExitWindow() time.Duration {
	raw, ok := os.LookupEnv(SupervisorLostExitEnv)
	if !ok {
		return time.Duration(DefaultLostExitMS) * time.Millisecond
	}
	ms := LostExitMS(raw)
	return time.Duration(ms) * time.Millisecond
}

// SupervisorCheckCadenceFromEnv reads the optional monitor cadence override.
func SupervisorCheckCadenceFromEnv() (first, interval time.Duration) {
	raw, ok := os.LookupEnv(SupervisorCheckIntervalEnv)
	if !ok {
		return SupervisorCheckCadence(nil)
	}
	return SupervisorCheckCadence(&raw)
}

func SupervisorCheckCadence(raw *string) (first, interval time.Duration) {
	if raw != nil {
		ms, err := strconv.ParseUint(strings.TrimSpace(*raw), 10, 64)
		if err == nil && ms > 0 {
			d := time.Duration(ms) * time.Millisecond
			return d, d
		}
	}
	return FirstSupervisorCheck, SupervisorCheckInterval
}

// SupervisorReachable probes a Unix supervisor socket with the bounded source timeout.
func SupervisorReachable(ctx context.Context, socket string, timeout time.Duration) bool {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := types.ConnectTransport(dialCtx, socket)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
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

// StartSupervisorMonitor arms the worker's orphan monitor for its process lifetime.
func StartSupervisorMonitor(worker SupervisorOrphanWorker) {
	go MonitorSupervisorFromEnv(context.Background(), worker, SupervisorReachable)
}

// MonitorSupervisorFromEnv applies both documented environment overrides before arming.
func MonitorSupervisorFromEnv(ctx context.Context, worker SupervisorOrphanWorker, reachable func(context.Context, string, time.Duration) bool) {
	first, interval := SupervisorCheckCadenceFromEnv()
	MonitorSupervisor(ctx, worker, reachable, SupervisorLostExitWindow(), first, interval)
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
		exitOrphanedWorker(ctx, worker, absent)
		return
	}
}

// startSupervisorMonitor follows the worker lifetime with its orphan-exit monitor.
func startSupervisorMonitor(worker SupervisorOrphanWorker) { StartSupervisorMonitor(worker) }

// exitOrphanedWorker follows the same cleanup order as routed worker shutdown. The lease
// remains held until process exit so recovery writers cannot race dead-owner reclamation.
func exitOrphanedWorker(ctx context.Context, worker SupervisorOrphanWorker, absentSince time.Time) {
	elapsed := uint64(time.Since(absentSince).Seconds())
	worker.LogOrphanExit("supervisor " + worker.SupervisorSocketPath() + " unreachable for " + strconv.FormatUint(elapsed, 10) + "s; exiting orphaned worker")
	_ = worker.DisposeKernel(ctx)
	_ = worker.RecordShutdownRecovery()
	worker.WriteRecoverySidecars()
	_ = worker.CloseListenerThenCleanupSocket(ctx)
	worker.ExitProcess(0)
}
