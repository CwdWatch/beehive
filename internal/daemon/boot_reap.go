package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	reapTermGrace        = 2 * time.Second
	reapKillVerify       = time.Second
	reapStopForceTimeout = 10 * time.Second
	reapPollInterval     = 25 * time.Millisecond
)

type ReapKind uint8

const (
	ReapWorker ReapKind = iota
	ReapSupervisor
)

type ReapOutcome uint8

const (
	ReapAlreadyGone ReapOutcome = iota
	ReapTerm
	ReapKill
	ReapSurvived
)

// ReapTarget binds process signaling to the identity observed during discovery.
type ReapTarget struct {
	PID          uint32
	StartID      string
	WorkerSocket string
	Kind         ReapKind
}

// ReapProcess escalates TERM to KILL only while the target identity remains current.
// Probe must return false when the observed process is gone; signal returns whether delivery succeeded.
func ReapProcess(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, signal func(uint32, bool) bool, termGrace, killVerify time.Duration) ReapOutcome {
	if !identityCurrent(target) || !probe(target.PID) {
		return ReapAlreadyGone
	}
	send := func(kill bool) bool {
		if !identityCurrent(target) || !probe(target.PID) {
			return false
		}
		return signal(target.PID, kill)
	}
	if !send(false) {
		return ReapSurvived
	}
	if waitGone(ctx, target, identityCurrent, probe, termGrace) {
		return ReapTerm
	}
	if send(true) && waitGone(ctx, target, identityCurrent, probe, killVerify) {
		return ReapKill
	}
	return ReapSurvived
}

func waitGone(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, budget time.Duration) bool {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	ticker := time.NewTicker(reapPollInterval)
	defer ticker.Stop()
	for {
		if !identityCurrent(target) || !probe(target.PID) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		case <-ticker.C:
		}
	}
}

// StopProcess uses the CLI stop's longer force-verification budget.
func StopProcess(ctx context.Context, target ReapTarget, identityCurrent func(ReapTarget) bool, probe func(uint32) bool, signal func(uint32, bool) bool) ReapOutcome {
	return ReapProcess(ctx, target, identityCurrent, probe, signal, reapTermGrace, reapStopForceTimeout)
}

// IsProductBinary recognizes supported Beehive executable names from /proc/<pid>/exe.
func IsProductBinary(exe string) bool {
	base := filepath.Base(exe)
	return base == "beehive" || base == "bh-daemon"
}

// IsWorkerArgv checks the worker subcommand shape used by daemon workers.
func IsWorkerArgv(argv []string) bool {
	return len(argv) > 1 && IsProductBinary(argv[0]) && argv[1] == "worker"
}

func procArgv(pid uint32) ([]string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil, false
	}
	parts := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
	return parts, len(parts) > 0
}
func procEnvironment(pid uint32) (map[string]string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return nil, false
	}
	out := map[string]string{}
	for _, part := range strings.Split(string(data), "\x00") {
		k, v, ok := strings.Cut(part, "=")
		if ok {
			out[k] = v
		}
	}
	return out, true
}
func processStartID(pid uint32) (string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", false
	}
	close := strings.LastIndexByte(string(data), ')')
	if close < 0 {
		return "", false
	}
	fields := strings.Fields(string(data)[close+1:])
	if len(fields) <= 19 {
		return "", false
	}
	return fields[19], true
}
func bootReapProcessAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	err := syscall.Kill(int(pid), 0)
	return err == nil || err == syscall.EPERM
}

