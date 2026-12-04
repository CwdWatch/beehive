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
	var o leaseOwner
	if e = json.Unmarshal(b, &o); e != nil {
		return nil, fmt.Errorf("corrupt session lease owner file: %s: %w", filepath.Join(dir, "owner.json"), e)
	}
	return &o, nil
}
func processAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	e := syscall.Kill(int(pid), 0)
	return e == nil || errors.Is(e, syscall.EPERM)
}

// leaseProcessStartID reads Linux procfs starttime, which distinguishes a reused pid.
func leaseProcessStartID(pid int) *string {
	if runtime.GOOS != "linux" {
		return nil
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
			o, _ := readLeaseOwner(dir)
			if !ownerAlive(o) {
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
		if !errors.Is(e, os.ErrExist) {
			if o, re := readLeaseOwner(dir); re == nil && ownerAlive(o) {
				var active *string
				var holder *uint32
				if o.ActiveSessionID != nil && *o.ActiveSessionID != "" {
					active = o.ActiveSessionID
				}
				holder = &o.PID
				who := "another process"
				if active != nil {
					who = *active
				} else {
					who = "another process (pid " + strconv.Itoa(int(o.PID)) + ")"
				}
				return nil, &SessionAlreadyActiveError{SessionPath: canonical, ActiveSessionID: active, Owner: who, HolderPID: holder}
			}
			_ = os.RemoveAll(dir)
		}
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
func (l *SessionLease) Append(path string, data []byte) error {
	if l == nil {
		return os.ErrPermission
	}
	if CanonicalSessionPath(path) != l.SessionPath {
		return errors.New("session lease does not own append target")
	}
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return errors.New("session lease has been released")
	}
	l.appendInFlight++
	l.mu.Unlock()
	defer func() { l.mu.Lock(); l.appendInFlight--; l.mu.Unlock() }()
	f, e := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = f.Write(data)
	return e
}
func ReclaimDeadOwnerLeases(agentDir string) int {
	entries, e := os.ReadDir(filepath.Join(agentDir, "session-leases"))
	if e != nil {
		return 0
	}
	n := 0
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		dir := filepath.Join(agentDir, "session-leases", entry.Name())
		o, e := readLeaseOwner(dir)
		if e == nil && !ownerAlive(o) {
			if os.RemoveAll(dir) == nil {
				n++
			}
		}
	}
	return n
}

func leaseProcessAlive(pid int) bool { return pid > 0 && processAlive(uint32(pid)) }
