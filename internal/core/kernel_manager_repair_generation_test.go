package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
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
			i.writeProtocolFrame = func(raw json.RawMessage) error {
				var frame struct {
					Type string `json:"type"`
				}
				if err := json.Unmarshal(raw, &frame); err != nil {
					return err
				}
				if frame.Type != "execute" {
					return nil
				}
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

func TestRetiredRepairRestoreFailureDoesNotAffectReplacement(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	generation := i.currentGeneration()
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	i.guarded.pendingRestore = true
	i.killChildToIdleGeneration(generation, restoreFailed)
	if !i.guarded.lifecycle.isRunning() || !i.guarded.pendingRestore || i.guarded.restoreIncomplete {
		t.Fatal("retired restore failure changed replacement kernel")
	}
}

func TestRetiredRestoreResultDoesNotAffectReplacement(t *testing.T) {
	cfg := KernelSnapshotConfig{Path: "snapshot"}
	i := NewInner(KernelManagerOptions{Snapshot: &cfg})
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	entered := make(chan struct{})
	release := make(chan struct{})
	i.writeProtocolFrame = func(raw json.RawMessage) error {
		var frame struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil {
			return err
		}
		if frame.Type != "restore" {
			return nil
		}
		close(entered)
		<-release
		return nil
	}
	done := make(chan struct{})
	go func() { i.performRestore(true); close(done) }()
	<-entered
	i.guardedMu.Lock()
	execution := i.guarded.activeExecution
	i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
	i.guarded.lifecycle.transition(lifecycleRunningValue())
	i.guarded.pendingRestore = true
	i.guarded.restoreIncomplete = false
	i.guardedMu.Unlock()
	execution.resultTx <- executionOutcome{result: InternalExecuteResult{result: ExecuteResult{Status: ExecuteStatusOK}}}
	close(execution.done)
	close(release)
	<-done
	if !i.guarded.pendingRestore || i.guarded.restoreIncomplete {
		t.Fatal("retired restore result changed replacement state")
	}
}

type blockingRepairClose struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingRepairClose) Write(p []byte) (int, error) { return len(p), nil }
func (b *blockingRepairClose) Close() error {
	close(b.entered)
	<-b.release
	return nil
}

func TestShutdownOwnsLifecycleDuringProtocolRepairDiscard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		closer := &blockingRepairClose{entered: make(chan struct{}), release: make(chan struct{})}
		i.child = &ChildHandle{stdin: closer}
		owner := &RepairOwner{}
		i.guarded.protocolRepair = &RepairHandle{Owner: owner, Slot: NewMemoSlot()}
		generation := i.currentGeneration()
		discarded := make(chan struct{})
		go func() { i.killChildToIdle(generation, owner); close(discarded) }()
		<-closer.entered
		i.shutdown(KernelShutdownOptions{})
		close(closer.release)
		<-discarded
		i.guardedMu.Lock()
		kind := i.guarded.lifecycle.current().kind
		i.guardedMu.Unlock()
		if kind != lifecycleDefunct {
			t.Fatalf("shutdown lost lifecycle ownership to repair: %v", kind)
		}
	})
}

func TestCurrentGenerationDiscardReturnsToIdle(t *testing.T) {
	for _, disposition := range []restoreDisposition{restorePending, restoreFailed} {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		i.killChildToIdleGeneration(i.currentGeneration(), disposition)
		if i.guarded.lifecycle.current().kind != lifecycleIdle || !i.guarded.pendingRebootstrap ||
			i.guarded.pendingRestore != (disposition == restorePending) || i.guarded.restoreIncomplete != (disposition == restoreFailed) {
			t.Fatalf("current-generation discard with disposition %v left wrong state", disposition)
		}
	}
}

func TestProtocolRepairBootstrapTimeoutUsesRequestTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		observed := make(chan *uint64, 1)
		i.writeProtocolFrame = func(raw json.RawMessage) error {
			var frame struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				return err
			}
			if frame.Type == "interrupt" {
				i.guardedMu.Lock()
				execution := i.guarded.activeExecution
				i.guardedMu.Unlock()
				execution.buffersMu.Lock()
				observed <- execution.buffers.timedOutAfterMS
				execution.buffersMu.Unlock()
				i.forceAbort(execution)
			}
			return nil
		}
		timeout := uint64(1)
		done := make(chan InternalExecuteResult, 1)
		go func() {
			result, _ := i.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{Internal: true, ProtocolRepair: true}, &timeout)
			done <- result
		}()
		time.Sleep(time.Millisecond)
		<-done
		got := <-observed
		if got == nil || *got != timeout {
			t.Fatalf("recorded timeout = %v, want %d", got, timeout)
		}
	})
}