func openReapPidfd(pid uint32) (int, error) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return -1, syscall.ENOSYS
	}
	fd, _, errno := syscall.Syscall(434, uintptr(pid), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func signalReapPidfd(fd int, signal syscall.Signal) bool {
	_, _, errno := syscall.Syscall6(424, uintptr(fd), uintptr(signal), 0, 0, 0, 0)
	return errno == 0
}
func sameProcess(target ReapTarget) bool {
	if target.StartID == "" {
		return bootReapProcessAlive(target.PID)
	}
	id, ok := processStartID(target.PID)
	return ok && id == strings.TrimPrefix(target.StartID, "proc:")
}
func absProcessPath(pid uint32, value string) string {
	if filepath.IsAbs(value) {
		if abs, err := filepath.Abs(value); err == nil {
			return filepath.Clean(abs)
		}
		return filepath.Clean(value)
	}
	cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil {
		return ""
	}
	return filepath.Clean(filepath.Join(cwd, value))
}
func normalizeSocketPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(abs)
}

// DiscoverSameSocketWorkers scans Linux process records and admits only product worker roles bound to the requested socket.
func DiscoverSameSocketWorkers(socketPath string, protected map[uint32]struct{}, activeSession string) []ReapTarget {
	socket := normalizeSocketPath(socketPath)
	entries, _ := os.ReadDir("/proc")
	out := make([]ReapTarget, 0)
	for _, entry := range entries {
		pid64, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(pid64)
		if pid == uint32(os.Getpid()) {
			continue
		}
		if _, ok := protected[pid]; ok {
			continue
		}
		before, ok := processStartID(pid)
		if !ok {
			continue
		}
		argv, ok := procArgv(pid)
		if !ok || !IsWorkerArgv(argv) {
			continue
		}
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil || !IsProductBinary(exe) {
			continue
		}
		env, ok := procEnvironment(pid)
		if !ok {
			continue
		}
		if activeSession != "" && env[WorkerActiveSessionIDEnv] != activeSession {
			continue
		}
		if normalizeSocketPath(absProcessPath(pid, env[WorkerSupervisorSocketEnv])) != socket {
			continue
		}
		after, ok := processStartID(pid)
		if !ok || after != before {
			continue
		}
		workerSocket := env[WorkerSocketEnv]
		if workerSocket != "" && !IsOurWorkerSocket(workerSocket, socketPath) {
			workerSocket = ""
		}
		out = append(out, ReapTarget{PID: pid, StartID: before, WorkerSocket: workerSocket, Kind: ReapWorker})
	}
	return out
}

// IsOurWorkerSocket verifies that a socket file belongs to this supervisor's hashed endpoint family.
func IsOurWorkerSocket(path, supervisorSocket string) bool {
	if filepath.Base(filepath.Dir(path)) != filepath.Base(SocketDir()) {
		return false
	}
	base := filepath.Base(path)
	key := HashKey(supervisorSocket, 12)
	return strings.HasPrefix(base, "worker-"+key+"-") && filepath.Ext(base) == ".sock"
}

// StopReapTarget applies identity-checked TERM/KILL escalation to a discovered process.
func StopReapTarget(ctx context.Context, target ReapTarget, termGrace, verify time.Duration) ReapOutcome {
	identity := func(t ReapTarget) bool { return sameProcess(t) }
	probe := func(pid uint32) bool { return bootReapProcessAlive(pid) }
	signal := func(pid uint32, force bool) bool {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		return syscall.Kill(int(pid), sig) == nil
	}
	pidfd, err := openReapPidfd(target.PID)
	if err == nil {
		defer syscall.Close(pidfd)
		return ReapProcess(ctx, target, identity, probe, func(_ uint32, force bool) bool {
			sig := syscall.SIGTERM
			if force {
				sig = syscall.SIGKILL
			}
			return signalReapPidfd(pidfd, sig)
		}, termGrace, verify)
	}
	if err == syscall.ENOSYS {
		return ReapProcess(ctx, target, identity, probe, signal, termGrace, verify)
	}
	if identity(target) && probe(target.PID) {
		return ReapSurvived
	}
	return ReapAlreadyGone
}

