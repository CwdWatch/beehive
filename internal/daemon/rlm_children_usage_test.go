package daemon

import "testing"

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
