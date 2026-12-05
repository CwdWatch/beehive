package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactActionLabel(t *testing.T) {
	if got := compactActionLabel("  alpha\t beta\n"); got != "alpha beta" {
		t.Fatalf("got %q", got)
	}
	input := strings.Repeat("界", 157) + "   tail"
	got := compactActionLabel(input)
	if want := strings.Repeat("界", 157) + "..."; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSessionSnapshotUsesPreviewAndBothLanes(t *testing.T) {
	preview := "human label"
	core := NewSessionCore("active")
	core.Steering = []QueuedItem{{Message: "body", Preview: &preview}, {Message: "second"}}
	core.FollowUp = []QueuedItem{{Message: "later"}}
	got := sessionSnapshot(core)
	if got.QueuedCount != 3 || len(got.Steering) != 2 || got.Steering[0] != preview || got.Steering[1] != "second" || len(got.FollowUps) != 1 || got.FollowUps[0] != "later" {
		t.Fatalf("unexpected snapshot: %#v", got)
	}
}

func TestHandleGetConnectionStateIncludesSessionAndHeartbeat(t *testing.T) {
	worker := NewWorker(WorkerConfig{ActiveSessionID: "active-session"}, nil)
	worker.Core.Created = true
	worker.Core.CWD = "/workspace"
	if _, ok := worker.userBash.Claim(); !ok {
		t.Fatal("user bash claim failed")
	}
	defer worker.userBash.Release()

	response := worker.DispatchCommand(context.Background(), "get_connection_state", nil)
	if !response.Success {
		t.Fatalf("get connection state failed: %v", response.Error)
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	var activeSessionID, cwd string
	var bashRunning bool
	if err := json.Unmarshal(state["activeSessionId"], &activeSessionID); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(state["cwd"], &cwd); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(state["isBashRunning"], &bashRunning); err != nil {
		t.Fatal(err)
	}
	if activeSessionID != "active-session" || cwd != "/workspace" || !bashRunning || string(state["heartbeat"]) != "null" {
		t.Fatalf("unexpected connection state: %s", raw)
	}
}

func TestProjectSummaryStatus(t *testing.T) {
	lifecycle, activity, active := projectSummaryStatus(summaryProjection{Busy: true, HasRunningSubagents: true, HasQueued: true, MessageCount: 4})
	if lifecycle != "live" || activity != "working" || !active {
		t.Fatalf("got %q %q %v", lifecycle, activity, active)
	}
	lifecycle, activity, active = projectSummaryStatus(summaryProjection{HasRunningSubagents: true, MessageCount: 1})
	if lifecycle != "live" || activity != "working" || active {
		t.Fatalf("got %q %q %v", lifecycle, activity, active)
	}
}
