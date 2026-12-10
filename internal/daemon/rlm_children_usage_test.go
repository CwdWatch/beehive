package daemon

import (
	"context"

	"bufio"
	"encoding/json"
	"fmt"
	"github.com/csmoke66/beehive/internal/core"
	"math"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectArmsUsageWatchForBusySettledChild(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(t.TempDir(), "supervisor.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	served := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			served <- err
			return
		}
		defer conn.Close()
		fmt.Fprintln(conn, `{"type":"daemon_hello"}`)
		_, err = bufio.NewReader(conn).ReadString('\n')
		if err == nil {
			_, err = fmt.Fprintln(conn, `{"id":"link-1","success":true,"data":{"isStreaming":true}}`)
		}
		served <- err
	}()
	children := NewSupervisorChildSessions(NewSupervisorLink(listener.Addr().String()), "", "", "")
	children.Register(ChildRecord{ChildID: "child", ActiveSessionID: "active", State: ReseededRunState(RunVerdict{Kind: "done"}), rlmChildRecordExtra: rlmChildRecordExtra{promptAdmitted: true}})
	if _, err := children.Collect([]string{"child"}, 5000); err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	record := children.Find("child")
	if record.usage == nil {
		t.Fatal("settled busy child has no usage watcher")
	}
	record.usage.mu.Lock()
	watching := record.usageWatchLive
	record.usage.mu.Unlock()
	if !watching {
		t.Fatal("settled busy child usage watcher not armed")
	}
}

type usageSinkFunc func(RLMChildUsageReport) bool

func (f usageSinkFunc) Record(report RLMChildUsageReport) bool { return f(report) }

func childUsageFixture(input, output, totalTokens uint64, totalCost float64) map[string]any {
	return map[string]any{
		"input": float64(input), "output": float64(output), "cacheRead": float64(0), "cacheWrite": float64(0), "totalTokens": float64(totalTokens),
		"cost": map[string]any{"input": float64(0), "output": float64(0), "cacheRead": float64(0), "cacheWrite": float64(0), "total": totalCost},
	}
}

func childAssistantRow(id, stopReason string, usage map[string]any) SessionEntry {
	return SessionEntry{Type: "message", ID: id, Fields: map[string]any{"message": map[string]any{"role": "assistant", "stopReason": stopReason, "usage": usage}}}
}

func childSpawnRow() SessionEntry {
	return SessionEntry{Type: "custom_message", ID: "spawn-row", Fields: map[string]any{"customType": AgentMessageCustomType, "details": map[string]any{"id": "spawn:sub-1"}}}
}

func childAttributionRow(id, target string, childUsage, aggregateUsage map[string]any) SessionEntry {
	return SessionEntry{Type: "child_usage_attributed", ID: id, Fields: map[string]any{"targetId": target, "origin": string(ChildUsageSpawnTask), "childUsage": childUsage, "aggregateUsage": aggregateUsage}}
}

func TestEmitChildUsageRetriesFrozenReportAndAdvancesCursorAfterPersistence(t *testing.T) {
	entries := []SessionEntry{childAssistantRow("", "stop", childUsageFixture(3, 0, 3, 0))}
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
	if record.AttributedRows != 2 || record.Pending != nil {
		t.Fatalf("persisted report state: %+v", record)
	}
}

func TestForgetChildUsageRetainsRegistrationUntilReportPersists(t *testing.T) {
	s := NewSupervisorChildSessions(nil, "", "", "")
	var attempts int
	s.SetUsageSink(usageSinkFunc(func(RLMChildUsageReport) bool {
		attempts++
		return attempts > 1
	}))
	record := &ChildRecord{ChildID: "child", usage: &ChildUsageRecord{ChildID: "child", Rows: []SessionEntry{childAssistantRow("", "stop", childUsageFixture(1, 0, 1, 0))}}}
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

type retirementUsageSink struct {
	reports   []RLMChildUsageReport
	fail      bool
	forgotten bool
}

func (s *retirementUsageSink) Record(report RLMChildUsageReport) bool {
	s.reports = append(s.reports, report)
	return !s.fail
}
func (s *retirementUsageSink) Forget(string) { s.forgotten = true }

func TestForgetChildUsageReadsFinalJournalBeforeForgetting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(AgentDirEnv, dir)
	path := "child"
	sessions := NewSupervisorChildSessions(nil, "", "", "")
	sink := &retirementUsageSink{fail: true}
	sessions.SetUsageSink(sink)
	record := &ChildRecord{ChildID: "child", SessionFile: &path}
	if sessions.forgetChildUsage(record) || sink.forgotten {
		t.Fatal("forgot registration after journal read failed")
	}
	journal := `{"type":"message","id":"final","message":{"role":"assistant","usage":{"input":7,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":7,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}` + "\n"
	seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/"}`, journal)
	if sessions.forgetChildUsage(record) || sink.forgotten {
		t.Fatal("forgot registration after sink failure")
	}
	sink.fail = false
	if !sessions.forgetChildUsage(record) || !sink.forgotten {
		t.Fatal("did not forget after final report persisted")
	}
	if len(sink.reports) != 2 || sink.reports[0].ReportID != sink.reports[1].ReportID || len(sink.reports[1].Batches) != 1 || sink.reports[1].Batches[0].Usage.TotalTokens != 7 {
		t.Fatalf("unexpected final reports: %+v", sink.reports)
	}
}

