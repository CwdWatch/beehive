package daemon

import (
	"context"
	"database/sql"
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

	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/types"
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
	SessionPath    string
	home, token    string
	once           sync.Once
	mu             sync.Mutex
	idle           *sync.Cond
	released       bool
	appendInFlight int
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
func init() {
	db.Register(db.Migration{Area: "leases", Version: 1, SQL: `CREATE TABLE session_leases (session_path TEXT PRIMARY KEY, token TEXT NOT NULL, pid INTEGER NOT NULL, process_start_id TEXT, active_session_id TEXT, created_at TEXT NOT NULL)`})
	db.RegisterImporter(db.Importer{Area: "leases", Run: importLegacyLeases})
}

func readLeaseOwner(dir string) (*leaseOwner, error) {
	b, err := os.ReadFile(filepath.Join(dir, "owner.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		return nil, err
	}
	for _, key := range []string{"version", "token", "pid", "sessionPath", "createdAt"} {
		if value, ok := fields[key]; !ok || string(value) == "null" {
			return nil, fmt.Errorf("corrupt lease %s: missing %s", dir, key)
		}
	}
	var owner leaseOwner
	if err := json.Unmarshal(b, &owner); err != nil {
		return nil, err
	}
	return &owner, nil
}

func importLegacyLeases(ctx context.Context, home string, d *db.DB) error {
	src := filepath.Join(home, "session-leases")
	entries, err := os.ReadDir(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		for _, entry := range entries {
			if !entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".lock") {
				continue
			}
			owner, err := readLeaseOwner(filepath.Join(src, entry.Name()))
			if err != nil {
				return err
			}
			if owner == nil {
				continue
			}
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO session_leases VALUES (?, ?, ?, ?, ?, ?)`, CanonicalSessionPath(owner.SessionPath), owner.Token, owner.PID, owner.ProcessStartID, owner.ActiveSessionID, owner.CreatedAt)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	dest := db.LegacyDir(home, "leases")
	if err := os.MkdirAll(dest, 0700); err != nil {
		return err
	}
	return os.Rename(src, filepath.Join(dest, "session-leases"))
}

func queryLease(row *sql.Row) (*leaseOwner, error) {
	var o leaseOwner
	err := row.Scan(&o.Token, &o.PID, &o.ProcessStartID, &o.ActiveSessionID, &o.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (e *SessionAlreadyActiveError) ErrorInfo() map[string]any {
	return map[string]any{"sessionPath": e.SessionPath, "activeSessionId": e.ActiveSessionID}
}
func processAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	if runtime.GOOS == "darwin" {
		return types.IsProcessAlive(pid)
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

func leaseProcessStartID(pid int) *string {
	if pid <= 0 || pid > 1<<31-1 {
		return nil
	}
	return types.ProcessStartID(uint32(pid))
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
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return nil
	}
	o, err := queryLease(d.QueryRow(`SELECT token, pid, process_start_id, active_session_id, created_at FROM session_leases WHERE session_path = ?`, CanonicalSessionPath(sessionPath)))
	if err != nil || !ownerAlive(o) {
		return nil
	}
	return &LiveLeaseOwner{PID: o.PID, ActiveSessionID: o.ActiveSessionID}
}

func AcquireRuntimeSessionLease(sessionPath, agentDir string) (*SessionLease, error) {
	canonical := CanonicalSessionPath(sessionPath)
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return nil, err
	}
	token := fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	pid := uint32(os.Getpid())
	var active *string
	if id := os.Getenv(SessionLeaseOwnerIDEnv); id != "" {
		active = &id
	}
	err = d.Tx(context.Background(), func(tx *sql.Tx) error {
		o, err := queryLease(tx.QueryRow(`SELECT token, pid, process_start_id, active_session_id, created_at FROM session_leases WHERE session_path = ?`, canonical))
		if err != nil {
			return err
		}
		if ownerAlive(o) {
			who := "another process (pid " + strconv.Itoa(int(o.PID)) + ")"
			if o.ActiveSessionID != nil && *o.ActiveSessionID != "" {
				who = *o.ActiveSessionID
			}
			holder := o.PID
			return &SessionAlreadyActiveError{SessionPath: canonical, ActiveSessionID: o.ActiveSessionID, Owner: who, HolderPID: &holder}
		}
		_, err = tx.Exec(`INSERT INTO session_leases VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(session_path) DO UPDATE SET token=excluded.token, pid=excluded.pid, process_start_id=excluded.process_start_id, active_session_id=excluded.active_session_id, created_at=excluded.created_at`, canonical, token, pid, leaseProcessStartID(os.Getpid()), active, time.Now().UTC().Format(time.RFC3339Nano))
		return err
	})
	if err != nil {
		return nil, err
	}
	lease := &SessionLease{SessionPath: canonical, home: agentDir, token: token}
	lease.idle = sync.NewCond(&lease.mu)
	return lease, nil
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
		for l.appendInFlight != 0 {
			l.idle.Wait()
		}
		l.mu.Unlock()
		d, err := db.OpenHome(l.home)
		if err == nil {
			_, _ = d.Exec(`DELETE FROM session_leases WHERE session_path = ? AND token = ?`, l.SessionPath, l.token)
		}
	})
}
func (l *SessionLease) WithOwnedMutation(path string, action func() error) error {
	if l == nil {
		return os.ErrPermission
	}
	l.mu.Lock()
	if l.released || CanonicalSessionPath(path) != l.SessionPath {
		l.mu.Unlock()
		return errors.New("session lease does not own append target")
	}
	l.appendInFlight++
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.appendInFlight--
		if l.appendInFlight == 0 {
			l.idle.Broadcast()
		}
		l.mu.Unlock()
	}()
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
	d, err := db.OpenHome(agentDir)
	if err != nil {
		return 0
	}
	removed := 0
	_ = d.Tx(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT session_path, token, pid, process_start_id, active_session_id, created_at FROM session_leases`)
		if err != nil {
			return err
		}
		type item struct {
			path  string
			owner leaseOwner
		}
		var dead []item
		for rows.Next() {
			var i item
			if err := rows.Scan(&i.path, &i.owner.Token, &i.owner.PID, &i.owner.ProcessStartID, &i.owner.ActiveSessionID, &i.owner.CreatedAt); err != nil {
				rows.Close()
				return err
			}
			if !ownerAlive(&i.owner) {
				dead = append(dead, i)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		for _, i := range dead {
			if _, err := tx.Exec(`DELETE FROM session_leases WHERE session_path = ? AND token = ?`, i.path, i.owner.Token); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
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
	return AcquireRuntimeSessionLease(path, l.home)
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
