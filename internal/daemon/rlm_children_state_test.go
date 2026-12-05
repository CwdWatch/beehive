package daemon

import (
	"testing"
	"time"
)

func TestRunStateVerdictCancelAndSettle(t *testing.T) {
	s := RunningRunState()
	if !s.Apply(RunEvent{Kind: "cancel", Reason: ptrString("stop")}) {
		t.Fatal("cancel not applied")
	}
	if s.Status() != "cancelled" || !s.Apply(RunEvent{Kind: "cancel_refused"}) || !s.IsRunning() {
		t.Fatal("refused cancel must restore running")
	}
	if !s.Apply(RunEvent{Kind: "idle_read"}) || s.Status() != "done" || !s.Apply(RunEvent{Kind: "funnel"}) || !s.FunnelFired() {
		t.Fatal("idle verdict must settle")
	}
	if s.Apply(RunEvent{Kind: "failed"}) {
		t.Fatal("settled state changed")
	}
}
func TestRetirementClaimsFinishStepsOnce(t *testing.T) {
	r := LiveRetirement()
	if !r.Apply(RetirementEvent{Kind: "begin_delete"}) || !r.Retiring() {
		t.Fatal("delete should retire")
	}
	if !r.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete", WasRunning: true}}) {
		t.Fatal("kill confirmation failed")
	}
	if !r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) || r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) {
		t.Fatal("finish step must advance once")
	}
}
func TestSupervisorChildNotifications(t *testing.T) {
	children := NewSupervisorChildSessions()
	var deleted string
	var updated string
	children.SetDeleteNotifier(func(id string) { deleted = id })
	children.SetChildUpdateSink(func(record ChildRecord) { updated = record.ChildID })
	children.Register(ChildRecord{ChildID: "sub-a", ActiveSessionID: "active-a"})
	if updated != "sub-a" {
		t.Fatalf("update child = %q", updated)
	}
	if !children.Remove("sub-a") || deleted != "sub-a" {
		t.Fatalf("delete notification = %q", deleted)
	}
}

func TestFinishRetirementDeletesOnce(t *testing.T) {
	children := NewSupervisorChildSessions()
	children.Register(ChildRecord{
		ChildID:         "sub-a",
		ActiveSessionID: "active-a",
		SessionName:     "worker",
		StartedAtMS:     1,
		State:           ReseededRunState(RunVerdict{Kind: "done"}),
	})
	record := children.Find("sub-a")
	if !record.Retirement.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete"}}) {
		t.Fatal("delete confirmation failed")
	}
	updates := 0
	finalStatus := ""
	children.SetChildUpdateSink(func(row ChildRecord) {
		updates++
		finalStatus = row.State.Status()
	})
	deletes := 0
	children.SetDeleteNotifier(func(string) { deletes++ })
	settled := make(chan struct{}, 1)
	children.SetSettleHook(func() { settled <- struct{}{} })
	record.renameLock.Lock()
	children.finishRetirement(record)
	children.finishRetirement(record)
	record.renameLock.Unlock()
	if children.Find("sub-a") != nil || updates != 1 || finalStatus != "cancelled" || deletes != 1 {
		t.Fatalf("finish result: child=%v updates=%d status=%q deletes=%d", children.Find("sub-a"), updates, finalStatus, deletes)
	}
	deleted, ok := children.DeletedChild("sub-a")
	if !ok || deleted.status != "done" {
		t.Fatalf("deleted receipt = %#v, %v", deleted, ok)
	}
	select {
	case <-settled:
	case <-time.After(time.Second):
		t.Fatal("delete settle hook did not run")
	}
}

func ptrString(s string) *string { return &s }
