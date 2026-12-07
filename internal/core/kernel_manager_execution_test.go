package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestRepeatedExecutionSettlementReleasesBuffers(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	execution := &activeExecution{buffers: &ExecBuffers{}, started: time.Now()}
	i.resolveExecution(execution, false)
	i.resolveExecution(execution, false)
	if !execution.buffersMu.TryLock() {
		t.Fatal("repeated settlement left buffers locked")
	}
	execution.buffersMu.Unlock()
}

func TestRejectSettledExecutionDoesNotPublishAnotherOutcome(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	execution := &activeExecution{
		buffers:  &ExecBuffers{},
		started:  time.Now(),
		resultTx: make(chan executionOutcome, 1),
	}
	i.resolveExecution(execution, false)
	<-execution.resultTx
	i.guarded.activeExecution = execution
	i.rejectActiveExecution("rejected")
	select {
	case outcome := <-execution.resultTx:
		t.Fatalf("rejection published a second outcome: %#v", outcome)
	default:
	}
}

func TestRejectExecutionClosesDone(t *testing.T) {
	i := NewInner(KernelManagerOptions{})
	execution := &activeExecution{buffers: &ExecBuffers{}, done: make(chan struct{})}
	i.guarded.activeExecution = execution
	i.rejectActiveExecution("rejected")
	select {
	case <-execution.done:
	default:
		t.Fatal("rejection did not close done")
	}
}

func TestCellTimeoutIsNotUserCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
		i.guarded.lifecycle.transition(lifecycleRunningValue())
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
				execution.buffers.status = ExecuteStatusError
				execution.buffersMu.Unlock()
				i.finishActiveExecution(execution)
			}
			return nil
		}
		timeout := uint64(1)
		done := make(chan InternalExecuteResult, 1)
		go func() {
			result, err := i.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{ProtocolRepair: true, CellTimeoutMS: &timeout}, nil)
			if err != nil {
				t.Errorf("enqueue: %v", err)
			}
			done <- result
		}()
		time.Sleep(time.Millisecond)
		result := (<-done).ResultValue()
		if result.Status != ExecuteStatusError || result.TimedOutAfterMS == nil || *result.TimedOutAfterMS != timeout {
			t.Fatalf("timeout result = %#v; want error with timeout %d", result, timeout)
		}
	})
}
