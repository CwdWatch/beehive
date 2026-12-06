package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const AbortGraceMS uint64 = 10_000
const AbortForwardTimeoutMS uint64 = 5_000

// TerminalCompaction identifies a run whose abort did not settle before the grace deadline.
type TerminalCompaction struct {
	ActiveSessionID string
	Reason          string
}
type inFlightCompaction struct {
	id                      uint64
	activeSessionID, reason string
	abortRequested          bool
	synthetic, terminal     bool
}

// CompactionSupervision tracks a single live compaction and rejects stale watchers by epoch.
type CompactionSupervision struct {
	mu      sync.Mutex
	next    uint64
	current *inFlightCompaction
}

// Arm starts a run, replacing the previous epoch.
func (s *CompactionSupervision) Arm(activeSessionID, reason string) (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	carry := s.current != nil && s.current.synthetic && !s.current.terminal
	s.next++
	s.current = &inFlightCompaction{id: s.next, activeSessionID: activeSessionID, reason: reason, abortRequested: carry}
	return s.next, carry
}

// ArmAbortedFallback creates a pending manual-abort epoch only when no run exists.
func (s *CompactionSupervision) ArmAbortedFallback(activeSessionID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		if s.current.terminal {
			return 0
		}
		s.current.abortRequested = true
		return s.current.id
	}
	s.next++
	s.current = &inFlightCompaction{id: s.next, activeSessionID: activeSessionID, reason: "manual", abortRequested: true, synthetic: true}
	return s.next
}

// ObserveEnd clears whichever run emitted its terminal event.
func (s *CompactionSupervision) ObserveEnd() { s.mu.Lock(); s.current = nil; s.mu.Unlock() }

// ObserveWorkerGone declares only an abort-requested unresolved run terminal.
func (s *CompactionSupervision) ObserveWorkerGone() *TerminalCompaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.current
	s.current = nil
	if run == nil || !run.abortRequested || run.terminal {
		return nil
	}
	return &TerminalCompaction{run.activeSessionID, run.reason}
}

// RequestAbort marks the current run and returns its epoch.
func (s *CompactionSupervision) RequestAbort() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.terminal {
		return 0, false
	}
	s.current.abortRequested = true
	return s.current.id, true
}

// DeclareTerminalIfUnresolved is the grace-watch completion; a newer run invalidates it.
func (s *CompactionSupervision) DeclareTerminalIfUnresolved(epoch uint64) *TerminalCompaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.id != epoch || !s.current.abortRequested || s.current.terminal {
		return nil
	}
	s.current.terminal = true
	return &TerminalCompaction{s.current.activeSessionID, s.current.reason}
}

// TerminalCompactionRecord is the durable declaration written before recovery consumes it.
type TerminalCompactionRecord struct {
	Version         uint32  `json:"version"`
	Type            string  `json:"type"`
	ActiveSessionID string  `json:"activeSessionId"`
	SessionFile     *string `json:"sessionFile,omitempty"`
	Reason          string  `json:"reason"`
	DeclaredAt      string  `json:"declaredAt"`
}

// TerminalCompactionJournal stores unresolved terminal declarations as JSONL.
type TerminalCompactionJournal struct {
	mu        sync.Mutex
	path      string
	records   map[string]TerminalCompactionRecord
	retryable map[string]TerminalCompactionRecord
}

// OpenTerminalCompactionJournal reads complete JSONL records and ignores a torn tail.
func OpenTerminalCompactionJournal(path string) (*TerminalCompactionJournal, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	j := &TerminalCompactionJournal{path: path, records: map[string]TerminalCompactionRecord{}, retryable: map[string]TerminalCompactionRecord{}}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	start := 0
	for i, c := range b {
		if c != '\n' {
			continue
		}
		var rec TerminalCompactionRecord
		if json.Unmarshal(b[start:i], &rec) == nil && rec.ActiveSessionID != "" {
			j.records[rec.ActiveSessionID] = rec
		}
		start = i + 1
	}
	return j, nil
}

// Declare durably appends one declaration; manual aborts do not displace pending records.
func (j *TerminalCompactionJournal) Declare(record TerminalCompactionRecord) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.declareLocked(record)
}

