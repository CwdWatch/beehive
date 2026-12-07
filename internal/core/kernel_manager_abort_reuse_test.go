package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
)

func TestCompletedSendAbortAcknowledgedKeepsKernelReusable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleStartingWith(NewMemoSlot()))
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		manager := &ReplKernelManager{inner: i}
		sent := make(chan string, 2)
		interrupts := make(chan string, 1)
		i.writeProtocolFrame = func(raw json.RawMessage) error {
			var frame struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				return err
			}
			switch frame.Type {
			case "execute":
				sent <- frame.ID
			case "interrupt":
				interrupts <- frame.ID
			}
			return nil
		}
		signal := NewAbortSignal()
		type outcome struct {
			result InternalExecuteResult
			err    error
		}
		first := make(chan outcome, 1)
		go func() {
			result, err := manager.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{ProtocolRepair: true, Signal: signal}, nil)
			first <- outcome{result, err}
		}()
		id := <-sent
		synctest.Wait() // The execute write has returned before cancellation.
		signal.Abort()
		if got := <-interrupts; got != id {
			t.Fatalf("interrupt id = %q, want %q", got, id)
		}
		i.handleDone(id, json.RawMessage(`{"status":"error"}`))
		got := <-first
		if got.err != nil || got.result.ResultValue().Status != ExecuteStatusAborted {
			t.Fatalf("aborted execution = %#v, %v", got.result.ResultValue(), got.err)
		}
		i.guardedMu.Lock()
		running := i.guarded.lifecycle.isRunning()
		i.guardedMu.Unlock()
		if !running {
			t.Fatal("acknowledged abort made the kernel unavailable for reuse")
		}
		second := make(chan outcome, 1)
		go func() {
			result, err := manager.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{ProtocolRepair: true}, nil)
			second <- outcome{result, err}
		}()
		nextID := <-sent
		i.handleDone(nextID, json.RawMessage(`{"status":"ok"}`))
		next := <-second
		if next.err != nil || next.result.ResultValue().Status != ExecuteStatusOK {
			t.Fatalf("subsequent execution = %#v, %v", next.result.ResultValue(), next.err)
		}
	})
}
