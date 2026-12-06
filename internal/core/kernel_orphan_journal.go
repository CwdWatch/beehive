package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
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
	b, e := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if e != nil {
		return "", false
	}
	s := string(b)
	i := strings.LastIndex(s, ") ")
	if i < 0 {
		return "", false
	}
	fields := strings.Fields(s[i+2:])
	if len(fields) < 20 {
		return "", false
	}
	return "proc:" + fields[19], true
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
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	b, _ := json.Marshal(r)
	_, _ = f.Write(append(b, '\n'))
	_ = f.Sync()
	_ = f.Close()
}
func ReadActiveOrphanProcesses(path string, ownerPID int64) ([]ActiveOrphanProcess, error) {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return []ActiveOrphanProcess{}, nil
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	latest := map[int]orphanJournalRecord{}
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 4096), 4*1024*1024)
	for scan.Scan() {
		var fields map[string]json.RawMessage
		if json.Unmarshal(scan.Bytes(), &fields) != nil || fields == nil {
			continue
		}
		var version, owner, pid int64
		var active *bool
		var recordedAt *string
		if json.Unmarshal(fields["version"], &version) != nil || version != 1 ||
			json.Unmarshal(fields["ownerPid"], &owner) != nil || owner != ownerPID ||
			json.Unmarshal(fields["pid"], &pid) != nil || pid <= 0 ||
			json.Unmarshal(fields["active"], &active) != nil || active == nil ||
			json.Unmarshal(fields["recordedAt"], &recordedAt) != nil || recordedAt == nil {
			continue
		}
		r := orphanJournalRecord{PID: int(int32(pid)), Active: *active}
		var kernelPID *int64
		if json.Unmarshal(fields["kernelPid"], &kernelPID) == nil && kernelPID != nil {
			value := int(int32(*kernelPID))
			r.KernelPID = &value
		}
		var startID *string
		if json.Unmarshal(fields["processStartId"], &startID) == nil {
			r.ProcessStartID = startID
		}
		latest[int(pid)] = r
	}
	if e = scan.Err(); e != nil {
		return nil, e
	}
	out := []ActiveOrphanProcess{}
	for _, r := range latest {
		if r.Active {
			out = append(out, ActiveOrphanProcess{r.PID, r.KernelPID, r.ProcessStartID})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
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
	orphans, e := ReadActiveOrphanProcesses(path, int64(os.Getpid()))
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
func ReapWorkerOrphanProcesses(path string, workerPID int) {
	if workerPID <= 0 {
		return
	}
	orphans, e := ReadActiveOrphanProcesses(filepath.Clean(path), int64(workerPID))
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
		_ = os.Remove(path)
	}
}

var _ = strconv.Itoa
