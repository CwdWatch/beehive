package daemon

import "testing"

func TestRunStateVerdictCancelAndSettle(t *testing.T) {
	s := RunningRunState()
	if !s.Apply(RunEvent{Kind: "cancel", Reason: ptrString("stop")}) {
		t.Fatal("cancel not applied")
	}
	if s.Status() != "cancelled" || !s.Apply(RunEvent{Kind: "cancel_refused"}) || !s.IsRunning() {
		t.Fatal("refused cancel must restore running")
	}
	if !s.Apply(RunEvent{Kind: "idle_read"}) || s.Status() != "done" || !s.Apply(RunEvent{Kind: "funnel"}) || !s.FunnelFired() {
		t.Fatal("idle verdict must settle")
	}
	if s.Apply(RunEvent{Kind: "failed"}) {
		t.Fatal("settled state changed")
	}
}
func TestRetirementClaimsFinishStepsOnce(t *testing.T) {
	r := LiveRetirement()
	if !r.Apply(RetirementEvent{Kind: "begin_delete"}) || !r.Retiring() {
		t.Fatal("delete should retire")
	}
	if !r.Apply(RetirementEvent{Kind: "kill_confirmed", Intent: RetirementIntent{Kind: "delete", WasRunning: true}}) {
		t.Fatal("kill confirmation failed")
	}
	if !r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) || r.Apply(RetirementEvent{Kind: "claim", Step: FinishNotified}) {
		t.Fatal("finish step must advance once")
	}
}
func ptrString(s string) *string { return &s }
