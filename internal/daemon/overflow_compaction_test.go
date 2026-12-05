package daemon

import (
	"context"
	"testing"

	"github.com/csmoke66/beehive/internal/agent"
	"github.com/csmoke66/beehive/internal/core"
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

func TestRunPreTurnOverflowCompactionContinuesAfterFinishedRecovery(t *testing.T) {
	dir := t.TempDir()
	engine, err := NewAgentSessionEngine(AgentEngineConfig{CWD: dir, AgentDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	model := types.Model{Provider: "p", ID: "m", ContextWindow: 100}
	engine.liveModelMu.Lock()
	engine.providerTargetModel = &model
	engine.liveModelMu.Unlock()
	engine.autoCompactionEnabled.Store(true)
	message := "context too long"
	assistant := agent.AssistantMessage{
		Provider:     "p",
		Model:        "m",
		Timestamp:    20,
		StopReason:   agent.StopReasonError,
		ErrorMessage: &message,
	}
	loopModel := agent.Model{Provider: "p", ID: "m", ContextWindow: 100}
	loopAgent := agent.NewAgent(agent.AgentOptions{InitialState: agent.AgentInitialState{Model: &loopModel}})
	loopAgent.SetMessages([]agent.AgentMessage{{Role: "assistant", Assistant: &assistant}})
	engine.AdoptHandles(&core.SessionEngine{Session: &core.AgentSession{Agent: loopAgent}})
	lastAssistant := engine.lastLoopAssistantMessage()
	if lastAssistant == nil {
		t.Fatal("loop assistant was not available for the pre-turn recovery")
	}
	if !OverflowGuards(lastAssistant, model, nil, true, false) {
		t.Fatalf("fixture assistant does not qualify for overflow recovery: %#v", lastAssistant)
	}
	compactionAttempted := false
	engine.BindSessionOperations(nil, func(context.Context, CompactionRequest) (CompactionOutcome, error) {
		compactionAttempted = true
		return CompactionOutcome{Kind: "failed", Error: "test failure"}, nil
	}, nil, nil)
	if !engine.runPreTurnOverflowCompaction(context.Background(), func(EngineEvent) bool { return true }) {
		t.Fatal("pre-turn compaction failure must not prevent the newly admitted prompt")
	}
	if !compactionAttempted {
		t.Fatal("test did not exercise a finished overflow recovery")
	}
}
