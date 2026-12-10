package daemon

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestUpdateSnapshotProjectsRestoredSuspendedQueue(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active"}, nil)
	setCreatedForTest(worker)
	worker.Core.QueuedInputSuspended = true
	label := "visible preview"
	worker.Core.setQueue(LaneSteering, []QueuedItem{{Message: "actual prompt", Preview: &label}})
	worker.Core.setQueue(LaneFollowUp, []QueuedItem{{Message: "later"}})

	response := worker.HandleUpdateSnapshot()
	if !response.Success {
		t.Fatalf("update_snapshot: %+v", response)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Queue struct {
			Actions   SessionActionSnapshot `json:"actions"`
			Steering  []string              `json:"steering"`
			FollowUps []string              `json:"followUps"`
		} `json:"queue"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	want := SessionActionSnapshot{QueuedCount: 2, Steering: []string{label}, FollowUps: []string{"later"}}
	if !reflect.DeepEqual(data.Queue.Actions, want) || !reflect.DeepEqual(data.Queue.Steering, []string{"actual prompt"}) || !reflect.DeepEqual(data.Queue.FollowUps, []string{"later"}) {
		t.Fatalf("queue = %s, want current projected actions and message lanes", raw)
	}
}
