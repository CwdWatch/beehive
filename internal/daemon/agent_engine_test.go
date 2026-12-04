package daemon

import (
	"encoding/json"
	"testing"
)

func TestOverflowRecoveryAllowsOnlyOneRetry(t *testing.T) {
	var guard OverflowRecoveryGuard
	if got := guard.Begin(true); got != OverflowRetryTurn {
		t.Fatalf("first attempt=%v", got)
	}
	if got := guard.Begin(true); got != OverflowFinished {
		t.Fatalf("second attempt=%v", got)
	}
	guard.Reset()
	if got := guard.Begin(false); got != OverflowNotApplicable {
		t.Fatalf("non-overflow=%v", got)
	}
}

func TestCompactionUnsuccessfulWireOmissions(t *testing.T) {
	_, event := UnsuccessfulCompactionEvents(CompactionThreshold, CompactionCancelled, "ignored")
	if event["aborted"] != true {
		t.Fatalf("aborted event: %#v", event)
	}
	if _, ok := event["errorMessage"]; ok {
		t.Fatalf("cancel included an error: %#v", event)
	}
	if _, ok := event["errorSeverity"]; ok {
		t.Fatalf("cancel included severity: %#v", event)
	}
	b, err := json.Marshal(CompactionStartEvent("requested", nil))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"reason":"requested","type":"compaction_start"}` {
		t.Fatalf("wire=%s", b)
	}
}

func TestGoalContinuationWaitsForAllSettledGates(t *testing.T) {
	var gate GoalContinuationGate
	var admitted []GoalTurnEndWork
	gate.SetCallbacks(func(w GoalTurnEndWork) { admitted = append(admitted, w) }, nil)
	gate.UpdateWork(false, 1, 0)
	if gate.Deliver(GoalTurnEndWork{Text: "continue"}) {
		t.Fatal("admitted with child active")
	}
	gate.UpdateWork(false, 0, 0)
	if !gate.RetryHeld() || len(admitted) != 1 {
		t.Fatalf("held item was not admitted: %#v", admitted)
	}
}
