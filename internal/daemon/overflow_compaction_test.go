package daemon

import (
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/types"
)

func TestOverflowGuardsRequireCurrentModelFreshBoundaryAndEnablement(t *testing.T) {
	model := types.Model{Provider: "p", ID: "m", ContextWindow: 100}
	errorMessage := "context too long"
	failure := &agent.AssistantMessage{Provider: "p", Model: "m", Timestamp: 20, StopReason: agent.StopReasonError, ErrorMessage: &errorMessage}
	if !OverflowGuards(failure, model, nil, true, false) {
		t.Fatal("current overflow with auto-compaction enabled should recover")
	}
	if !OverflowGuards(failure, model, nil, false, true) {
		t.Fatal("scheduled compaction should enable recovery")
	}
	if OverflowGuards(failure, model, nil, false, false) {
		t.Fatal("disabled and unscheduled compaction should not recover")
	}
	stale := uint64(20)
	if OverflowGuards(failure, model, &stale, true, false) {
		t.Fatal("overflow at compaction boundary should be stale")
	}
	wrongModel := model
	wrongModel.ID = "other"
	if OverflowGuards(failure, wrongModel, nil, true, false) {
		t.Fatal("failure from a different routed model should not recover")
	}
}

func TestOverflowRecoveryGuardDeduplicatesFailureAndResets(t *testing.T) {
	var guard OverflowRecoveryGuard
	if guard.Begin(true) != OverflowRetryTurn || !guard.Finish() || guard.Finish() {
		t.Fatal("recovery failure should be reported once")
	}
	guard.Reset()
	if guard.State() != OverflowIdle || guard.Begin(true) != OverflowRetryTurn {
		t.Fatal("reset should permit a fresh recovery attempt")
	}
}
