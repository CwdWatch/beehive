package core

import "testing"

func TestShutdownPreventsLateKernelChildPublication(t *testing.T) {
	manager := NewReplKernelManager(KernelManagerOptions{})
	inner := manager.inner
	inner.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	child := &ChildHandle{generation: inner.currentGeneration()}
	manager.Kill()
	if ready := inner.publishStartingChild(child); ready != nil || manager.processID() != nil {
		t.Fatal("shutdown did not fence a late child from the old startup generation")
	}
}