func (j *TerminalCompactionJournal) declareLocked(record TerminalCompactionRecord) error {
	if record.Reason == "manual" {
		if _, ok := j.records[record.ActiveSessionID]; ok {
			return nil
		}
		if _, ok := j.retryable[record.ActiveSessionID]; ok {
			return nil
		}
	}
	if record.Version == 0 {
		record.Version = 1
	}
	if record.Type == "" {
		record.Type = "terminal_compaction"
	}
	if record.DeclaredAt == "" {
		record.DeclaredAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	b, err := json.Marshal(record)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		j.retryable[record.ActiveSessionID] = record
		return err
	}
	if _, err = f.Write(append(b, '\n')); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		j.retryable[record.ActiveSessionID] = record
		return err
	}
	j.records[record.ActiveSessionID] = record
	delete(j.retryable, record.ActiveSessionID)
	return nil
}

// Pending returns the outstanding declaration, retrying a prior failed append.
func (j *TerminalCompactionJournal) Pending(activeSessionID string) (TerminalCompactionRecord, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if record, ok := j.retryable[activeSessionID]; ok {
		b, err := json.Marshal(record)
		if err == nil {
			var f *os.File
			f, err = os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err == nil {
				_, err = f.Write(append(b, '\n'))
				if err == nil {
					err = f.Sync()
				}
				closeErr := f.Close()
				if err == nil {
					err = closeErr
				}
			}
		}
		if err == nil {
			j.records[activeSessionID] = record
			delete(j.retryable, activeSessionID)
		}
	}
	r, ok := j.records[activeSessionID]
	return r, ok
}

// Consume removes a declaration by atomically rewriting the remaining JSONL records.
func (j *TerminalCompactionJournal) Consume(activeSessionID string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.consumeLocked(activeSessionID)
}

func (j *TerminalCompactionJournal) consumeLocked(activeSessionID string) error {
	delete(j.retryable, activeSessionID)
	if _, ok := j.records[activeSessionID]; !ok {
		return nil
	}
	var data []byte
	for id, record := range j.records {
		if id == activeSessionID {
			continue
		}
		b, err := json.Marshal(record)
		if err != nil {
			return err
		}
		data = append(data, b...)
		data = append(data, '\n')
	}
	tmp := j.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, j.path); err != nil {
		return err
	}
	delete(j.records, activeSessionID)
	return nil
}

// declareCompactionTerminal takes the run under the journal lock, so a real end
// either settles it first or clears the resulting record.
func (s *Supervisor) declareCompactionTerminal(resident *ResidentWorker, take func() *TerminalCompaction) {
	journal := s.compactionJournal
	if journal == nil {
		return
	}
	sessionFile := optionalString(resident.DescriptorSnapshot().SessionFile)
	journal.mu.Lock()
	terminal := take()
	var err error
	if terminal != nil {
		err = journal.declareLocked(TerminalCompactionRecord{
			Version: 1, Type: "terminal_compaction", ActiveSessionID: terminal.ActiveSessionID,
			SessionFile: sessionFile, Reason: terminal.Reason, DeclaredAt: NowISO(),
		})
	}
	journal.mu.Unlock()
	if terminal == nil {
		return
	}
	if err != nil {
		s.logLine(fmt.Sprintf("terminal compaction journal declare failed for %s (kept retryable for the replacement replay): %v", terminal.ActiveSessionID, err))
	}
	s.noteCompactionAbortDeclared()
	var severity *string
	if terminal.Reason == "manual" {
		severity = new("error")
	}
	event, _ := json.Marshal(map[string]any{"type": "session_event", "activeSessionId": terminal.ActiveSessionID, "event": CompactionEndUnsuccessful(terminal.Reason, true, nil, severity, nil)})
	s.PublishWorkerSessionEvent(context.Background(), terminal.ActiveSessionID, event)
}

// AbortGrace is the wait before the supervisor declares unresolved cancellation terminal.
func AbortGrace() time.Duration {
	const env = "BEEHIVE_DAEMON_COMPACTION_ABORT_GRACE_MS"
	raw := strings.TrimPrefix(strings.TrimSpace(os.Getenv(env)), "+")
	ms, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || ms == 0 {
		ms = AbortGraceMS
	}
	// Keep very large valid overrides from wrapping into an immediate timer.
	const maxDuration = time.Duration(1<<63 - 1)
	return time.Duration(min(ms, uint64(maxDuration/time.Millisecond))) * time.Millisecond
}

// WatchUnresolvedAbort waits the grace interval, then declares the same aborted epoch
// only if no end event or replacement run superseded it.
func (s *CompactionSupervision) WatchUnresolvedAbort(ctx context.Context, epoch uint64, grace time.Duration) (*TerminalCompaction, error) {
	if grace < 0 {
		grace = 0
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	return s.DeclareTerminalIfUnresolved(epoch), nil
}
