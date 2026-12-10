package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/csmoke66/beehive/internal/core"
	"github.com/google/uuid"
)

type RLMChildUsageReport struct {
	ReportID string
	ChildID  string
	Batches  []ChildUsageBatch
}
type ChildUsageRecord struct {
	ChildID        string
	Rows           []SessionEntry
	AttributedRows int
	Pending        *RLMChildUsageReport
	pendingNext    int
	primePending   bool
	mu             sync.Mutex
}
type ChildUsageSink interface {
	Record(RLMChildUsageReport) bool
}

// EmitChildUsage persists one immutable usage interval before advancing its cursor.
func EmitChildUsage(record *ChildUsageRecord, reportID string, sink ChildUsageSink) bool {
	if sink == nil {
		return true
	}
	record.mu.Lock()
	defer record.mu.Unlock()
	if record.primePending {
		return true
	}
	drainFreshInterval := record.Pending != nil
	for {
		report := record.Pending
		next := record.pendingNext
		if report == nil {
			batches, cursor := ChildUsageBatches(record.Rows, record.AttributedRows)
			if len(batches) == 0 {
				record.AttributedRows = cursor
				return true
			}
			report = &RLMChildUsageReport{ReportID: reportID, ChildID: record.ChildID, Batches: batches}
			next = cursor
			record.Pending, record.pendingNext = report, next
		}
		if !sink.Record(*report) {
			return false
		}
		record.AttributedRows = next
		record.Pending = nil
		if !drainFreshInterval {
			return true
		}
		drainFreshInterval = false
	}
}

// ReplayRetiredUsage retries pending intervals without advancing failed cursors.
func ReplayRetiredUsage(records []*ChildUsageRecord, sink ChildUsageSink) int {
	persisted := 0
	for _, record := range records {
		if EmitChildUsage(record, "replay:"+uuid.NewString(), sink) {
			persisted++
		}
	}
	return persisted
}

const (
	followupUsageStartGrace  = 30 * time.Second
	followupUsageStartPoll   = 2 * time.Second
	usageWatchSettleGrace    = 250 * time.Millisecond
	usageWatchWaitSlice      = 60 * time.Second
	usageWatchPollInterval   = 2 * time.Second
	usageWatchMaxUnreachable = 150
)

// armUsageWatch starts one observer for a settled child that has become busy again.
// It primes the cursor at the current journal tail so pre-follow-up usage is not billed twice.
func (s *SupervisorChildSessions) armUsageWatch(record *ChildRecord) {
	if record == nil || record.Retirement.ClosedByParent() {
		return
	}
	record.ensureRLMState()
	if record.usage == nil {
		record.usage = &ChildUsageRecord{ChildID: record.ChildID}
	}
	usage := record.usage
	primeChildUsageCursor(record)
	usage.mu.Lock()
	if record.usageWatchLive {
		record.usageRearm = true
		usage.mu.Unlock()
		return
	}
	record.usageWatchLive = true
	usage.mu.Unlock()
	go s.watchChildUsage(record)
}

func primeChildUsageCursor(record *ChildRecord) {
	if record.usage == nil || record.SessionFile == nil || *record.SessionFile == "" {
		return
	}
	usage := record.usage
	usage.mu.Lock()
	shouldPrime := usage.primePending
	usage.mu.Unlock()
	if !shouldPrime {
		return
	}
	rows, err := readChildUsageRows(*record.SessionFile)
	if err != nil {
		return
	}
	usage.mu.Lock()
	if usage.primePending {
		usage.Rows = rows
		usage.AttributedRows = len(rows)
		usage.primePending = false
	}
	usage.mu.Unlock()
}

func readChildUsageRows(path string) ([]SessionEntry, error) {
	store, err := core.DefaultTranscripts()
	if err != nil {
		return nil, err
	}
	id := core.SessionIDFromRef(path)
	if _, err := store.Header(context.Background(), id); err != nil {
		return nil, err
	}
	lines, _, err := store.Lines(context.Background(), id, 0)
	if err != nil {
		return nil, err
	}
	var rows []SessionEntry
	for _, line := range lines {
		var row map[string]any
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		if decoder.Decode(&row) == nil && row != nil && strings.TrimSpace(line[decoder.InputOffset():]) == "" {
			kind, _ := row["type"].(string)
			id, _ := row["id"].(string)
			delete(row, "type")
			delete(row, "id")
			rows = append(rows, SessionEntry{Type: kind, ID: id, Fields: row})
		}
	}
	return rows, nil
}

