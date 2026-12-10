package daemon

import (
	"context"
	"testing"
)

func TestSettleWatcherCompletesChildDisplay(t *testing.T) {
	dir := t.TempDir()
	entry := RLMSubagentDisplayEntry{Type: "rlm_subagent", ChildID: "child", SessionName: "worker", SessionDir: dir, Status: "running"}
	if _, err := WriteRLMSubagentDisplay(dir, entry); err != nil {
		t.Fatal(err)
	}
	children := NewSupervisorChildSessions(nil, dir, "", "")
	children.Register(ChildRecord{ChildID: "child", SessionDir: dir, State: ReseededRunState(RunVerdict{Kind: "done"}), rlmChildRecordExtra: rlmChildRecordExtra{noticeDelivered: true}})
	children.watchChildSettle(context.Background(), "child")
	got := ReadRLMSubagentDisplay(dir, dir)
	if got == nil || got.Status != "completed" {
		t.Fatalf("display after settle = %#v, want completed", got)
	}
}
