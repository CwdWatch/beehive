package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestCancellationInterruptUsesExecutionWriter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewReplKernelManager(KernelManagerOptions{})
		i := m.inner
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		original := make(chan json.RawMessage, 2)
		replacement := make(chan json.RawMessage, 1)
		i.writeProtocolFrame = func(frame json.RawMessage) error { original <- frame; return nil }
		signal := NewAbortSignal()
		results := make(chan executionOutcome, 1)
		go func() {
			result, err := m.executeInner(Request{Type: "execute"}, ExecuteOptions{Signal: signal}, time.Now(), nil, nil)
			results <- executionOutcome{result: result, err: err}
		}()
		var execute struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if err := json.Unmarshal(<-original, &execute); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		i.guardedMu.Lock()
		i.writeProtocolFrame = func(frame json.RawMessage) error { replacement <- frame; return nil }
		i.guardedMu.Unlock()
		signal.Abort()
		synctest.Wait()
		select {
		case frame := <-replacement:
			t.Errorf("interrupt used replacement writer: %s", frame)
		default:
		}
		select {
		case frame := <-original:
			var interrupt struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			}
			if err := json.Unmarshal(frame, &interrupt); err != nil {
				t.Error(err)
			}
			if interrupt.Type != "interrupt" || interrupt.ID != execute.ID {
				t.Errorf("interrupt = %+v, want interrupt for %q", interrupt, execute.ID)
			}
		default:
			t.Error("original writer did not receive interrupt")
		}
		i.handleDone(execute.ID, json.RawMessage(`{"status":"error"}`))
		got := <-results
		if got.err != nil || got.result.ResultValue().Status != ExecuteStatusAborted {
			t.Fatalf("aborted execution = %#v, %v", got.result.ResultValue(), got.err)
		}
	})
}
