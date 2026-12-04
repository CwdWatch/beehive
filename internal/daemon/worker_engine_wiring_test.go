package daemon

import "testing"

func TestWireAgentEngineFallsBackWhenInboxAdmissionRejects(t *testing.T) {
	engine := &WiredAgentEngine{}
	kernel := 0
	bash := 0
	WireAgentEngine(engine, EngineWiring{InboxEnabled: func() bool { return true }, AdmitInboxNotice: func(any) bool { return false }, AdmitKernelNotice: func(any) { kernel++ }, WithdrawBashNotice: func(any) { bash++ }})
	callbacks := engine.WorkerCallbacks()
	callbacks.KernelNotice("wake")
	callbacks.BashConsumed("done")
	if kernel != 1 || bash != 1 {
		t.Fatalf("kernel=%d bash=%d", kernel, bash)
	}
}
func TestWireAgentEngineDropsNoticesForClosedSession(t *testing.T) {
	engine := &WiredAgentEngine{}
	kernel := 0
	WireAgentEngine(engine, EngineWiring{SessionClosed: func() bool { return true }, AdmitKernelNotice: func(any) { kernel++ }})
	engine.WorkerCallbacks().KernelNotice("wake")
	if kernel != 0 {
		t.Fatalf("closed session received %d notices", kernel)
	}
}
