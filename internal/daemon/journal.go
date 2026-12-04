package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const RecoveryJournalSuffix = ".recovery.jsonl"
const OrphanJournalSuffix = ".orphans.jsonl"

func OrphanJournalPath(dir, workerID string) string {
	return filepath.Join(dir, workerID+OrphanJournalSuffix)
}

// AppendRecord writes one JSONL record and syncs it before returning.
func AppendRecord(path string, record any) error { return AppendRecords(path, []any{record}) }

// AppendRecords batches encoded records into one write and durable sync.
func AppendRecords(path string, records []any) error {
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

// DecodeJournalLines validates complete UTF-8 JSONL; an unterminated malformed trailing fragment is ignored.
func DecodeJournalLines(data []byte) ([]json.RawMessage, error) {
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

// RewriteRecords atomically publishes a compacted journal.
func RewriteRecords(path string, records []any) error {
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
func TailIsTorn(path string) (bool, error) {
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
