package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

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
