package daemon

import "testing"

func TestAcpFrameOrderPrefixAdmitsAndRefusesPrompt(t *testing.T) {
	state := NewAcpDaemonState(AcpDaemonBinding{})
	state.AcpReserveSessionSlot()
	state.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"})
	a := AcpFrameOrderPrefix("session/prompt", 1, map[string]any{"sessionId": "s"}, state, "turn")
	if a.Order != AcpFrameAdmitPrompt {
		t.Fatalf("%+v", a)
	}
	b := AcpFrameOrderPrefix("session/prompt", 2, map[string]any{"sessionId": "s"}, state, "next")
	if b.Order != AcpFrameRefused {
		t.Fatalf("%+v", b)
	}
}
