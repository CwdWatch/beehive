package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

const SessionLeasesEnabledEnv = "BEEHIVE_INTERNAL_SESSION_LEASES"
const SessionLeaseOwnerIDEnv = "BEEHIVE_INTERNAL_SESSION_LEASE_OWNER_ID"

type leaseOwner struct {
	Version         uint32  `json:"version"`
	Token           string  `json:"token"`
	PID             uint32  `json:"pid"`
	ProcessStartID  *string `json:"processStartId,omitempty"`
	ActiveSessionID *string `json:"activeSessionId,omitempty"`
	SessionPath     string  `json:"sessionPath"`
	CreatedAt       string  `json:"createdAt"`
}
type SessionAlreadyActiveError struct {
	SessionPath     string
	ActiveSessionID *string
	Owner           string
	HolderPID       *uint32
}

func (e *SessionAlreadyActiveError) Error() string {
	return fmt.Sprintf("Session is already active in %s: %s", e.Owner, e.SessionPath)
}

type LiveLeaseOwner struct {
	PID             uint32
	ActiveSessionID *string
}
type SessionLease struct {
	SessionPath      string
	directory, token string
	once             sync.Once
	mu               sync.Mutex
	released         bool
	appendInFlight   int
}

func CanonicalSessionPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	tail := []string{}
	cur := abs
	for {
		real, e := filepath.EvalSymlinks(cur)
		if e == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return filepath.Clean(real)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
func leaseDir(agentDir, sessionPath string) string {
	sum := sha256.Sum256([]byte(CanonicalSessionPath(sessionPath)))
	return filepath.Join(agentDir, "session-leases", hex.EncodeToString(sum[:])+".lock")
}
func readLeaseOwner(dir string) (*leaseOwner, error) {
	b, e := os.ReadFile(filepath.Join(dir, "owner.json"))
	if errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	var fields map[string]json.RawMessage
	if e = json.Unmarshal(b, &fields); e != nil {
		return nil, fmt.Errorf("corrupt session lease owner file: %s: %w", filepath.Join(dir, "owner.json"), e)
	}
	for _, key := range []string{"version", "token", "pid", "sessionPath", "createdAt"} {
		if value, ok := fields[key]; !ok || string(value) == "null" {
			return nil, fmt.Errorf("corrupt session lease owner file: %s: missing or null %s", filepath.Join(dir, "owner.json"), key)
		}
	}
	var o leaseOwner
	if e = json.Unmarshal(b, &o); e != nil {
		return nil, fmt.Errorf("corrupt session lease owner file: %s: %w", filepath.Join(dir, "owner.json"), e)
	}
	return &o, nil
}

func (e *SessionAlreadyActiveError) ErrorInfo() map[string]any {
	return map[string]any{"sessionPath": e.SessionPath, "activeSessionId": e.ActiveSessionID}
}
func leaseReclaimable(owner *leaseOwner) bool { return !ownerAlive(owner) }
func isRenameTargetContention(err error) bool {
	return errors.Is(err, os.ErrExist) || errors.Is(err, syscall.ENOTEMPTY)
}

func processAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	err := syscall.Kill(int(pid), 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	if runtime.GOOS == "linux" {
		data, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if e == nil {
			end := strings.LastIndexByte(string(data), ')')
			if end >= 0 {
				fields := strings.Fields(string(data[end+1:]))
				if len(fields) > 0 && fields[0] == "Z" {
					return false
				}
			}
		}
	}
	return true
}

// leaseProcessStartID returns the persisted process identity used to detect PID reuse.
func leaseProcessStartID(pid int) *string {
	if runtime.GOOS != "linux" {
		return platformLeaseProcessStartID(pid)
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil
	}
	// comm is parenthesized and may contain spaces; fields after its final ')' start at field 3.
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return nil
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) <= 19 {
		return nil
	}
	value := "proc:" + fields[19]
	return &value
}
func ownerAlive(o *leaseOwner) bool {
	if o == nil || !processAlive(o.PID) {
		return false
	}
	if o.ProcessStartID == nil {
		return true
	}
	current := leaseProcessStartID(int(o.PID))
	return current == nil || *current == *o.ProcessStartID
}
func LiveLeaseOwnerFor(agentDir, sessionPath string) *LiveLeaseOwner {
	o, e := readLeaseOwner(leaseDir(agentDir, sessionPath))
	if e != nil || !ownerAlive(o) {
		return nil
	}
	return &LiveLeaseOwner{PID: o.PID, ActiveSessionID: o.ActiveSessionID}
}

