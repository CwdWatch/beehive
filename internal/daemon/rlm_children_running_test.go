package daemon

import "testing"

func TestRunningSubscriptionReportsOnlyChanges(t *testing.T) {
	children := NewSupervisorChildSessions(nil, "", "", "")
	changes := children.SubscribeRunning()
	select {
	case got := <-changes:
		t.Fatalf("subscription delivered initial state %v", got)
	default:
	}
	children.PublishRunning(false)
	select {
	case got := <-changes:
		t.Fatalf("unchanged state delivered %v", got)
	default:
	}
	children.PublishRunning(true)
	select {
	case got := <-changes:
		if !got {
			t.Fatal("expected running state")
		}
	default:
		t.Fatal("missing running change")
	}
}
