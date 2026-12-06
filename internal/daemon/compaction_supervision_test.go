package daemon

import "testing"

func TestCompactionAbortFollowsDelayedStartWithoutRedeclaring(t *testing.T) {
	var state CompactionSupervision
	fallback := state.ArmAbortedFallback("fallback")
	real, carried := state.Arm("live", "threshold")
	if !carried {
		t.Fatal("start frame did not carry pending abort")
	}
	if got := state.DeclareTerminalIfUnresolved(fallback); got != nil {
		t.Fatalf("old watcher declared the replacement: %+v", got)
	}
	if got := state.DeclareTerminalIfUnresolved(real); got == nil || *got != (TerminalCompaction{ActiveSessionID: "live", Reason: "threshold"}) {
		t.Fatalf("delayed run lost the pending abort: %+v", got)
	}
	if epoch := state.ArmAbortedFallback("fallback"); epoch != 0 {
		t.Fatalf("fallback rearmed a terminal run: %d", epoch)
	}
	state.ObserveEnd()
	if epoch := state.ArmAbortedFallback("fallback"); epoch == 0 {
		t.Fatal("the real end did not clear the terminal run")
	}
}
