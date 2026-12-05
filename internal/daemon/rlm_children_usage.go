package daemon

import (
	"sync"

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

// forgetChildUsage only drops the producer registration after its final report is persisted.
func (s *SupervisorChildSessions) forgetChildUsage(record *ChildRecord) bool {
	if record == nil || record.usageRegistrationForgotten {
		return true
	}
	sink := s.UsageSink()
	if sink == nil {
		return true
	}
	if record.usage != nil && !EmitChildUsage(record.usage, uuid.NewString(), sink) {
		return false
	}
	record.ensureRLMState()
	record.emitLock.Lock()
	defer record.emitLock.Unlock()
	if record.usageRegistrationForgotten {
		return true
	}
	if record.usage != nil {
		record.usage.mu.Lock()
		pending := record.usage.Pending != nil
		record.usage.mu.Unlock()
		if pending {
			return false
		}
	}
	sink.Forget(record.ChildID)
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
