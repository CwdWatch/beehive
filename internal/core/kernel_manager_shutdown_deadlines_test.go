package core

import (
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"
)

func TestKernelShutdownGivesWriteAcknowledgementAndExitIndependentDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		i := NewInner(KernelManagerOptions{})
		i.guarded.lifecycle.transition(lifecycleRunningValue())
		exit := make(chan struct{})
		i.child = &ChildHandle{exit: exit}
		releaseWrite := make(chan struct{})
		acknowledgement := make(chan string, 1)
		i.writeProtocolFrame = func(json.RawMessage) error {
			i.guardedMu.Lock()
			for id := range i.guarded.pendingDoneWaiters {
				acknowledgement <- id
			}
			i.guardedMu.Unlock()
			<-releaseWrite
			return nil
		}
		result := make(chan bool, 1)
		go func() { result <- i.performShutdown(KernelShutdownOptions{}) }()
		id := <-acknowledgement
		delay := time.Duration(kernelShutdownTimeoutMS) * time.Millisecond * 4 / 5
		time.Sleep(delay)
		close(releaseWrite)
		synctest.Wait()
		time.Sleep(delay)
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("shutdown timed out before the acknowledgement's independent deadline")
		default:
		}
		i.handleDone(id, json.RawMessage(`{"status":"ok"}`))
		synctest.Wait()
		time.Sleep(delay)
		synctest.Wait()
		select {
		case <-result:
			t.Fatal("shutdown timed out before the exit's independent deadline")
		default:
		}
		close(exit)
		if !<-result {
			t.Fatal("shutdown did not finish after kernel exit")
		}
	})
}