type leaseGuardWait int

const (
	fastGuard leaseGuardWait = iota
	throughStaleGuard
)

// withLeaseGuard serializes lease-directory mutations and only reclaims an old
// guard when its owner is provably dead (a missing owner is reclaimable).
func withLeaseGuard(dir string, wait leaseGuardWait, action func() (any, error)) (any, error) {
	guard := dir + ".guard"
	attempts := 0
	deadline := time.Time{}
	if wait == throughStaleGuard {
		deadline = time.Now().Add(5500 * time.Millisecond)
	}
	for {
		err := os.Mkdir(guard, 0700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		attempts++
		if (wait == fastGuard && attempts >= 100) || (wait == throughStaleGuard && time.Now().After(deadline)) {
			return nil, fmt.Errorf("Could not coordinate session lease: %s", dir)
		}
		if info, e := os.Stat(guard); e == nil && time.Since(info.ModTime()) > 5*time.Second {
			owner, e := readLeaseOwner(dir)
			if e == nil && !ownerAlive(owner) {
				_ = os.Remove(guard)
				continue
			}
		}
		time.Sleep(time.Duration(10+attempts%5) * time.Millisecond)
	}
	defer os.Remove(guard)
	return action()
}

func reclaimStaleLease(dir string) bool {
	stale := fmt.Sprintf("%s.stale-%d-%d", dir, os.Getpid(), time.Now().UnixNano())
	if err := os.Rename(dir, stale); err == nil {
		_ = os.RemoveAll(stale)
		return true
	} else if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return false
}

func AcquireRuntimeSessionLease(sessionPath, agentDir string) (*SessionLease, error) {
	canonical := CanonicalSessionPath(sessionPath)
	dir := leaseDir(agentDir, canonical)
	if e := os.MkdirAll(filepath.Dir(dir), 0700); e != nil {
		return nil, e
	}
	guard := dir + ".guard"
	deadline := time.Now().Add(5*time.Second + 500*time.Millisecond)
	for {
		e := os.Mkdir(guard, 0700)
		if e == nil {
			break
		}
		if !errors.Is(e, os.ErrExist) {
			return nil, e
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("could not coordinate session lease: %s", dir)
		}
		if info, err := os.Stat(guard); err == nil && time.Since(info.ModTime()) > 5*time.Second {
			o, readErr := readLeaseOwner(dir)
			if readErr == nil && !ownerAlive(o) {
				_ = os.Remove(guard)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(guard)
	for i := 0; i < 3; i++ {
		token := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
		candidate := dir + fmt.Sprintf(".candidate-%d", time.Now().UnixNano())
		if e := os.Mkdir(candidate, 0700); e != nil {
			return nil, e
		}
		pid := uint32(os.Getpid())
		owner := leaseOwner{Version: 1, Token: token, PID: pid, ProcessStartID: leaseProcessStartID(os.Getpid()), SessionPath: canonical, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
		if id := os.Getenv(SessionLeaseOwnerIDEnv); id != "" {
			owner.ActiveSessionID = &id
		}
		b, _ := json.MarshalIndent(owner, "", "  ")
		if e := os.WriteFile(filepath.Join(candidate, "owner.json"), append(b, '\n'), 0600); e != nil {
			_ = os.RemoveAll(candidate)
			return nil, e
		}
		e := os.Rename(candidate, dir)
		if e == nil {
			return &SessionLease{SessionPath: canonical, directory: dir, token: token}, nil
		}
		_ = os.RemoveAll(candidate)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if !errors.Is(e, os.ErrExist) && !errors.Is(e, syscall.ENOTEMPTY) {
			return nil, e
		}
		o, re := readLeaseOwner(dir)
		if re != nil {
			return nil, re
		}
		if ownerAlive(o) {
			var active *string
			if o.ActiveSessionID != nil && *o.ActiveSessionID != "" {
				active = o.ActiveSessionID
			}
			who := "another process"
			if active != nil {
				who = *active
			} else {
				who = "another process (pid " + strconv.Itoa(int(o.PID)) + ")"
			}
			pid := o.PID
			return nil, &SessionAlreadyActiveError{SessionPath: canonical, ActiveSessionID: active, Owner: who, HolderPID: &pid}
		}
		if !reclaimStaleLease(dir) {
			continue
		}
	}
	o, e := readLeaseOwner(dir)
	if e != nil {
		return nil, e
	}
	if ownerAlive(o) {
		var active *string
		if o.ActiveSessionID != nil && *o.ActiveSessionID != "" {
			active = o.ActiveSessionID
		}
		who := "another process"
		if active != nil {
			who = *active
		} else {
			who = "another process (pid " + strconv.Itoa(int(o.PID)) + ")"
		}
		pid := o.PID
		return nil, &SessionAlreadyActiveError{SessionPath: canonical, ActiveSessionID: active, Owner: who, HolderPID: &pid}
	}
	return nil, fmt.Errorf("could not acquire session lease: %s", canonical)
}
func AcquireSessionLease(sessionPath, agentDir string) (*SessionLease, error) {
	if sessionPath == "" {
		return nil, nil
	}
	enabled := strings.ToLower(os.Getenv(SessionLeasesEnabledEnv))
	if enabled != "1" && enabled != "true" && enabled != "yes" {
		return nil, nil
	}
	return AcquireRuntimeSessionLease(sessionPath, agentDir)
}
func (l *SessionLease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.mu.Lock()
		l.released = true
		l.mu.Unlock()
		deadline := time.Now().Add(10 * time.Second)
		for {
			l.mu.Lock()
			active := l.appendInFlight
			l.mu.Unlock()
			if active == 0 || time.Now().After(deadline) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		guard := l.directory + ".guard"
		lockDeadline := time.Now().Add(time.Second)
		for os.Mkdir(guard, 0700) != nil {
			if time.Now().After(lockDeadline) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		defer os.Remove(guard)
		o, e := readLeaseOwner(l.directory)
		if e == nil && o != nil && o.Token == l.token {
			_ = os.RemoveAll(l.directory)
		}
	})
}
func (l *SessionLease) WithOwnedMutation(path string, action func() error) error {
	if l == nil {
		return os.ErrPermission
	}
	l.mu.Lock()
	l.appendInFlight++
	l.mu.Unlock()
	defer func() { l.mu.Lock(); l.appendInFlight--; l.mu.Unlock() }()
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released || CanonicalSessionPath(path) != l.SessionPath {
		return errors.New("session lease does not own append target")
	}
	return action()
}
func (l *SessionLease) Append(path string, data []byte) error {
	return l.WithOwnedMutation(path, func() error {
		f, e := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer f.Close()
		_, e = f.Write(data)
		return e
	})
}
func (l *SessionLease) AcquireTarget(path, agentDir string) (*SessionLease, error) {
	return AcquireRuntimeSessionLease(path, agentDir)
}
func ReclaimDeadOwnerLeases(agentDir string) int {
	entries, err := os.ReadDir(filepath.Join(agentDir, "session-leases"))
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		path := filepath.Join(agentDir, "session-leases", entry.Name())
		if !entry.IsDir() {
			continue
		}
		if strings.HasSuffix(entry.Name(), ".lock") {
			result, guardErr := withLeaseGuard(path, fastGuard, func() (any, error) {
				owner, e := readLeaseOwner(path)
				if e != nil {
					return false, e
				}
				if ownerAlive(owner) {
					return false, nil
				}
				return reclaimStaleLease(path), nil
			})
			if guardErr == nil && result == true {
				removed++
			}
		} else if strings.Contains(entry.Name(), ".lock.stale-") {
			if os.RemoveAll(path) == nil {
				removed++
			}
		}
	}
	return removed
}

func leaseProcessAlive(pid int) bool { return pid > 0 && processAlive(uint32(pid)) }

func GetProcessStartID(pid uint32) *string { return leaseProcessStartID(int(pid)) }
func IsProcessAlive(pid uint32) (bool, error) {
	if pid == 0 {
		return false, nil
	}
	if runtime.GOOS == "windows" {
		return processAlive(pid), nil
	}
	if runtime.GOOS == "linux" {
		if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil {
			return processAlive(pid), nil
		}
		return false, nil
	}
	err := syscall.Kill(int(pid), 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, err
}
func (l *SessionLease) acquireTarget(path string) (*SessionLease, error) {
	return AcquireRuntimeSessionLease(path, filepath.Dir(filepath.Dir(l.directory)))
}
func (l *SessionLease) release() { l.Release() }
func (l *SessionLease) withOwnedMutation(path string, action func() error) error {
	return l.WithOwnedMutation(path, action)
}
func (l *SessionLease) append(path string, data []byte) error { return l.Append(path, data) }
func liveLeaseOwner(agentDir, sessionPath string) *LiveLeaseOwner {
	return LiveLeaseOwnerFor(agentDir, sessionPath)
}
func reclaimDeadOwnerLeases(agentDir string) int { return ReclaimDeadOwnerLeases(agentDir) }
