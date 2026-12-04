package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	RLM_LEDGER_DIR         = "rlm-ledger"
	RLM_LEDGER_MAX_BYTES   = 32 << 20
	RLM_LEDGER_MAX_RECORDS = 100000
)

type RLMFactoryTag struct {
	SpecID string `json:"specId"`
	RunID  string `json:"runId"`
}
type RLMChildLedger struct {
	mu   sync.Mutex
	path string
}

func NewRLMChildLedger(agentDir, sessionsDir string) *RLMChildLedger {
	return &RLMChildLedger{path: filepath.Join(agentDir, RLM_LEDGER_DIR, filepath.Base(sessionsDir)+".jsonl")}
}

// Append writes one v1 record as a single O_APPEND write.
func (l *RLMChildLedger) Append(record map[string]any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0700); err != nil {
		return err
	}
	record["v"] = 1
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	n, writeErr := f.Write(payload)
	if writeErr == nil && n != len(payload) {
		writeErr = fmt.Errorf("short RLM ledger append")
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

// Read replays bounded ledger records, skipping malformed lines but failing closed on size/count limits.
func (l *RLMChildLedger) Read() ([]ReplayLedgerEdge, []error, error) {
	stat, err := os.Stat(l.path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if stat.Size() > RLM_LEDGER_MAX_BYTES {
		return nil, nil, fmt.Errorf("RLM ledger exceeds size limit")
	}
	f, err := os.Open(l.path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), int(RLM_LEDGER_MAX_BYTES))
	data := make([]byte, 0, stat.Size())
	count := 0
	for scanner.Scan() {
		count++
		if count > RLM_LEDGER_MAX_RECORDS {
			return nil, nil, fmt.Errorf("RLM ledger exceeds record limit")
		}
		data = append(data, scanner.Bytes()...)
		data = append(data, '\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	edges, errs := ReplayLedger(data)
	return edges, errs, nil
}