func TestChildUsageEmissionContinuesPastLongJournalRow(t *testing.T) {
	dir := t.TempDir()
	const old = `{"type":"message","id":"old","message":{"role":"assistant","usage":{"input":5,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":5,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}` + "\n"
	const fresh = `{"type":"message","id":"fresh","message":{"role":"assistant","usage":{"input":7,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":7,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}`
	journal := `{"type":"custom","data":"` + strings.Repeat("x", 16<<20) + `"}` + "\n" + old
	path := seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/"}`, journal)
	sessions := NewSupervisorChildSessions(nil, dir, "parent", "")
	sessions.Register(ChildRecord{ChildID: "child", SessionFile: &path, usage: &ChildUsageRecord{ChildID: "child", primePending: true}})
	child := sessions.Find("child")
	primeChildUsageCursor(child)
	if child.usage.AttributedRows != 2 {
		t.Errorf("primed at %d rows, want 2", child.usage.AttributedRows)
	}
	db, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Append(context.Background(), path, fresh); err != nil {
		t.Fatal(err)
	}
	var reports []RLMChildUsageReport
	sessions.SetUsageSink(usageSinkFunc(func(report RLMChildUsageReport) bool {
		reports = append(reports, report)
		return true
	}))
	sessions.emitChildUsage(child, true)
	sessions.emitChildUsage(child, true)
	if len(reports) != 1 || len(reports[0].Batches) != 1 || reports[0].Batches[0].Usage.TotalTokens != 7 {
		t.Fatalf("expected exactly one report for the new usage: %+v", reports)
	}
}

func TestChildUsageReportKeepsExactJournalTokens(t *testing.T) {
	dir := t.TempDir()
	const journal = `{"type":"message","id":"a","message":{"role":"assistant","usage":{"input":9007199254740993,"output":1,"cacheRead":0,"cacheWrite":0,"totalTokens":9007199254740994,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}`
	path := seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/"}`, journal)
	sessions := NewSupervisorChildSessions(nil, dir, "parent", "")
	sessions.Register(ChildRecord{ChildID: "child", SessionFile: &path})
	var reports []RLMChildUsageReport
	sessions.SetUsageSink(usageSinkFunc(func(report RLMChildUsageReport) bool {
		reports = append(reports, report)
		return true
	}))
	sessions.emitChildUsage(sessions.Find("child"), true)
	if len(reports) != 1 || len(reports[0].Batches) != 1 {
		t.Fatalf("want one usage batch: %+v", reports)
	}
	wire, err := json.Marshal(reports[0].Batches[0].Usage)
	if err != nil {
		t.Fatal(err)
	}
	var usage struct {
		Input uint64 `json:"input"`
		Total uint64 `json:"totalTokens"`
	}
	if err := json.Unmarshal(wire, &usage); err != nil || usage.Input != 9007199254740993 || usage.Total != 9007199254740994 {
		t.Fatalf("usage lost exact token counts: %s (%v)", wire, err)
	}
}

