package core

import "testing"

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
