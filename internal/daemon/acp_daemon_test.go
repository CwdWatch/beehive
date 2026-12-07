package daemon

import "testing"

func TestAcpDaemonSessionAndTurnAdmission(t *testing.T) {
	s := NewAcpDaemonState(AcpDaemonBinding{})
	if !s.AcpReserveSessionSlot() || s.AcpReserveSessionSlot() {
		t.Fatal("reservation")
	}
	if !s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "s"}) {
		t.Fatal("admit")
	}
	if !s.AcpAdmitPrompt("s", "a") || s.AcpAdmitPrompt("s", "b") {
		t.Fatal("turn admission")
	}
	if !s.AcpCancelPrompt("s", "a") || !s.AcpTurnCancelled("a") {
		t.Fatal("cancel")
	}
	if !s.AcpFinishPrompt("a") || !s.AcpAdmitPrompt("s", "b") {
		t.Fatal("release")
	}
}
func TestAcpDaemonRejectsStaleClose(t *testing.T) {
	s := NewAcpDaemonState(AcpDaemonBinding{})
	s.AcpReserveSessionSlot()
	s.AcpAdmitHostedSession(&AcpHostedSession{AcpSessionID: "live"})
	if s.AcpCloseHostedSession("stale") {
		t.Fatal("closed wrong session")
	}
}
