package core

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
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
