package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/csmoke66/beehive/internal/types"
)

const shutdownConvergenceTimeout = 10 * time.Second
const shutdownQuietPeriod = time.Second

type TrackedWorker struct {
	DescriptorPath, SupervisorSocketPath, WorkerSocketPath string
	PID                                                    uint32
	ProcessStartID                                         *string
	RecoveryJournalPath                                    string
}

// forceKillDaemon uses a graceful termination window, escalates once, and
// reports success only after the process identity is observed gone.
func forceKillDaemon(pid uint32) bool {
	killDaemon(pid)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !isAlive(pid) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = core.KillPID(int(pid), core.SignalKill)
	deadline = time.Now().Add(time.Second)
	for {
		if !isAlive(pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}
func killDaemon(pid uint32) {
	if pid > 0 {
		_ = core.KillPID(int(pid), core.SignalTerm)
	}
}
func isAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	status, e := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if e == nil {
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "State:") {
				return !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(line, "State:")), "Z")
			}
		}
	}
	return types.IsProcessAlive(pid)
}
func removeSocketFile(socketPath string) bool {
	e := os.Remove(socketPath)
	return e == nil || os.IsNotExist(e)
}

// findAllTrackedWorkers accepts only valid persisted descriptors. Missing or
// malformed records are never treated as permission to signal a process.
func findAllTrackedWorkers(agentDir string) []TrackedWorker {
	root := filepath.Join(agentDir, "daemon-workers")
	dirs, e := os.ReadDir(root)
	if e != nil {
		return nil
	}
	var workers []TrackedWorker
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		files, e := os.ReadDir(filepath.Join(root, dir.Name()))
		if e != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
				continue
			}
			if w, ok := readTrackedWorker(filepath.Join(root, dir.Name(), file.Name())); ok {
				workers = append(workers, w)
			}
		}
	}
	return workers
}
func readTrackedWorker(path string) (TrackedWorker, bool) {
	b, e := os.ReadFile(path)
	if e != nil {
		return TrackedWorker{}, false
	}
	var d struct {
		PID                  uint32  `json:"pid"`
		WorkerID             string  `json:"workerId"`
		SupervisorSocketPath string  `json:"supervisorSocketPath"`
		SocketPath           string  `json:"socketPath"`
		ProcessStartID       *string `json:"processStartId"`
		RecoveryJournalPath  string  `json:"recoveryJournalPath"`
	}
	if json.Unmarshal(b, &d) != nil || d.PID == 0 || d.WorkerID == "" || d.SupervisorSocketPath == "" || d.SocketPath == "" || d.RecoveryJournalPath == "" {
		return TrackedWorker{}, false
	}
	return TrackedWorker{path, d.SupervisorSocketPath, d.SocketPath, d.PID, d.ProcessStartID, d.RecoveryJournalPath}, true
}
func forceStopTrackedWorkers(supervisorSocketPath, agentDir string) []string {
	var failures []string
	for _, w := range findAllTrackedWorkers(agentDir) {
		if w.SupervisorSocketPath != supervisorSocketPath {
			continue
		}
		if !stopTrackedProcess(w.PID, w.ProcessStartID) {
			failures = append(failures, fmt.Sprintf("could not safely stop worker (pid %d)", w.PID))
			continue
		}
		_ = removeSocketFile(w.WorkerSocketPath)
		_ = os.Remove(w.DescriptorPath)
		_ = os.Remove(w.RecoveryJournalPath)
	}
	return failures
}
func stopTrackedProcess(pid uint32, expectedStartID *string) bool {
	if !isAlive(pid) {
		return true
	}
	if expectedStartID != nil && !sameProcessStartID(pid, *expectedStartID) {
		return false
	}
	_ = core.KillPID(int(pid), core.SignalTerm)
	deadline := time.Now().Add(500 * time.Millisecond)
	for isAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !isAlive(pid) {
		return true
	}
	if expectedStartID != nil && !sameProcessStartID(pid, *expectedStartID) {
		return false
	}
	_ = core.KillPID(int(pid), core.SignalKill)
	deadline = time.Now().Add(time.Second)
	for isAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	return !isAlive(pid)
}
func sameProcessStartID(pid uint32, expected string) bool {
	got := types.ProcessStartID(pid)
	return got != nil && *got == expected
}

