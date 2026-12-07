package core

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestKernelRequestReleasesExecutionQueueWhileWaitingForRepair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewReplKernelManager(KernelManagerOptions{})
		i := m.inner
		handle := &RepairHandle{Owner: &RepairOwner{}, Slot: NewMemoSlot()}
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		i.guarded.protocolRepair = handle
		completed := make(chan error, 1)
		go func() {
			_, err := m.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{}, nil)
			completed <- err
		}()
		synctest.Wait()
		if !i.executionQueue.TryLock() {
			handle.Slot.finish(errors.New("test repair stopped"))
			<-completed
			t.Fatal("waiting request holds the execution queue needed by repair")
		}
		// End the fake kernel after acquiring the queue, so the retried request cannot go to a real child.
		i.guardedMu.Lock()
		i.guarded.protocolRepair = nil
		i.guarded.lifecycle.transition(lifecycleDefunctValue())
		i.guardedMu.Unlock()
		i.executionQueue.Unlock()
		handle.Slot.finish(nil)
		if err := <-completed; err == nil || err.Error() != "Kernel has been shut down" {
			t.Fatalf("retried request = %v, want shutdown error", err)
		}
	})
}

func TestCancelledRequestForcesAbortWhenKernelIgnoresInterrupt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewReplKernelManager(KernelManagerOptions{})
		i := m.inner
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		written := make(chan struct{})
		i.writeProtocolFrame = func(raw json.RawMessage) error {
			var frame struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				return err
			}
			if frame.Type == "execute" {
				close(written)
			}
			return nil
		}
		signal := NewAbortSignal()
		result := make(chan InternalExecuteResult, 1)
		go func() {
			got, _ := m.executeInner(Request{Type: "execute"}, ExecuteOptions{Signal: signal}, time.Now(), nil, nil)
			result <- got
		}()
		<-written
		signal.Abort()
		synctest.Wait()
		time.Sleep(time.Duration(KernelAbortGraceMS) * time.Millisecond)
		synctest.Wait()
		select {
		case got := <-result:
			if got.ResultValue().Status != ExecuteStatusAborted {
				t.Fatalf("status = %v, want aborted", got.ResultValue().Status)
			}
		default:
			t.Fatal("request remained stuck after interrupt grace period")
		}
	})
}

func TestRequestTimeoutBeforeDispatchReturnsAborted(t *testing.T) {
	m := NewReplKernelManager(KernelManagerOptions{})
	timeout := NewAbortSignal()
	timeout.Abort()
	ms := uint64(1)
	got, err := m.executeInner(Request{Type: "execute"}, ExecuteOptions{}, time.Now(), timeout, &ms)
	if err != nil || got.ResultValue().Status != ExecuteStatusAborted {
		t.Fatalf("result = %+v, error = %v, want aborted", got, err)
	}
}

func TestRequestTimeoutAbortsWhenInterruptSettlesExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewReplKernelManager(KernelManagerOptions{})
		i := m.inner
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
			result, _ := m.enqueueRequest(Request{Type: "execute"}, ExecuteOptions{Internal: true, ProtocolRepair: true}, &timeout)
			done <- result
		}()
		time.Sleep(time.Millisecond)
		got := <-done
		if got.ResultValue().Status != ExecuteStatusAborted {
			t.Fatalf("status = %v, want aborted", got.ResultValue().Status)
		}
	})
}

func TestHeadTailBufferKeepsHeadAndTail(t *testing.T) {
	var b HeadTailBuffer
	b.Push("0123456789", 8)
	got := b.Finish(8)
	if got != "012345\n[... 2 chars omitted ...]\n89" {
		t.Fatalf("got %q", got)
	}
}
func TestAppendTruncatedExactFillCountsLaterRemainder(t *testing.T) {
	var b strings.Builder
	truncated := false
	chars := 0
	AppendTruncated(&b, &truncated, &chars, "abc", 3)
	AppendTruncated(&b, &truncated, &chars, "d", 3)
	if b.String() != "abc" || !truncated || chars != 3 {
		t.Fatalf("buffer=%q truncated=%v chars=%d", b.String(), truncated, chars)
	}
}
func TestHeadTailBufferUnicodeFrameSemantics(t *testing.T) {
	var b HeadTailBuffer
	b.Push("あいう", 4)
	b.Push("えおかき", 4)
	got := b.Finish(4)
	if got != "あいう\n[... 3 chars omitted ...]\nき" {
		t.Fatalf("got %q", got)
	}
}
