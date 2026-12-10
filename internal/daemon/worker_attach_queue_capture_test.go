package daemon

import (
	"reflect"
	"testing"
)

func TestAttachQueueCaptureRemainsStableAfterQueueChanges(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	label := "preview"
	w.lockCore()
	w.Core.setQueue(LaneSteering, []QueuedItem{{Message: "first", Preview: &label}})
	w.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "later"}})
	w.unlockCore()
	captured, err := w.attachInputsCapture(nil)
	if err != nil {
		t.Fatal(err)
	}
	w.lockCore()
	w.Core.mutateQueue(LaneSteering, func(items []QueuedItem) { *items[0].Preview = "changed" })
	w.Core.mutateQueue(LaneFollowUp, func(items []QueuedItem) { items[0].Message = "changed" })
	w.unlockCore()
	got := captured.core.sessionActions()
	want := SessionActionSnapshot{QueuedCount: 2, Steering: []string{"preview"}, FollowUps: []string{"later"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("captured actions = %#v, want %#v", got, want)
	}
}
