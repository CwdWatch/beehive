package daemon

import (
	"reflect"
	"testing"
)

func TestAttachQueueCaptureRemainsStableAfterQueueChanges(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	label := "preview"
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.setQueue(LaneSteering, []QueuedItem{{Message: "first", Preview: &label}})
		session.setQueue(LaneFollowUp, []QueuedItem{{Message: "later"}})
	})
	captured, err := w.attachInputsCapture(nil)
	if err != nil {
		t.Fatal(err)
	}
	w.mutateCoreForTest(t, func(session *SessionCore) {
		session.mutateQueue(LaneSteering, func(items []QueuedItem) { *items[0].Preview = "changed" })
		session.mutateQueue(LaneFollowUp, func(items []QueuedItem) { items[0].Message = "changed" })
	})
	got := captured.core.sessionActions()
	want := SessionActionSnapshot{QueuedCount: 2, Steering: []string{"preview"}, FollowUps: []string{"later"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("captured actions = %#v, want %#v", got, want)
	}
}
