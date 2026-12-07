package core

import (
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestExecutionResultWaitsForWriteOutcome(t *testing.T) {
	for _, tc := range []struct {
		name     string
		writeErr error
	}{
		{name: "success"},
		{name: "write failure", writeErr: errors.New("write failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewReplKernelManager(KernelManagerOptions{})
				i := m.inner
				i.guarded.lifecycle.transition(lifecycleRunningValue())
				releaseWrite := make(chan struct{})
				i.writeProtocolFrame = func(json.RawMessage) error {
					i.guardedMu.Lock()
					execution := i.guarded.activeExecution
					i.guardedMu.Unlock()
					i.finishActiveExecution(execution)
					<-releaseWrite
					return tc.writeErr
				}
				outcomes := make(chan executionOutcome, 1)
				go func() {
					result, err := m.executeInner(Request{Type: "execute"}, ExecuteOptions{}, time.Now(), nil, nil)
					outcomes <- executionOutcome{result: result, err: err}
				}()
				synctest.Wait()
				select {
				case got := <-outcomes:
					t.Fatalf("execution returned before write completed: %+v", got)
				default:
				}
				close(releaseWrite)
				got := <-outcomes
				if !errors.Is(got.err, tc.writeErr) {
					t.Fatalf("error = %v, want %v", got.err, tc.writeErr)
				}
				if tc.writeErr == nil && got.result.ResultValue().Status != ExecuteStatusOK {
					t.Fatalf("status = %v, want OK", got.result.ResultValue().Status)
				}
			})
		})
	}
}
