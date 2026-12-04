package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const RecoveryJournalSuffix = ".recovery.jsonl"
const OrphanJournalSuffix = ".orphans.jsonl"

func orphanJournalPath(dir, workerID string) string {
	return filepath.Join(dir, workerID+OrphanJournalSuffix)
}

// appendRecord writes one JSONL record and syncs it before returning.
func appendRecord(path string, record any) error { return appendRecords(path, []any{record}) }

// appendRecords batches encoded records into one write and durable sync.
func appendRecords(path string, records []any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create journal directory: %w", err)
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return fmt.Errorf("open journal %s: %w", path, e)
	}
	defer f.Close()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range records {
		if e = enc.Encode(r); e != nil {
			return e
		}
	}
	if _, e = f.Write(b.Bytes()); e != nil {
		return e
	}
	return f.Sync()
}

// decodeJournalLines validates complete UTF-8 JSONL; an unterminated malformed trailing fragment is ignored.
func decodeJournalLines(data []byte) ([]json.RawMessage, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 4096), 16*1024*1024)
	var out []json.RawMessage
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			out = append(out, json.RawMessage(`null`))
			continue
		}
		if !json.Valid(line) {
			if !bytes.HasSuffix(data, []byte("\n")) && bytes.HasSuffix(data, line) {
				break
			}
			return nil, fmt.Errorf("invalid journal JSON record")
		}
		out = append(out, append(json.RawMessage(nil), line...))
	}
	if e := sc.Err(); e != nil {
		return nil, e
	}
	return out, nil
}

// rewriteRecords atomically publishes a compacted journal.
func rewriteRecords(path string, records []any) error {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	tmp := path + fmt.Sprintf(".tmp-%d", os.Getpid())
	f, e := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	enc := json.NewEncoder(f)
	for _, r := range records {
		if e = enc.Encode(r); e != nil {
			f.Close()
			os.Remove(tmp)
			return e
		}
	}
	if e = f.Sync(); e != nil {
		f.Close()
		os.Remove(tmp)
		return e
	}
	if e = f.Close(); e != nil {
		os.Remove(tmp)
		return e
	}
	if e = os.Rename(tmp, path); e != nil {
		os.Remove(tmp)
		return e
	}
	return nil
}
func tailIsTorn(path string) (bool, error) {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return false, e
	}
	if info.Size() == 0 {
		return false, nil
	}
	var tail [1]byte
	if _, e = f.ReadAt(tail[:], info.Size()-1); e != nil {
		return false, e
	}
	return tail[0] != '\n', nil
}

// WorkerRecoveryRecord captures the last operation and busy state for one active session.
type WorkerRecoveryRecord struct {
	ActiveSessionID string  `json:"activeSessionId"`
	SessionID       string  `json:"sessionId"`
	SessionFile     *string `json:"sessionFile,omitempty"`
	Busy            bool    `json:"busy"`
	Operation       string  `json:"operation"`
	RecordedAt      string  `json:"recordedAt"`
}

func parseWorkerRecords(path string) (map[string]WorkerRecoveryRecord, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]WorkerRecoveryRecord{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read journal %s: %w", path, err)
	}
	lines, err := decodeJournalLines(data)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]WorkerRecoveryRecord)
	for _, line := range lines {
		if len(line) == 0 || string(line) == "null" {
			continue
		}
		var record WorkerRecoveryRecord
		if json.Unmarshal(line, &record) == nil && record.ActiveSessionID != "" {
			latest[record.ActiveSessionID] = record
		}
	}
	return latest, nil
}

// ReadLatestWorkerRecords returns the last durable record for each active session.
func ReadLatestWorkerRecords(path string) ([]WorkerRecoveryRecord, error) {
	latest, err := parseWorkerRecords(path)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]WorkerRecoveryRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, latest[id])
	}
	return out, nil
}

// ReadInterrupted reports whether the latest durable verdict proves work was in flight.
func ReadInterrupted(path string) bool {
	records, err := ReadLatestWorkerRecords(path)
	if err != nil {
		return false
	}
	for _, r := range records {
		if r.Busy {
			return true
		}
	}
	return false
}

// LatestBusyRecordedAt returns the newest recordedAt among busy recovery records.
func LatestBusyRecordedAt(path string) *string {
	records, err := ReadLatestWorkerRecords(path)
	if err != nil {
		return nil
	}
	var latest *string
	for i := range records {
		r := &records[i]
		if r.Busy && (latest == nil || r.RecordedAt > *latest) {
			value := r.RecordedAt
			latest = &value
		}
	}
	return latest
}

type WorkerRecoveryJournal struct {
	path   string
	latest map[string]WorkerRecoveryRecord
}

func OpenWorkerRecoveryJournal(path string) (*WorkerRecoveryJournal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	latest, err := parseWorkerRecords(path)
	if err != nil {
		return nil, err
	}
	if torn, e := tailIsTorn(path); e != nil {
		return nil, e
	} else if torn {
		records := make([]any, 0, len(latest))
		for _, record := range latest {
			records = append(records, record)
		}
		if err = rewriteRecords(path, records); err != nil {
			return nil, err
		}
	}
	return &WorkerRecoveryJournal{path: path, latest: latest}, nil
}
func (j *WorkerRecoveryJournal) GetLatest() []WorkerRecoveryRecord {
	ids := make([]string, 0, len(j.latest))
	for id := range j.latest {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]WorkerRecoveryRecord, 0, len(ids))
	for _, id := range ids {
		out = append(out, j.latest[id])
	}
	return out
}
func (j *WorkerRecoveryJournal) Record(activeSessionID, sessionID string, sessionFile *string, busy bool, operation string) error {
	if prev, ok := j.latest[activeSessionID]; ok && prev.Busy == busy && prev.Operation == operation && sameString(prev.SessionFile, sessionFile) {
		return nil
	}
	record := WorkerRecoveryRecord{ActiveSessionID: activeSessionID, SessionID: sessionID, SessionFile: sessionFile, Busy: busy, Operation: operation, RecordedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if err := appendRecord(j.path, record); err != nil {
		return err
	}
	j.latest[activeSessionID] = record
	allIdle := true
	for _, entry := range j.latest {
		if entry.Busy {
			allIdle = false
			break
		}
	}
	if allIdle {
		records := make([]any, 0, len(j.latest))
		for _, entry := range j.latest {
			records = append(records, entry)
		}
		return rewriteRecords(j.path, records)
	}
	return nil
}
func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
