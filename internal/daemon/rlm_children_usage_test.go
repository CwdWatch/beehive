package daemon

import (
	"os"
	"testing"
)

type usageSinkFunc func(RLMChildUsageReport) bool

func (f usageSinkFunc) Record(report RLMChildUsageReport) bool { return f(report) }

func TestEmitChildUsageRetriesFrozenReportAndAdvancesCursorAfterPersistence(t *testing.T) {
	entries := []SessionEntry{{Type: "message", Fields: map[string]any{"message": map[string]any{"role": "assistant", "usage": map[string]any{"input": float64(3)}}}}}
	record := &ChildUsageRecord{ChildID: "child", Rows: entries}
	var first RLMChildUsageReport
	if EmitChildUsage(record, "attempt", usageSinkFunc(func(report RLMChildUsageReport) bool {
		first = report
		return false
	})) {
		t.Fatal("failed persistence reported success")
	}
	if record.AttributedRows != 0 || record.Pending == nil {
		t.Fatalf("failed report advanced state: %+v", record)
	}
	record.Rows = append(record.Rows, SessionEntry{Type: "ignored"})
	if !EmitChildUsage(record, "different", usageSinkFunc(func(report RLMChildUsageReport) bool {
		if report.ReportID != first.ReportID {
			t.Fatalf("retry changed report ID: %q != %q", report.ReportID, first.ReportID)
		}
		if len(report.Batches) != len(first.Batches) {
			t.Fatalf("retry changed frozen batches: %+v", report.Batches)
		}
		return true
	})) {
		t.Fatal("retry persistence failed")
	}
	if record.AttributedRows != 1 || record.Pending != nil {
		t.Fatalf("persisted report state: %+v", record)
	}
}

func TestForgetChildUsageRetainsRegistrationUntilReportPersists(t *testing.T) {
	s := NewSupervisorChildSessions()
	var attempts int
	s.SetUsageSink(usageSinkFunc(func(RLMChildUsageReport) bool {
		attempts++
		return attempts > 1
	}))
	record := &ChildRecord{ChildID: "child", usage: &ChildUsageRecord{ChildID: "child", Rows: []SessionEntry{{Type: "message", Fields: map[string]any{"message": map[string]any{"role": "assistant", "usage": map[string]any{"input": float64(1)}}}}}}}
	if s.forgetChildUsage(record) {
		t.Fatal("forgot registration despite failed report")
	}
	if record.usageRegistrationForgotten {
		t.Fatal("registration marked forgotten before persistence")
	}
	if !s.forgetChildUsage(record) {
		t.Fatal("forget failed after report persistence")
	}
	if !record.usageRegistrationForgotten || attempts != 2 {
		t.Fatalf("unexpected completion: forgotten=%v attempts=%d", record.usageRegistrationForgotten, attempts)
	}
}

func TestPrimeChildUsageCursorSkipsExistingJournalRows(t *testing.T) {
	path := t.TempDir() + "/session.jsonl"
	journal := `{"type":"message","id":"old","message":{"role":"assistant","usage":{"input":5}}}` + "\n"
	if err := os.WriteFile(path, []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	record := &ChildRecord{ChildID: "child", SessionFile: &path, usage: &ChildUsageRecord{ChildID: "child"}}
	primeChildUsageCursor(record)
	if record.usage.AttributedRows != 1 || len(record.usage.Rows) != 1 {
		t.Fatalf("cursor not primed at existing tail: %+v", record.usage)
	}
	record.usage.Rows = append(record.usage.Rows, SessionEntry{Type: "message", Fields: map[string]any{"message": map[string]any{"role": "assistant", "usage": map[string]any{"input": float64(2)}}}})
	batches, next := ChildUsageBatches(record.usage.Rows, record.usage.AttributedRows)
	if next != 2 || len(batches) != 1 || batches[0].Usage["input"] != float64(2) {
		t.Fatalf("pre-existing usage was not skipped: batches=%+v next=%d", batches, next)
	}
}