func (s *SupervisorChildSessions) watchChildUsage(record *ChildRecord) {
	for {
		unreachable := 0
		for {
			if record.Retirement.ClosedByParent() {
				s.finishUsageWatch(record, false)
				return
			}
			busy, err := s.childBusy(context.Background(), record.ActiveSessionID)
			if err == nil && !busy {
				break
			}
			if err != nil {
				unreachable++
				if unreachable >= usageWatchMaxUnreachable {
					s.emitChildUsage(record, true)
					s.finishUsageWatch(record, false)
					return
				}
			}
			time.Sleep(followupUsageStartPoll)
		}
		deadline := time.Now().Add(followupUsageStartGrace)
		started := false
		for time.Now().Before(deadline) {
			if record.Retirement.ClosedByParent() {
				s.finishUsageWatch(record, false)
				return
			}
			busy, err := s.childBusy(context.Background(), record.ActiveSessionID)
			if err == nil && busy {
				started = true
				break
			}
			time.Sleep(followupUsageStartPoll)
		}
		if started {
			unreachable = 0
			for {
				if record.Retirement.ClosedByParent() {
					break
				}
				s.waitForChild(context.Background(), record.ActiveSessionID, usageWatchWaitSlice)
				busy, err := s.childBusy(context.Background(), record.ActiveSessionID)
				switch {
				case err == nil && !busy:
					time.Sleep(usageWatchSettleGrace)
					if settled, checkErr := s.childBusy(context.Background(), record.ActiveSessionID); checkErr == nil && !settled {
						s.emitChildUsage(record, true)
						goto settledTurn
					}
				case err == nil && busy:
					unreachable = 0
					s.emitChildUsage(record, false)
				case err != nil:
					unreachable++
					if unreachable >= usageWatchMaxUnreachable {
						s.emitChildUsage(record, true)
						goto settledTurn
					}
				}
				time.Sleep(usageWatchPollInterval)
			}
		} else {
			s.emitChildUsage(record, true)
		}
	settledTurn:
		usage := record.usage
		usage.mu.Lock()
		rearm := record.usageRearm
		record.usageRearm = false
		if !rearm {
			record.usageWatchLive = false
		}
		usage.mu.Unlock()
		if !rearm {
			return
		}
	}
}

func (s *SupervisorChildSessions) finishUsageWatch(record *ChildRecord, rearm bool) {
	if record.usage == nil {
		return
	}
	record.usage.mu.Lock()
	record.usageWatchLive = false
	record.usageRearm = rearm
	record.usage.mu.Unlock()
}

// forgetChildUsage only drops the producer registration after its final report is persisted.
func (s *SupervisorChildSessions) forgetChildUsage(record *ChildRecord) bool {
	if record == nil {
		return true
	}
	sink := s.UsageSink()
	if sink == nil {
		return true
	}
	record.ensureRLMState()
	record.emitLock.Lock()
	defer record.emitLock.Unlock()
	if record.usageRegistrationForgotten {
		return true
	}
	if record.SessionFile != nil && *record.SessionFile != "" {
		rows, err := readChildUsageRows(*record.SessionFile)
		if err != nil {
			return false
		}
		if record.usage == nil {
			record.usage = &ChildUsageRecord{ChildID: record.ChildID}
		}
		usage := record.usage
		usage.mu.Lock()
		if usage.primePending {
			usage.Rows = rows
			usage.AttributedRows = len(rows)
			usage.primePending = false
		} else if len(rows) > len(usage.Rows) {
			usage.Rows = append(usage.Rows, rows[len(usage.Rows):]...)
		}
		usage.mu.Unlock()
	}
	if record.usage != nil && !EmitChildUsage(record.usage, uuid.NewString(), sink) {
		return false
	}
	if forgetter, ok := sink.(interface{ Forget(string) }); ok {
		forgetter.Forget(record.ChildID)
	}
	record.usageRegistrationForgotten = true
	return true
}

// replayRetiredUsage replays only matching records still owned by retirement.
func (s *SupervisorChildSessions) replayRetiredUsage(target string) bool {
	s.retiredUsageMu.Lock()
	rows := append([]*ChildRecord(nil), s.retiredUsage...)
	s.retiredUsageMu.Unlock()
	persisted := true
	for _, record := range rows {
		if target != "" && !childRecordMatches(record, target) {
			continue
		}
		record.ensureRLMState()
		record.renameLock.Lock()
		stillRetained := false
		s.retiredUsageMu.Lock()
		for _, held := range s.retiredUsage {
			if held == record {
				stillRetained = true
				break
			}
		}
		s.retiredUsageMu.Unlock()
		if !stillRetained || s.Find(record.ChildID) == record {
			record.renameLock.Unlock()
			continue
		}
		ok := s.forgetChildUsage(record)
		s.finishRetirement(record)
		record.renameLock.Unlock()
		if ok {
			s.retiredUsageMu.Lock()
			for i, held := range s.retiredUsage {
				if held == record {
					s.retiredUsage = append(s.retiredUsage[:i], s.retiredUsage[i+1:]...)
					break
				}
			}
			s.retiredUsageMu.Unlock()
		} else {
			persisted = false
		}
	}
	return persisted
}
