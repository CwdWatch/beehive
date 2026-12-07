package core

import (
	"encoding/json"
	"testing"
)

func TestRetiredBootstrapDoesNotAffectReplacement(t *testing.T) {
	for _, success := range []bool{true, false} {
		t.Run(map[bool]string{true: "success", false: "failure"}[success], func(t *testing.T) {
			code := "bootstrap"
			i := NewInner(KernelManagerOptions{BootstrapCode: &code})
			i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
			i.guarded.lifecycle.transition(lifecycleRunningValue())
			i.guarded.pendingRebootstrap = true
			entered := make(chan struct{})
			release := make(chan struct{})
			i.writeProtocolFrame = func(json.RawMessage) error {
				close(entered)
				<-release
				return nil
			}
			done := make(chan bool, 1)
			go func() { done <- i.reprovisionFreshKernel() }()
			<-entered
			i.guardedMu.Lock()
			execution := i.guarded.activeExecution
			i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
			i.guarded.lifecycle.transition(lifecycleRunningValue())
			i.guarded.pendingRebootstrap = true
			i.guardedMu.Unlock()
			status := ExecuteStatusOK
			if !success {
				status = ExecuteStatusError
			}
			execution.resultTx <- executionOutcome{result: InternalExecuteResult{result: ExecuteResult{Status: status}}}
			close(execution.done)
			close(release)
			<-done
			i.guardedMu.Lock()
			running, pending := i.guarded.lifecycle.isRunning(), i.guarded.pendingRebootstrap
			i.guardedMu.Unlock()
			if !running || !pending {
				t.Fatalf("retired bootstrap changed replacement: running=%v pending=%v", running, pending)
			}
		})
	}
}

func TestCurrentGenerationDiscardReturnsToIdle(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	i.killChildToIdleGeneration(i.currentGeneration())
	if i.guarded.lifecycle.current().kind != lifecycleIdle || !i.guarded.pendingRebootstrap || !i.guarded.pendingRestore {
		t.Fatal("current-generation discard did not leave an idle kernel pending reprovisioning")
	}
}