func TestReseededChildDoesNotBillHistoryAfterFailedCursorPrime(t *testing.T) {
	dir := t.TempDir()
	const old = `{"type":"message","id":"old","message":{"role":"assistant","usage":{"input":5,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":5,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}`
	parent := seedTranscript(t, dir, "parent", `{"type":"session","id":"parent","timestamp":"t","cwd":"/"}`, old)
	path := seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/"}`, old)
	db, err := core.TranscriptsForHome(dir)
	if err != nil {
		t.Fatal(err)
	}
	ledger := NewRLMChildLedger(dir, dir)
	if err := ledger.AppendSpawn(RlmSpawnInput{ChildID: "child", Parent: parent, Child: path, Depth: 1, Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	sessions := NewSupervisorChildSessions(nil, dir, "parent", "")
	sessions.SetIdentity(ParentIdentity{SessionFile: &parent})
	if err := sessions.ReseedFromLedger(ledger); err != nil {
		t.Fatal(err)
	}
	child := sessions.Find("child")
	if child == nil {
		t.Fatal("child not restored")
	}
	if err := db.Delete(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	primeChildUsageCursor(child)
	seedTranscript(t, dir, "child", `{"type":"session","id":"child","timestamp":"t","cwd":"/"}`, old)
	var reports []RLMChildUsageReport
	sessions.SetUsageSink(usageSinkFunc(func(report RLMChildUsageReport) bool { reports = append(reports, report); return true }))
	sessions.emitChildUsage(child, true)
	if len(reports) != 0 {
		t.Errorf("failed prime let old usage be reported: %+v", reports)
	}
	reports = nil
	primeChildUsageCursor(child)
	fresh := strings.NewReplacer(`"old"`, `"fresh"`, `:5`, `:7`).Replace(old)
	if err := db.Append(context.Background(), path, fresh); err != nil {
		t.Fatal(err)
	}
	sessions.emitChildUsage(child, true)
	if len(reports) != 1 || len(reports[0].Batches) != 1 || reports[0].Batches[0].Usage.TotalTokens != 7 {
		t.Fatalf("expected exactly one report for the fresh work after successful prime: %+v", reports)
	}
}

func TestPrimeChildUsageCursorSkipsExistingJournalRows(t *testing.T) {
	dir := t.TempDir()
	journal := `{"type":"message","id":"old","message":{"role":"assistant","usage":{"input":5,"output":0,"cacheRead":0,"cacheWrite":0,"totalTokens":5,"cost":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0,"total":0}}}}` + "\n"
	path := seedTranscript(t, dir, "session", `{"type":"session","id":"session","timestamp":"t","cwd":"/"}`, journal)
	record := &ChildRecord{ChildID: "child", SessionFile: &path, usage: &ChildUsageRecord{ChildID: "child", primePending: true}}
	primeChildUsageCursor(record)
	if record.usage.AttributedRows != 1 || len(record.usage.Rows) != 1 {
		t.Fatalf("cursor not primed at existing tail: %+v", record.usage)
	}
	record.usage.Rows = append(record.usage.Rows, SessionEntry{Type: "message", Fields: map[string]any{"message": map[string]any{"role": "assistant", "usage": childUsageFixture(2, 0, 2, 0)}}})
	batches, next := ChildUsageBatches(record.usage.Rows, record.usage.AttributedRows)
	if next != 2 || len(batches) != 1 || batches[0].Usage.Input != 2 {
		t.Fatalf("pre-existing usage was not skipped: batches=%+v next=%d", batches, next)
	}
}

func TestChildUsageBatchesFoldBilledStoreRows(t *testing.T) {
	entries := []SessionEntry{
		childSpawnRow(),
		childAssistantRow("a1", "toolUse", childUsageFixture(10, 5, 15, 0.01)),
		childAssistantRow("a2", "stop", childUsageFixture(20, 8, 28, 0.02)),
		{Type: "compaction", ID: "k1", Fields: map[string]any{"usage": childUsageFixture(40, 4, 44, 0.04)}},
		{Type: "custom", ID: "m1", Fields: map[string]any{"customType": "model_usage", "data": map[string]any{"provider": "p", "modelId": "m", "usage": childUsageFixture(7, 1, 8, 0.005)}}},
	}
	batches, cursor := ChildUsageBatches(entries, 0)
	if cursor != len(entries) || len(batches) != 1 || batches[0].Origin != ChildUsageSpawnTask {
		t.Fatalf("batches=%+v cursor=%d", batches, cursor)
	}
	usage := batches[0].Usage
	if usage.Input != 77 || usage.Output != 18 || usage.TotalTokens != 95 || math.Abs(float64(usage.Cost.Total)-0.075) > 1e-9 {
		t.Fatalf("folded usage = %#v", usage)
	}
}

func TestChildUsageBatchesAttributeLateRowsToTargetOnce(t *testing.T) {
	entries := []SessionEntry{childSpawnRow(), childAssistantRow("a1", "toolUse", childUsageFixture(100, 10, 110, 0))}
	first, cursor := ChildUsageBatches(entries, 0)
	if len(first) != 1 || first[0].Usage.Input != 100 {
		t.Fatalf("first-window usage = %+v", first)
	}
	entries = append(entries,
		childAttributionRow("g1", "a1", childUsageFixture(30, 3, 33, 0), childUsageFixture(130, 13, 143, 0)),
		SessionEntry{Type: "message", ID: "u1", Fields: map[string]any{"message": map[string]any{"role": "user"}}},
		childAssistantRow("a2", "toolUse", childUsageFixture(12, 3, 15, 0)),
		childAttributionRow("g2", "a2", childUsageFixture(7, 2, 9, 0), childUsageFixture(19, 5, 24, 0)),
	)
	batches, next := ChildUsageBatches(entries, cursor)
	if next != len(entries) || len(batches) != 2 {
		t.Fatalf("late attribution batches=%+v next=%d", batches, next)
	}
	if batches[0].Origin != ChildUsageSpawnTask || batches[0].Usage.Input != 30 || batches[1].Origin != ChildUsageDirectUser || batches[1].Usage.Input != 12 {
		t.Fatalf("late attribution batches=%+v", batches)
	}
}

func TestChildUsageBatchesExcludeLateAttributionsForFailedTargets(t *testing.T) {
	for _, stopReason := range []string{"error", "aborted"} {
		entries := []SessionEntry{
			childSpawnRow(),
			childAssistantRow("a1", stopReason, childUsageFixture(130, 13, 143, 0.03)),
			childAttributionRow("g1", "a1", childUsageFixture(30, 3, 33, 0.01), childUsageFixture(160, 16, 176, 0.04)),
		}
		for _, from := range []int{0, 2} {
			batches, next := ChildUsageBatches(entries, from)
			if len(batches) != 0 || next != len(entries) {
				t.Fatalf("%s target cursor %d: batches=%+v next=%d", stopReason, from, batches, next)
			}
		}
	}
}
