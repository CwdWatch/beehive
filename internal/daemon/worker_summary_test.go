package daemon

import (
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
