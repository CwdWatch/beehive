package core

import (
	"testing"
	"testing/synctest"
)

func TestStartWaitsForRepairOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		owner := &RepairOwner{}
		handle := &RepairHandle{Owner: owner, Slot: NewMemoSlot()}
		i.guarded.protocolRepair = handle
		done := make(chan error, 1)
		go func() { done <- (&ReplKernelManager{inner: i}).Start(KernelStartOptions{}) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("start returned before repair completed: %v", err)
		default:
		}
		i.guardedMu.Lock()
		if i.guarded.lifecycle.current().kind != lifecycleIdle {
			t.Fatal("competing start claimed lifecycle during repair")
		}
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		i.guarded.protocolRepair = nil
		i.guardedMu.Unlock()
		handle.Slot.finish(nil)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestSupersededRepairCannotStart(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	owner := &RepairOwner{}
	owner.Superseded.Store(true)
	i.guarded.protocolRepair = &RepairHandle{Owner: owner, Slot: NewMemoSlot()}
	if err := (&ReplKernelManager{inner: i}).start(KernelStartOptions{repairOwner: owner}); err == nil {
		t.Fatal("superseded repair started kernel")
	}
	if i.guarded.lifecycle.current().kind != lifecycleIdle {
		t.Fatal("superseded repair claimed lifecycle")
	}
}
