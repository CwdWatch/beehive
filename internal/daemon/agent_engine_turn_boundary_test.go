package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/csmoke66/beehive/internal/core"
)

func TestClearAutoCompactionAbortPreservesNewerRun(t *testing.T) {
	engine := &AgentSessionEngine{}
	oldCancelled, currentCancelled := false, false
	old := engine.SetAutoCompactionAbort(func() { oldCancelled = true })
	engine.SetAutoCompactionAbort(func() { currentCancelled = true })
	engine.clearAutoCompactionAbort(old)
	engine.AbortAutoCompaction()
	if oldCancelled {
		t.Fatal("stale controller was cancelled")
	}
	if !currentCancelled {
		t.Fatal("clearing stale controller removed the current run")
	}
}

func TestBoundaryModelResolutionFailureSettlesRequests(t *testing.T) {
	boundary := core.NewTurnBoundaryRequests()
	boundary.ScheduleCompaction(nil)
	boundary.ScheduleRefine(core.PendingRefine{})
	engine := &AgentSessionEngine{}
	engine.AdoptHandles(&BuiltHandles{AutonomousBoundary: AutonomousBoundaryMirror{TurnBoundary: boundary}})
	var events []EngineEvent
	result := engine.RunTurnBoundary(context.Background(), func(event EngineEvent) bool { events = append(events, event); return true })
	if boundary.CompactionScheduled() || boundary.RefinePending() {
		t.Fatal("model failure left boundary requests pending")
	}
	if result.Disposition != BoundaryStoppedForCompaction {
		t.Fatalf("disposition = %v", result.Disposition)
	}
	found := false
	for _, event := range events {
		if strings.Contains(string(event.Payload), "model registry is not configured") {
			found = true
		}
	}
	if !found {
		t.Fatalf("model failure not disclosed: %+v", events)
	}
}
