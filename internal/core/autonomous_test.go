package core

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

func TestGateTimeoutBeyondDurationRangeDoesNotExpireImmediately(t *testing.T) {
	const milliseconds = uint64(math.MaxInt64/int64(time.Millisecond)) + 1
	result, err := RunGateCommand(t.Context(), "exit 0", t.TempDir(), milliseconds)
	if err != nil || result.TimedOut || result.Status == nil || *result.Status != 0 {
		t.Fatalf("gate with large timeout = %+v (%v), want successful exit", result, err)
	}
}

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

func TestAutonomousDriverUsesGateFailureRetryWindow(t *testing.T) {
	state := CreateAutonomousRuntimeState(nil, nil)
	SetAutonomousEnabled(&state, true)
	command := "echo gate-failed; exit 1"
	state.Gates.Commands = []string{command}
	state.Gates.MaxRetries = 1
	driver := NewShellAutonomousDriver(t.TempDir())
	first := driver.AfterTurn(context.Background(), &state, "stop")
	if first.Kind != AutonomousContinue || !strings.Contains(first.Text, "[autonomous-continuation: gate-failed]") || !strings.Contains(first.Text, "Output:\ngate-failed") {
		t.Fatalf("expected one continuation with gate output, got %+v", first)
	}
	final := driver.AfterTurn(context.Background(), &state, "stop")
	if final.Kind != AutonomousStop || final.Reason != string(AutonomousGateRetryExhausted) || final.Status == nil || final.Status.LastGateFailure == nil || final.Status.LastGateFailure.Attempt != 2 || state.ContinuationsUsed != 1 {
		t.Fatalf("expected exhaustion after the retry, got %+v, attempts=%v", final, state.GateAttempts)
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

func TestGateFailureContinuationMatchesRust(t *testing.T) {
	for _, tc := range []struct {
		name, output, want string
	}{
		{"with output", "boom\nsecond line", "[autonomous-continuation: gate-failed]\n\nAutonomous quality gate failed (attempt 2/3): `make check` exited with code 1.\n\nOutput:\nboom\nsecond line\n\n\nContinue working. Fix the failure, then produce terminal evidence. Timestamp: 1970-01-01T00:00:00.000Z."},
		{"without output", "", "[autonomous-continuation: gate-failed]\n\nAutonomous quality gate failed (attempt 2/3): `make check` exited with code 1.\n\n\nContinue working. Fix the failure, then produce terminal evidence. Timestamp: 1970-01-01T00:00:00.000Z."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := AgentAutonomousGateFailure{Command: "make check", Attempt: 2, ExitText: "exited with code 1", Output: tc.output}
			if got := BuildAutonomousGateFailureContinuation(failure, 3, 0); got != tc.want {
				t.Fatalf("continuation bytes mismatch\ngot:  %q\nwant: %q", got, tc.want)
			}
		})
	}
}
