package core

import (
	"context"
	"testing"
)

func TestAutonomousDriverAccountsEachAssistantMessage(t *testing.T) {
	state := CreateAutonomousRuntimeState(nil, nil)
	SetAutonomousEnabled(&state, true)
	driver := NewShellAutonomousDriver(t.TempDir())
	driver.AccountMessage(&state, 10, 3, false)
	driver.AccountMessage(&state, 20, 4, false)
	driver.AccountMessage(&state, 100, 100, true)
	if state.TurnsUsed != 2 || state.TokensUsed != 37 {
		t.Fatalf("after messages: turns=%d tokens=%d, want 2 and 37", state.TurnsUsed, state.TokensUsed)
	}
	driver.AfterTurn(context.Background(), &state, "stop")
	if state.TurnsUsed != 2 || state.TokensUsed != 37 {
		t.Fatalf("after turn: turns=%d tokens=%d, want 2 and 37", state.TurnsUsed, state.TokensUsed)
	}
}

func TestAutonomousStateDefaultsAndEnableReset(t *testing.T) {
	s := CreateAutonomousRuntimeState(nil, nil)
	if s.Enabled || s.Limits.MaxTurns != DefaultMaxTurns || s.SubagentKeepAliveMS != DefaultSubagentKeepAliveMS {
		t.Fatalf("defaults %#v", s)
	}
	s.ContinuationsUsed = 4
	s.TokensUsed = 7
	SetAutonomousEnabled(&s, true)
	if !s.Enabled || s.ContinuationsUsed != 0 || s.TokensUsed != 0 || s.StartedAt == nil {
		t.Fatalf("enable %#v", s)
	}
}
