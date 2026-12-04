package daemon

import "testing"

func TestWireAgentEngineRoutesKernelNoticesAndBashConsumption(t *testing.T) {
	engine := &WiredAgentEngine{}
	closed, inboxEnabled := false, true
	inbox, full, withdrawn := 0, 0, 0
	WireAgentEngine(engine, EngineWiring{
		SessionClosed:      func() bool { return closed },
		InboxEnabled:       func() bool { return inboxEnabled },
		AdmitInboxNotice:   func(any) bool { inbox++; return inbox == 1 },
		AdmitKernelNotice:  func(any) { full++ },
		WithdrawBashNotice: func(any) { withdrawn++ },
	})
	callbacks := engine.WorkerCallbacks()
	callbacks.KernelNotice("inbox")
	callbacks.KernelNotice("retired-store")
	if inbox != 2 || full != 1 {
		t.Fatalf("routes inbox=%d full=%d; want 2 and 1", inbox, full)
	}
	closed = true
	callbacks.KernelNotice("closed")
	if full != 1 {
		t.Fatalf("closed notice reached full lane: %d", full)
	}
	callbacks.BashConsumed("bash")
	if withdrawn != 1 {
		t.Fatalf("withdrawals=%d; want 1", withdrawn)
	}
}

func TestWireAgentEngineInstallsWorkerHooks(t *testing.T) {
	engine := &WiredAgentEngine{}
	called := false
	WireAgentEngine(engine, EngineWiring{AutonomousAdmission: func(string) { called = true }})
	engine.WorkerCallbacks().AutonomousAdmission("continue")
	if !called {
		t.Fatal("autonomous continuation was not routed")
	}
}
