package core

import "testing"

func TestInnerManagerBridgePreservesState(t *testing.T) {
	inner := NewInner(KernelManagerOptions{})
	if got := inner.asManager().inner; got != inner {
		t.Fatal("asManager created a detached kernel manager")
	}
	if err := inner.asManager().waitForProtocolRepair(nil); err != nil {
		t.Fatalf("idle manager repair wait: %v", err)
	}
}
