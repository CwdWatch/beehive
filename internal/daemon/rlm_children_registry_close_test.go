package daemon

import (
	"errors"
	"fmt"
	"testing"
)

func TestCloseChildrenContinuesAfterRefusedKill(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "sub-a", ActiveSessionID: "active-a"})
	children.Register(ChildRecord{ChildID: "sub-b", ActiveSessionID: "active-b"})
	calls := 0
	firstErr := errors.New("worker unavailable")
	err := children.CloseChildren(ChildCloseKilled, func(row ChildRecord, _ ChildCloseReason) error {
		calls++
		if row.ChildID == "sub-a" {
			return firstErr
		}
		return nil
	})
	if !errors.Is(err, firstErr) || calls != 2 {
		t.Fatalf("close result err=%v calls=%d", err, calls)
	}
	first, second := children.Find("sub-a"), children.Find("sub-b")
	if first == nil || !first.State.IsRunning() || !first.Retirement.ClosedByParent() {
		t.Fatalf("refused child did not retain the close intent: %#v", first)
	}
	if second != nil || !children.AnyRunning() {
		t.Fatalf("confirmed child was not retired or refused child lost its running state: child=%v running=%v", second, children.AnyRunning())
	}
}

func TestCloseChildrenTreatsMissingSessionAsCompleted(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	children.Register(ChildRecord{ChildID: "sub-gone", ActiveSessionID: "gone"})
	err := children.CloseChildren(ChildCloseShutdown, func(ChildRecord, ChildCloseReason) error {
		return fmt.Errorf("kill request failed: %w", errors.New(unknownActiveSession("gone")))
	})
	if err != nil || children.Find("sub-gone") != nil {
		t.Fatalf("unknown session close err=%v child=%v", err, children.Find("sub-gone"))
	}
}