// ReapPredecessorWorkers clears same-socket workers concurrently and removes their stale endpoints after exit.
func ReapPredecessorWorkers(ctx context.Context, socketPath string, protected map[uint32]struct{}) map[uint32]ReapOutcome {
	targets := DiscoverSameSocketWorkers(socketPath, protected, "")
	results := make(map[uint32]ReapOutcome, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, target := range targets {
		target := target
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcome := StopReapTarget(ctx, target, reapTermGrace, reapKillVerify)
			if target.WorkerSocket != "" && (outcome == ReapTerm || outcome == ReapKill) {
				if info, err := os.Lstat(target.WorkerSocket); err == nil && info.Mode()&os.ModeSocket != 0 {
					_ = os.Remove(target.WorkerSocket)
				}
			}
			mu.Lock()
			results[target.PID] = outcome
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results
}

// ProtectedWorkerPIDs loads live worker descriptors owned by this supervisor socket.
func ProtectedWorkerPIDs(agentDir, socketPath string) map[uint32]struct{} {
	protected := map[uint32]struct{}{}
	descriptorDir := filepath.Join(agentDir, "daemon-workers", HashKey(socketPath, 12))
	rows, err := os.ReadDir(descriptorDir)
	if err != nil {
		return protected
	}
	for _, row := range rows {
		if filepath.Ext(row.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(descriptorDir, row.Name()))
		if err != nil {
			continue
		}
		var d struct {
			Version uint32 `json:"version"`
			PID     uint32 `json:"pid"`
		}
		if json.Unmarshal(data, &d) != nil || d.Version != 2 || d.PID == 0 {
			continue
		}
		if bootReapProcessAlive(d.PID) {
			protected[d.PID] = struct{}{}
		}
	}
	return protected
}

// DiscoverSameSocketSupervisors finds product supervisor processes whose argv names this socket.
func DiscoverSameSocketSupervisors(socketPath string) []ReapTarget {
	socket := normalizeSocketPath(socketPath)
	entries, _ := os.ReadDir("/proc")
	out := make([]ReapTarget, 0)
	for _, entry := range entries {
		pid64, err := strconv.ParseUint(entry.Name(), 10, 32)
		if err != nil {
			continue
		}
		pid := uint32(pid64)
		if pid == uint32(os.Getpid()) {
			continue
		}
		before, ok := processStartID(pid)
		if !ok {
			continue
		}
		argv, ok := procArgv(pid)
		if !ok || len(argv) == 0 || !IsProductBinary(argv[0]) {
			continue
		}
		exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
		if err != nil || !IsProductBinary(exe) {
			continue
		}
		named := ""
		hasMode := false
		for i := 0; i+1 < len(argv); i++ {
			if argv[i] == "--daemon-socket" {
				named = argv[i+1]
				hasMode = containsArg(argv, "daemon")
				break
			}
			if argv[i] == "--socket" {
				named = argv[i+1]
				hasMode = containsArg(argv, "supervisor")
				break
			}
		}
		if named == "" || !hasMode || normalizeSocketPath(absProcessPath(pid, named)) != socket {
			continue
		}
		after, ok := processStartID(pid)
		if !ok || after != before {
			continue
		}
		out = append(out, ReapTarget{PID: pid, StartID: before, Kind: ReapSupervisor})
	}
	return out
}
func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// ReapSameSocketPredecessors concurrently clears the worker and wedged-supervisor lineage.
func ReapSameSocketPredecessors(ctx context.Context, socketPath string, protected map[uint32]struct{}) map[uint32]ReapOutcome {
	targets := DiscoverSameSocketWorkers(socketPath, protected, "")
	targets = append(targets, DiscoverSameSocketSupervisors(socketPath)...)
	results := make(map[uint32]ReapOutcome, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, target := range targets {
		target := target
		wg.Add(1)
		go func() {
			defer wg.Done()
			result := StopReapTarget(ctx, target, reapTermGrace, reapKillVerify)
			if target.WorkerSocket != "" && (result == ReapTerm || result == ReapKill) {
				if info, err := os.Lstat(target.WorkerSocket); err == nil && info.Mode()&os.ModeSocket != 0 {
					_ = os.Remove(target.WorkerSocket)
				}
			}
			mu.Lock()
			results[target.PID] = result
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results
}
