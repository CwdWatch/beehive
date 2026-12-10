package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/csmoke66/beehive/internal/db"
	"github.com/csmoke66/beehive/internal/types"
)

const OrphanProcessJournalEnv = "BEEHIVE_INTERNAL_ORPHAN_PROCESS_JOURNAL"

type ActiveOrphanProcess struct {
	PID            int     `json:"pid"`
	KernelPID      *int    `json:"kernelPid,omitempty"`
	ProcessStartID *string `json:"processStartId,omitempty"`
}
type orphanJournalRecord struct {
	Version        int     `json:"version"`
	PID            int     `json:"pid"`
	OwnerPID       int     `json:"ownerPid"`
	Active         bool    `json:"active"`
	RecordedAt     string  `json:"recordedAt"`
	KernelPID      *int    `json:"kernelPid,omitempty"`
	ProcessStartID *string `json:"processStartId,omitempty"`
}

func orphanJournalPath() (string, bool) { p := os.Getenv(OrphanProcessJournalEnv); return p, p != "" }
func GetProcessStartID(pid int) (string, bool) {
	if pid <= 0 || pid > 1<<31-1 {
		return "", false
	}
	if id := types.ProcessStartID(uint32(pid)); id != nil {
		return *id, true
	}
	return "", false
}
func orphanJournalHome() (string, error) {
	home := os.Getenv("BEEHIVE_CODING_AGENT_DIR")
	if home == "" || home == "~" || strings.HasPrefix(home, "~/") {
		dir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		switch {
		case home == "":
			home = filepath.Join(dir, ".beehive")
		case home == "~":
			home = dir
		default:
			home = filepath.Join(dir, home[2:])
		}
	}
	return filepath.Abs(home)
}

func orphanJournalDB(home, path string) (*db.DB, string, error) {
	key, err := filepath.Rel(filepath.Join(home, "daemon-workers"), path)
	if err != nil {
		return nil, "", err
	}
	d, err := db.OpenHome(home)
	return d, filepath.ToSlash(key), err
}

func RecordOrphanProcessState(pid int, active bool) {
	path, ok := orphanJournalPath()
	if !ok || pid <= 0 {
		return
	}
	r := orphanJournalRecord{Version: 1, PID: pid, OwnerPID: os.Getpid(), Active: active, RecordedAt: time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)}
	if active {
		if id, ok := GetProcessStartID(pid); ok {
			r.ProcessStartID = &id
		}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	home, err := orphanJournalHome()
	if err != nil {
		return
	}
	d, key, err := orphanJournalDB(home, path)
	if err != nil {
		return
	}
	_ = d.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO journals_orphans VALUES(?,?,?,?) ON CONFLICT(journal,owner_pid,pid) DO UPDATE SET payload=excluded.payload", key, r.OwnerPID, pid, string(b))
		return err
	})
}

func ReadActiveOrphanProcesses(home, path string, ownerPID int64) ([]ActiveOrphanProcess, error) {
	d, key, err := orphanJournalDB(home, path)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query("SELECT payload FROM journals_orphans WHERE journal=? AND owner_pid=? ORDER BY pid", key, ownerPID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActiveOrphanProcess{}
	for rows.Next() {
		var payload string
		if err = rows.Scan(&payload); err != nil {
			return nil, err
		}
		var r orphanJournalRecord
		if err = json.Unmarshal([]byte(payload), &r); err != nil {
			return nil, err
		}
		if r.Active {
			out = append(out, ActiveOrphanProcess{r.PID, r.KernelPID, r.ProcessStartID})
		}
	}
	return out, rows.Err()
}
func IsOrphanProcessIdentityCurrent(o ActiveOrphanProcess) bool {
	if o.ProcessStartID == nil {
		return false
	}
	id, ok := GetProcessStartID(o.PID)
	return ok && id == *o.ProcessStartID
}
func shouldReapOrphan(o ActiveOrphanProcess) bool {
	return o.ProcessStartID == nil || IsOrphanProcessIdentityCurrent(o)
}
func KillOrphanProcess(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(-pid, syscall.SIGKILL) == nil || syscall.Kill(pid, syscall.SIGKILL) == nil
}
func ReapKernelOrphanProcesses(kernelPID int) {
	path, ok := orphanJournalPath()
	if !ok || kernelPID <= 0 {
		return
	}
	home, e := orphanJournalHome()
	if e != nil {
		return
	}
	orphans, e := ReadActiveOrphanProcesses(home, path, int64(os.Getpid()))
	if e != nil {
		return
	}
	for _, o := range orphans {
		if o.KernelPID == nil || *o.KernelPID != kernelPID || o.PID == kernelPID || !shouldReapOrphan(o) {
			continue
		}
		if KillOrphanProcess(o.PID) {
			RecordOrphanProcessState(o.PID, false)
		}
	}
}
func ReapWorkerOrphanProcesses(home, path string, workerPID int) {
	if workerPID <= 0 {
		return
	}
	orphans, e := ReadActiveOrphanProcesses(home, filepath.Clean(path), int64(workerPID))
	if e != nil {
		return
	}
	failed, safe := false, true
	for _, o := range orphans {
		if o.ProcessStartID == nil {
			safe = false
		}
		if shouldReapOrphan(o) && !KillOrphanProcess(o.PID) {
			failed = true
		}
	}
	if !failed || !safe {
		if d, key, err := orphanJournalDB(home, path); err == nil {
			_ = d.Tx(context.Background(), func(tx *sql.Tx) error {
				_, err := tx.Exec("DELETE FROM journals_orphans WHERE journal=? AND owner_pid=?", key, workerPID)
				return err
			})
		}
	}
}

var _ = strconv.Itoa
