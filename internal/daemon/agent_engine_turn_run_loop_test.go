package daemon

import (
	"context"
	"testing"
)

func TestQueueModeMatchesTurnLoopWireValues(t *testing.T) {
	tests := []struct {
		value string
		want  QueueMode
		ok    bool
	}{
		{"all", QueueAll, true},
		{"one-at-a-time", QueueOneAtATime, true},
		{"latest", "", false},
		{"ALL", "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			got, ok := queueMode(tt.value)
			if got != tt.want || ok != tt.ok {
				t.Fatalf("queueMode(%q) = (%q, %v), want (%q, %v)", tt.value, got, ok, tt.want, tt.ok)
			}
		})
	}
}

type settledTurnExecutor struct{ called bool }

func (e *settledTurnExecutor) ExecuteTurn(TurnAdmission, PromptRequest, func(EngineEvent) bool) TurnResult {
	e.called = true
	return TurnResult{Kind: AgentTurnSettled}
}

func TestRunTurnLoopRunsGoalBoundaryAfterSettledTurn(t *testing.T) {
	engine := &AgentSessionEngine{}
	executor := &settledTurnExecutor{}
	goalCalls := 0
	var events []EngineEvent
	result := engine.RunTurnLoop(context.Background(), executor, FreshPrompt, PromptRequest{}, TurnLoopOptions{GoalBoundary: func() bool { goalCalls++; return true }}, func(event EngineEvent) bool { events = append(events, event); return true })
	if !executor.called || result.Kind != AgentTurnSettled || goalCalls != 1 {
		t.Fatalf("executor=%v result=%v goalCalls=%d", executor.called, result.Kind, goalCalls)
	}
	if len(events) != 1 || events[0].Type != "done" {
		t.Fatalf("events = %#v", events)
	}
}

func TestRunTurnLoopDropsBoundaryRequestsWhenAborted(t *testing.T) {
	engine := &AgentSessionEngine{}
	executor := &abortedTurnExecutor{}
	var events []EngineEvent
	result := engine.RunTurnLoop(context.Background(), executor, FreshPrompt, PromptRequest{}, TurnLoopOptions{}, func(event EngineEvent) bool { events = append(events, event); return true })
	if result.Kind != AgentTurnAborted || len(events) != 1 || events[0].Type != "done_aborted" {
		t.Fatalf("result=%v events=%#v", result.Kind, events)
	}
}

type abortedTurnExecutor struct{}

func (*abortedTurnExecutor) ExecuteTurn(TurnAdmission, PromptRequest, func(EngineEvent) bool) TurnResult {
	return TurnResult{Kind: AgentTurnAborted}
}
