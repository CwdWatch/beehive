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
