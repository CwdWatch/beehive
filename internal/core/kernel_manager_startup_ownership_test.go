package core

import (
	"errors"
	"testing"
)

func TestRetiredSpawnFailureDoesNotInvalidateReplacementStart(t *testing.T) {
	manager := NewReplKernelManager(KernelManagerOptions{})
	i := manager.inner
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	oldGeneration := i.currentGeneration()
	manager.Kill()
	replacement := NewMemoSlot()
	i.guarded.lifecycle.transition(lifecycleStartingWith(replacement))
	generation := i.currentGeneration()
	i.recordKernelSpawnFailure(oldGeneration, errors.New("old executable did not start"))
	if i.currentGeneration() != generation || i.guarded.lifecycle.startingMut() == nil || i.guarded.lifecycle.startingMut().start != replacement {
		t.Fatal("old spawn failure invalidated the replacement start")
	}
}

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