// terminateVerifiedResiduals repeatedly scopes its census to root and only
// declares success after the listener set remains empty for a full quiet period.
func terminateVerifiedResiduals(root DaemonStateRoot, stopped, failed *[][2]string, handledPIDs map[uint32]struct{}) {
	started := time.Now()
	previous := ""
	havePrevious := false
	var quietSince *time.Time
	for {
		listeners := scanListeningDaemons(root)
		now := time.Now()
		if len(listeners) == 0 {
			havePrevious = false
			if quietSince == nil {
				v := now
				quietSince = &v
			}
			if quietSince != nil && now.Sub(*quietSince) >= shutdownQuietPeriod {
				return
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		quietSince = nil
		signature := listenerSignature(listeners)
		if now.Sub(started) >= shutdownConvergenceTimeout {
			recordResiduals(listeners, failed, "kept respawning during shutdown")
			return
		}
		if havePrevious && previous == signature {
			recordResiduals(listeners, failed, "remained after shutdown")
			return
		}
		previous, havePrevious = signature, true
		seen := map[uint32]bool{}
		for _, listener := range listeners {
			if seen[listener.PID] {
				continue
			}
			seen[listener.PID] = true
			_, alreadyReported := handledPIDs[listener.PID]
			if terminateVerifiedListener(listener) && !alreadyReported {
				*stopped = append(*stopped, [2]string{listener.SocketPath, fmt.Sprintf("stopped residual daemon process (pid %d)", listener.PID)})
			}
		}
	}
}
func recordResiduals(listeners []DiscoveredDaemonProcess, failed *[][2]string, reason string) {
	for _, listener := range listeners {
		identity := fmt.Sprintf("pid %d, process identity unavailable", listener.PID)
		if id := types.ProcessStartID(listener.PID); id != nil {
			identity = fmt.Sprintf("pid %d, start %s", listener.PID, *id)
		}
		*failed = append(*failed, [2]string{listener.SocketPath, fmt.Sprintf("daemon %s (%s)", reason, identity)})
	}
}
func terminateVerifiedListener(listener DiscoveredDaemonProcess) bool {
	startID := types.ProcessStartID(listener.PID)
	if startID == nil || !sameProcessStartID(listener.PID, *startID) {
		return false
	}
	_ = core.KillPID(int(listener.PID), core.SignalTerm)
	deadline := time.Now().Add(time.Second)
	for sameProcessStartID(listener.PID, *startID) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if sameProcessStartID(listener.PID, *startID) {
		_ = core.KillPID(int(listener.PID), core.SignalKill)
		deadline = time.Now().Add(time.Second)
		for sameProcessStartID(listener.PID, *startID) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return !sameProcessStartID(listener.PID, *startID)
}
func listenerSignature(listeners []DiscoveredDaemonProcess) string {
	parts := make([]string, 0, len(listeners))
	for _, l := range listeners {
		id := "unknown"
		if start := types.ProcessStartID(l.PID); start != nil {
			id = *start
		}
		parts = append(parts, fmt.Sprintf("%d:%s:%s", l.PID, id, l.SocketPath))
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

// KillDaemon safely terminates and verifies an unreachable daemon process.
func KillDaemon(pid int) error {
	if pid <= 0 || uint64(pid) > uint64(^uint32(0)) {
		return fmt.Errorf("invalid process id %d", pid)
	}
	if !forceKillDaemon(uint32(pid)) {
		return fmt.Errorf("could not confirm process %d stopped", pid)
	}
	return nil
}
