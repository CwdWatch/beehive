package daemon

import (
	"reflect"
	"testing"
)

func TestAttachQueueCaptureRemainsStableAfterQueueChanges(t *testing.T) {
	w := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	label := "preview"
	w.Core.Steering = []QueuedItem{{Message: "first", Preview: &label}}
	w.Core.FollowUp = []QueuedItem{{Message: "later"}}
	captured := w.attachInputsCapture(nil)
	w.lockCore()
	*w.Core.Steering[0].Preview = "changed"
	w.Core.FollowUp[0].Message = "changed"
	w.unlockCore()
	got := sessionSnapshot(&captured.core)
	want := SessionActionSnapshot{QueuedCount: 2, Steering: []string{"preview"}, FollowUps: []string{"later"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("captured actions = %#v, want %#v", got, want)
	}
}
